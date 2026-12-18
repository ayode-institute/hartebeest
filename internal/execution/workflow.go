// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ayode-institute/hartebeest/internal/registry"
	"github.com/ayode-institute/hartebeest/internal/storage"
)

// Canonical workflow states. These are the only values a writer emits; the
// route machine's states and the liveness verdicts are different vocabularies.
const (
	WorkflowQueued               = "queued"
	WorkflowActive               = "active"
	WorkflowWaitingForLease      = "waiting-for-lease"
	WorkflowWaitingForDependency = "waiting-for-dependency"
	WorkflowNeedsHuman           = "needs-human"
	WorkflowFailed               = "failed"
	WorkflowCompleted            = "completed"
	WorkflowAbandoned            = "abandoned"
)

// WorkflowAttrs are the attributes a workflow record may carry. They are not
// states: a gate failure is gateResult on active or needs-human, and a lease
// wait names the held resource without becoming a failure.
type WorkflowAttrs struct {
	Phase        string   `json:"phase,omitempty"`
	Gate         string   `json:"gate,omitempty"`
	GateResult   string   `json:"gateResult,omitempty"`
	LastError    string   `json:"lastError,omitempty"`
	RetryCount   int      `json:"retryCount,omitempty"`
	PendingLease []string `json:"pendingLease,omitempty"`
	HeldBy       string   `json:"heldBy,omitempty"`
	ExpiresAt    string   `json:"expiresAt,omitempty"`
	// DependsOn, WakeWhen and ParkedAt describe a dependency wait. They are
	// attributes, never states.
	DependsOn     string `json:"dependsOn,omitempty"`
	WakeWhen      string `json:"wakeWhen,omitempty"`
	ParkedAt      string `json:"parkedAt,omitempty"`
	Question      string `json:"question,omitempty"`
	Finding       string `json:"finding,omitempty"`
	AbandonedBy   string `json:"abandonedBy,omitempty"`
	AbandonReason string `json:"abandonReason,omitempty"`
	DecidedAt     string `json:"decidedAt,omitempty"`
}

// WorkflowRecord is the durable writer snapshot at <stateDir>/workflow.json.
// It is the workflow-facing record, not a replacement for the route machine.
type WorkflowRecord struct {
	V        int    `json:"v"`
	TS       string `json:"ts"`
	Issue    string `json:"issue,omitempty"`
	Run      string `json:"run"`
	Step     string `json:"step,omitempty"`
	Instance string `json:"instance,omitempty"`
	State    string `json:"state"`
	WorkflowAttrs
	// LegacyState is set by a reader that mapped an old token. It is never
	// written: writers emit only canonical states.
	LegacyState string `json:"-"`
}

// CanonicalWorkflowState maps one writer or legacy token to a canonical state.
// It refuses ambiguous values instead of guessing: the caller must classify a
// suspended bucket or a review `blocked` verdict by its recorded reason.
func CanonicalWorkflowState(raw string) (state string, legacy bool, err error) {
	value := strings.TrimSpace(raw)
	switch value {
	case WorkflowQueued, WorkflowActive, WorkflowWaitingForLease,
		WorkflowWaitingForDependency, WorkflowNeedsHuman, WorkflowFailed,
		WorkflowCompleted, WorkflowAbandoned:
		return value, false, nil
	case "pending":
		return WorkflowQueued, true, nil
	case "starting":
		return WorkflowActive, true, nil
	case "running":
		return WorkflowActive, true, nil
	case "lease-pending", "lease pending":
		return WorkflowWaitingForLease, true, nil
	case "done":
		return WorkflowCompleted, true, nil
	case "cancelled":
		return WorkflowAbandoned, true, nil
	case "gate-failed":
		return "", false, fmt.Errorf("gate-failed is not a state; record gateResult=failed on active or needs-human")
	case "suspended":
		return "", false, fmt.Errorf("suspended is ambiguous; classify by the recorded reason")
	case "blocked":
		return "", false, fmt.Errorf("blocked is ambiguous; classify a review/external block as needs-human, another issue/route wait as waiting-for-dependency, and a lease hold as waiting-for-lease")
	case "working", "stalled", "dead", "unmeasured":
		return "", false, fmt.Errorf("%s is a liveness verdict, not a workflow state", value)
	}
	return "", false, fmt.Errorf("workflow state %q is not recognized", raw)
}

// ValidateAbandonment is the authority guard. An agent may propose abandoning a
// route by writing needs-human; only a human or a named delegated policy may
// write abandoned.
func ValidateAbandonment(actor, reason, decidedAt string) error {
	actor = strings.TrimSpace(actor)
	if !strings.HasPrefix(actor, "human:") && !strings.HasPrefix(actor, "policy:") {
		return fmt.Errorf("abandonedBy %q must be human:<identity> or policy:<name>", actor)
	}
	if strings.TrimSpace(reason) == "" {
		return fmt.Errorf("abandonReason is required for abandoned")
	}
	if _, err := time.Parse(time.RFC3339, strings.TrimSpace(decidedAt)); err != nil {
		return fmt.Errorf("decidedAt %q is not RFC3339: %v", decidedAt, err)
	}
	return nil
}

// WorkflowTransitionAllowed reports whether the canonical table permits one
// move. Terminal states have no outgoing edge.
func WorkflowTransitionAllowed(from, to string) bool {
	allowed := map[string]map[string]bool{
		WorkflowQueued: {
			WorkflowActive: true, WorkflowFailed: true, WorkflowAbandoned: true,
		},
		WorkflowActive: {
			WorkflowWaitingForLease: true, WorkflowWaitingForDependency: true,
			WorkflowNeedsHuman: true, WorkflowFailed: true, WorkflowCompleted: true,
			WorkflowAbandoned: true,
		},
		WorkflowWaitingForLease: {
			WorkflowActive: true, WorkflowFailed: true, WorkflowNeedsHuman: true,
		},
		WorkflowWaitingForDependency: {
			WorkflowQueued: true, WorkflowActive: true,
			WorkflowNeedsHuman: true, WorkflowFailed: true,
		},
		WorkflowFailed: {
			WorkflowQueued: true, WorkflowActive: true, WorkflowNeedsHuman: true,
		},
		WorkflowNeedsHuman: {
			WorkflowActive: true, WorkflowAbandoned: true,
		},
		WorkflowCompleted: {},
		WorkflowAbandoned: {},
	}
	next, ok := allowed[from]
	return ok && next[to]
}

// DecodeWorkflowRecord reads one workflow snapshot. A legacy state is mapped and
// named; an abandoned record without the authority fields is refused.
func DecodeWorkflowRecord(raw []byte) (WorkflowRecord, error) {
	var record WorkflowRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return WorkflowRecord{}, fmt.Errorf("decode workflow: %w", err)
	}
	if record.V != 1 {
		return WorkflowRecord{}, fmt.Errorf("decode workflow: version %d is not 1", record.V)
	}
	state, legacy, err := CanonicalWorkflowState(record.State)
	if err != nil {
		return WorkflowRecord{}, fmt.Errorf("decode workflow: %w", err)
	}
	if legacy {
		record.LegacyState = record.State
	}
	record.State = state
	if record.State == WorkflowAbandoned {
		if err := ValidateAbandonment(record.AbandonedBy, record.AbandonReason, record.DecidedAt); err != nil {
			return WorkflowRecord{}, fmt.Errorf("decode workflow: %w", err)
		}
	}
	return record, nil
}

// recordWorkflow writes the canonical state. A write failure is a warning: the
// journal remains authoritative, and a missing workflow record is honestly
// "not recorded" rather than a guessed state.
func recordWorkflow(planning planningRecord, step, instance, state string, attrs WorkflowAttrs, now func() time.Time) {
	if err := writeWorkflowRecord(planning, step, instance, state, attrs, now); err != nil {
		warnState("workflow record: %v", err)
	}
}

func workflowRecordPath(planning planningRecord) string {
	stateDir := strings.TrimSpace(planning.StateDir)
	if stateDir == "" && strings.TrimSpace(planning.IssueDir) != "" {
		stateDir = filepath.Join(planning.IssueDir, "state")
	}
	if stateDir == "" {
		return ""
	}
	return filepath.Join(stateDir, "workflow.json")
}

var workflowRecordMu sync.Mutex

func writeWorkflowRecord(planning planningRecord, step, instance, state string, attrs WorkflowAttrs, now func() time.Time) error {
	canonical, _, err := CanonicalWorkflowState(state)
	if err != nil {
		return err
	}
	if canonical == WorkflowAbandoned {
		if err := ValidateAbandonment(attrs.AbandonedBy, attrs.AbandonReason, attrs.DecidedAt); err != nil {
			return err
		}
	}
	if canonical == WorkflowWaitingForDependency {
		dependsOn, wakeWhen, err := ValidateDependency(attrs.DependsOn, attrs.WakeWhen)
		if err != nil {
			return err
		}
		if dependsOn == "" {
			return fmt.Errorf("waiting-for-dependency needs dependsOn")
		}
		attrs.DependsOn, attrs.WakeWhen = dependsOn, wakeWhen
	}
	path := workflowRecordPath(planning)
	if path == "" {
		return nil
	}
	if now == nil {
		now = time.Now
	}
	record := WorkflowRecord{
		V: 1, TS: now().UTC().Format(time.RFC3339Nano),
		Issue: planning.IssueRef, Run: planning.RunID,
		Step: step, Instance: instance, State: canonical, WorkflowAttrs: attrs,
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	workflowRecordMu.Lock()
	defer workflowRecordMu.Unlock()
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(directory, ".workflow-*.json")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer os.Remove(temp)
	if _, err := file.Write(encoded); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(temp, path)
}

// readWorkflowRecord reads a workflow snapshot for status and tests. A missing
// file is nil, not an error.
func readWorkflowRecord(planning planningRecord) (*WorkflowRecord, error) {
	path := workflowRecordPath(planning)
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	record, err := DecodeWorkflowRecord(data)
	if err != nil {
		return nil, err
	}
	return &record, nil
}

// workflowHeldBy names the first holder a pending lease reports. A blocker with
// no producer is named as another holder, never omitted.
func workflowHeldBy(blockers []LeaseBlocker) string {
	for _, blocker := range blockers {
		if blocker.Producer != "" {
			if blocker.Subject != "" {
				return blocker.Producer + ":" + blocker.Subject
			}
			if blocker.LeaseID != "" {
				return blocker.Producer + ":lease " + blocker.LeaseID
			}
			return blocker.Producer
		}
	}
	return "another holder"
}

// workflowExpiry is the earliest expiry among the blockers.
func workflowExpiry(blockers []LeaseBlocker) string {
	earliest := ""
	var earliestAt time.Time
	for _, blocker := range blockers {
		if blocker.ExpiresAt == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, blocker.ExpiresAt)
		if err != nil {
			if earliest == "" {
				earliest = blocker.ExpiresAt
			}
			continue
		}
		if earliestAt.IsZero() || at.Before(earliestAt) {
			earliest, earliestAt = blocker.ExpiresAt, at
		}
	}
	return earliest
}

// workflowForStop maps one recorded stop to the workflow state the writer must
// publish. A lease deadline or an infrastructure failure is failed; every other
// stop leaves a decision with the operator and is needs-human. A gate failure
// is an attribute, never a state.
func workflowForStop(reason, failure string) (string, WorkflowAttrs) {
	lower := strings.ToLower(reason)
	attrs := WorkflowAttrs{Finding: reason}
	if strings.Contains(lower, "lease pending deadline expired") {
		attrs.LastError = reason
		attrs.Question = ""
		return WorkflowFailed, attrs
	}
	if strings.Contains(lower, "lease pending canceled") {
		attrs.Question = "The lease wait was canceled; continue, revise, or abandon?"
		return WorkflowNeedsHuman, attrs
	}
	if failure == failureInfrastructure {
		attrs.LastError = reason
		attrs.Question = ""
		return WorkflowFailed, attrs
	}
	if strings.Contains(lower, "api-check") || strings.Contains(lower, "infrastructure-check") {
		attrs.Gate = reason
		attrs.GateResult = "failed"
	}
	attrs.Question = "The route stopped and needs a decision: continue, revise, or abandon?"
	return WorkflowNeedsHuman, attrs
}

// gateFromEvidence reads a gate artifact the step named. It returns a result only
// when the artifact itself records passed/b, so a missing field is not a failure.
func gateFromEvidence(records []EvidenceRecord) (gate, result, finding string) {
	for _, record := range records {
		lower := strings.ToLower(record.Name)
		if !strings.Contains(lower, "api-check") && !strings.Contains(lower, "infrastructure-check") {
			continue
		}
		body, err := os.ReadFile(record.Artifact)
		if err != nil {
			continue
		}
		var document map[string]any
		if json.Unmarshal(body, &document) != nil {
			continue
		}
		passed, ok := document["passed"].(bool)
		if !ok {
			passed, ok = document["b"].(bool)
		}
		if !ok {
			continue
		}
		finding := record.Artifact
		if !passed {
			return record.Name, "failed", finding
		}
		return record.Name, "passed", finding
	}
	return "", "", ""
}

// terminalWorkflow maps the route's terminal to the workflow record. The
// abandoned terminal is the only one that needs an authority decision.
func terminalWorkflow(state string, options Options) (string, WorkflowAttrs) {
	if strings.Contains(strings.ToLower(state), "abandon") {
		attrs := WorkflowAttrs{
			AbandonedBy: options.AbandonedBy, AbandonReason: options.AbandonReason,
			DecidedAt: options.DecidedAt, Question: "The route reached abandoned without an authorized decision; confirm abandon.",
			Finding: "terminal " + state,
		}
		if ValidateAbandonment(attrs.AbandonedBy, attrs.AbandonReason, attrs.DecidedAt) == nil {
			attrs.Question = ""
			return WorkflowAbandoned, attrs
		}
		return WorkflowNeedsHuman, attrs
	}
	return WorkflowCompleted, WorkflowAttrs{}
}

// ValidateDependency is the write-time shape of a declared dependency wait.
// The dependency names another issue or route; wakeWhen is the terminal state it
// must reach, normally completed.
func ValidateDependency(dependsOn, wakeWhen string) (string, string, error) {
	dependsOn = strings.TrimSpace(dependsOn)
	wakeWhen = strings.TrimSpace(wakeWhen)
	if dependsOn == "" {
		if wakeWhen != "" {
			return "", "", fmt.Errorf("wakeWhen %q needs dependsOn", wakeWhen)
		}
		return "", "", nil
	}
	if wakeWhen == "" {
		wakeWhen = WorkflowCompleted
	}
	if wakeWhen != WorkflowCompleted && wakeWhen != WorkflowAbandoned {
		return "", "", fmt.Errorf("wakeWhen %q is not a terminal state (completed or abandoned)", wakeWhen)
	}
	return dependsOn, wakeWhen, nil
}

// dependencyWorkflowState reads the declared dependency's recorded workflow
// state. A canonical issue reference resolves through the storage geometry; an
// absolute path resolves the run or route directory's state dir. A missing or
// unreadable record is unrecorded, never a guessed state.
func dependencyWorkflowState(planning planningRecord, ref string) (string, bool) {
	stateDir := ""
	if strings.HasPrefix(ref, "/") {
		directory := ref
		if info, err := os.Stat(ref); err == nil && info.Mode().IsRegular() {
			directory = filepath.Dir(ref)
		}
		var record struct {
			StateDir string `json:"stateDir"`
		}
		if body, err := os.ReadFile(filepath.Join(directory, "planning.json")); err == nil {
			if json.Unmarshal(body, &record) == nil && strings.TrimSpace(record.StateDir) != "" {
				stateDir = record.StateDir
			}
		}
		if stateDir == "" {
			stateDir = filepath.Join(directory, "state")
		}
	} else {
		if strings.TrimSpace(planning.StorageRoot) == "" {
			return "", false
		}
		repository, number, err := registry.ParseRef(ref)
		if err != nil {
			return "", false
		}
		layout, err := storage.Derive(planning.StorageRoot, repository, number)
		if err != nil {
			return "", false
		}
		stateDir = layout.StateDir
	}
	body, err := os.ReadFile(filepath.Join(stateDir, "workflow.json"))
	if err != nil {
		return "", false
	}
	record, err := DecodeWorkflowRecord(body)
	if err != nil {
		return "", false
	}
	return record.State, true
}

// dependencyDecision is what a declared dependency requires from the writer. An
// empty state means the dependency is satisfied and the walk may proceed.
type dependencyDecision struct {
	state  string
	attrs  WorkflowAttrs
	reason string
}

// evaluateDependency decides the workflow state for a declared dependency. The
// dependency's terminal decides: its wake state lets the walk proceed, an
// abandoned one asks for a decision, a failed one fails the run, and an
// unrecorded or non-terminal one parks the run without inferring anything.
func evaluateDependency(planning planningRecord, dependsOn, wakeWhen string, now func() time.Time) (dependencyDecision, error) {
	dependsOn, wakeWhen, err := ValidateDependency(dependsOn, wakeWhen)
	if err != nil {
		return dependencyDecision{}, err
	}
	if dependsOn == "" {
		return dependencyDecision{}, nil
	}
	attrs := WorkflowAttrs{DependsOn: dependsOn, WakeWhen: wakeWhen}
	state, recorded := dependencyWorkflowState(planning, dependsOn)
	switch {
	case recorded && state == wakeWhen:
		return dependencyDecision{}, nil
	case recorded && state == WorkflowAbandoned:
		attrs.Question = fmt.Sprintf("The dependency %s was abandoned; continue, revise, or abandon?", dependsOn)
		attrs.Finding = fmt.Sprintf("dependency %s was abandoned and cannot satisfy the wait for %s", dependsOn, wakeWhen)
		return dependencyDecision{state: WorkflowNeedsHuman, attrs: attrs, reason: attrs.Finding}, nil
	case recorded && state == WorkflowFailed:
		attrs.LastError = fmt.Sprintf("dependency %s failed", dependsOn)
		return dependencyDecision{state: WorkflowFailed, attrs: attrs, reason: attrs.LastError}, nil
	case recorded && state == WorkflowCompleted:
		attrs.Question = fmt.Sprintf("The dependency %s completed but the wait requires %s; continue, revise, or abandon?", dependsOn, wakeWhen)
		attrs.Finding = fmt.Sprintf("dependency %s completed but the wait requires %s", dependsOn, wakeWhen)
		return dependencyDecision{state: WorkflowNeedsHuman, attrs: attrs, reason: attrs.Finding}, nil
	default:
		if now == nil {
			now = time.Now
		}
		attrs.ParkedAt = now().UTC().Format(time.RFC3339Nano)
		attrs.Finding = fmt.Sprintf("waiting for dependency %s to reach %s", dependsOn, wakeWhen)
		return dependencyDecision{state: WorkflowWaitingForDependency, attrs: attrs, reason: attrs.Finding}, nil
	}
}

// holdForDependency records a declared dependency wait and parks the run. The
// journal row is not a visit: replay ignores it, so a resume after the
// dependency completes starts where the run left off and the wait spends none
// of the state's budget. It returns held=false when the dependency is satisfied.
func holdForDependency(planning planningRecord, options Options, journal *Journal, runDir string, now func() time.Time) (string, bool, error) {
	decision, err := evaluateDependency(planning, options.DependsOn, options.WakeWhen, now)
	if err != nil {
		return "", false, err
	}
	if decision.state == "" {
		return "", false, nil
	}
	if err := journal.Append(Entry{
		RunID: planning.RunID, Outcome: "dependency-wait",
		Reason: decision.reason, At: now().UTC().Format(time.RFC3339Nano),
	}); err != nil {
		return "", false, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	recordWorkflow(planning, "", "", decision.state, decision.attrs, now)
	if leaf, _, leafErr := resolveLeaf(planning, runDir, ""); leafErr == nil && leaf != "" {
		markSuspended(planning, leaf)
	}
	return decision.reason, true, nil
}
