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

	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/registry"
	"github.com/ayode-institute/hartebeest/internal/storage"
)

// Execution statuses. A route is running, suspended in its current state, or
// terminal. There is no special terminal state name: terminality is declared by
// the machine's terminalStates list.
const (
	StatusRunning   = "running"
	StatusSuspended = "suspended"
	StatusTerminal  = "terminal"
)

// Suspension reasons. They describe why execution is halted in the current
// state; they are not machine states.
const (
	ReasonQuestion    = "question"
	ReasonDecision    = "decision"
	ReasonFailure     = "failure"
	ReasonLease       = "lease"
	ReasonDependency  = "dependency"
	ReasonCompletion  = "completion"
	ReasonIdleTimeout = "idle-timeout"
	ReasonMaxDuration = "max-duration"
)

// Completion outcomes. Only delivered means the goal was achieved; every other
// outcome requires an authorised decision.
const (
	OutcomeDelivered       = "delivered"
	OutcomeSuperseded      = "superseded"
	OutcomeWithdrawn       = "withdrawn"
	OutcomeDuplicate       = "duplicate"
	OutcomeNotReproducible = "not-reproducible"
	OutcomeRejected        = "rejected"
	OutcomeCancelled       = "cancelled"
)

// WakeWhenTerminal is the default dependency wake condition: any terminal.
const WakeWhenTerminal = "terminal"

// LeaseSuspension carries the attributes of a lease wait.
type LeaseSuspension struct {
	Pending         []string `json:"pending,omitempty"`
	HeldBy          string   `json:"heldBy,omitempty"`
	ExpiresAt       string   `json:"expiresAt,omitempty"`
	RetryCount      int      `json:"retryCount,omitempty"`
	TicketID        string   `json:"ticketId,omitempty"`
	Position        int      `json:"position,omitempty"`
	WaitersAhead    int      `json:"waitersAhead,omitempty"`
	TicketExpiresAt string   `json:"ticketExpiresAt,omitempty"`
	Overdue         bool     `json:"overdue,omitempty"`
}

// DependencySuspension carries the attributes of a dependency wait.
type DependencySuspension struct {
	DependsOn string `json:"dependsOn"`
	WakeWhen  string `json:"wakeWhen"`
}

// Suspension is why execution is halted in the current state. It is never a
// machine state.
type Suspension struct {
	Reason      string                `json:"reason"`
	Since       string                `json:"since"`
	Question    string                `json:"question,omitempty"`
	Finding     string                `json:"finding,omitempty"`
	DecisionRef string                `json:"decisionRef,omitempty"`
	Lease       *LeaseSuspension      `json:"lease,omitempty"`
	Dependency  *DependencySuspension `json:"dependency,omitempty"`
}

// TerminalCompletion is the record the terminal state's agent persists. The
// writer validates it before the route becomes terminal.
type TerminalCompletion struct {
	Outcome      string `json:"outcome"`
	Delivered    bool   `json:"delivered"`
	AuthorizedBy string `json:"authorizedBy,omitempty"`
	Reason       string `json:"reason,omitempty"`
	DecidedAt    string `json:"decidedAt,omitempty"`
}

// WorkflowRecord is the durable writer snapshot at <stateDir>/workflow.json.
// It is version 2 only: a terminal route carries the declared terminal state
// name and its completion, never a hardcoded "completed" or "abandoned" state.
type WorkflowRecord struct {
	V                     int    `json:"v"`
	TS                    string `json:"ts"`
	Issue                 string `json:"issue,omitempty"`
	Run                   string `json:"run"`
	Step                  string `json:"step,omitempty"`
	Instance              string `json:"instance,omitempty"`
	State                 string `json:"state"`
	StateKind             string `json:"stateKind"`
	WorkloadCGroup        string `json:"workloadCGroup,omitempty"`
	ConcurrencyLimitGroup string `json:"concurrencyLimitGroup,omitempty"`
	Status                string `json:"status"`
	// Suspension is present only when Status is suspended.
	Suspension *Suspension `json:"suspension,omitempty"`
	// Terminal is present only when Status is terminal.
	Terminal *TerminalCompletion `json:"terminal,omitempty"`
}

// DecisionRecord is the authorised decision that resumes a suspended route or
// closes it with a non-delivery outcome. It is the route's source of truth; the
// issue tracker mirrors it.
type DecisionRecord struct {
	V             int    `json:"v"`
	CorrelationID string `json:"correlationId,omitempty"`
	Route         string `json:"route,omitempty"`
	Issue         string `json:"issue,omitempty"`
	Decision      string `json:"decision"` // answer | revise | disposition | repair
	// State bounds an answer/revise decision to the state that suspended to ask
	// the question. A stored answer must not be injected into a later state's
	// prompt after the route has advanced.
	State        string `json:"state,omitempty"`
	Question     string `json:"question,omitempty"`
	Answer       string `json:"answer,omitempty"`
	Outcome      string `json:"outcome,omitempty"`
	AuthorizedBy string `json:"authorizedBy,omitempty"`
	Reason       string `json:"reason,omitempty"`
	DecidedAt    string `json:"decidedAt,omitempty"`
	SupersededBy string `json:"supersededBy,omitempty"`
	IssueStatus  string `json:"issueStatus,omitempty"`
}

// ValidateDecision refuses a decision record that cannot authorise a resume or
// a non-delivery completion.
func ValidateDecision(decision *DecisionRecord) error {
	if decision == nil {
		return nil
	}
	if decision.V != 1 {
		return fmt.Errorf("decision version must be 1")
	}
	switch decision.Decision {
	case "answer":
		if strings.TrimSpace(decision.Question) == "" || strings.TrimSpace(decision.Answer) == "" {
			return fmt.Errorf("answer decision needs question and answer")
		}
	case "revise":
		if strings.TrimSpace(decision.Answer) == "" {
			return fmt.Errorf("revise decision needs the revision in answer")
		}
	case "repair":
		if strings.TrimSpace(decision.Reason) == "" {
			return fmt.Errorf("repair decision needs a reason")
		}
	case "disposition":
		if !validOutcome(decision.Outcome) || decision.Outcome == OutcomeDelivered {
			return fmt.Errorf("disposition decision needs a non-delivery outcome")
		}
		if err := validateAuthority(decision.AuthorizedBy, decision.Reason, decision.DecidedAt); err != nil {
			return err
		}
	default:
		return fmt.Errorf("decision %q must be answer, revise, disposition or repair", decision.Decision)
	}
	return nil
}

// ValidateTerminalShape checks the completion record a reader can validate
// without the route's separate decision file.
func ValidateTerminalShape(terminal TerminalCompletion) error {
	if !validOutcome(terminal.Outcome) {
		return fmt.Errorf("terminal outcome %q is not recognised", terminal.Outcome)
	}
	if terminal.Delivered {
		if terminal.Outcome != OutcomeDelivered {
			return fmt.Errorf("delivered completion must have outcome %q, not %q", OutcomeDelivered, terminal.Outcome)
		}
		return nil
	}
	if terminal.Outcome == OutcomeDelivered {
		return fmt.Errorf("a non-delivered completion cannot have outcome %q", OutcomeDelivered)
	}
	if err := validateAuthority(terminal.AuthorizedBy, terminal.Reason, terminal.DecidedAt); err != nil {
		return fmt.Errorf("non-delivery completion needs an authorised decision: %w", err)
	}
	return nil
}

// ValidateTerminalCompletion enforces the completion contract against the
// route's authorised decision record. A non-delivery cannot be completed from
// the terminal evidence alone: the decision record is the source of truth.
func ValidateTerminalCompletion(terminal TerminalCompletion, decision *DecisionRecord) error {
	if err := ValidateTerminalShape(terminal); err != nil {
		return err
	}
	if terminal.Delivered {
		return nil
	}
	if decision == nil {
		return fmt.Errorf("non-delivery completion requires the route's authorised decision record")
	}
	if decision.Decision != "disposition" {
		return fmt.Errorf("non-delivery completion needs a disposition decision, found %q", decision.Decision)
	}
	if decision.Outcome != terminal.Outcome {
		return fmt.Errorf("decision outcome %q does not match terminal outcome %q", decision.Outcome, terminal.Outcome)
	}
	if err := validateAuthority(decision.AuthorizedBy, decision.Reason, decision.DecidedAt); err != nil {
		return err
	}
	if terminal.AuthorizedBy != decision.AuthorizedBy {
		return fmt.Errorf("terminal authoriser %q does not match decision authoriser %q", terminal.AuthorizedBy, decision.AuthorizedBy)
	}
	if terminal.Reason != decision.Reason {
		return fmt.Errorf("terminal reason does not match the decision reason")
	}
	if terminal.DecidedAt != decision.DecidedAt {
		return fmt.Errorf("terminal decidedAt does not match the decision decidedAt")
	}
	return nil
}

func validOutcome(outcome string) bool {
	switch outcome {
	case OutcomeDelivered, OutcomeSuperseded, OutcomeWithdrawn, OutcomeDuplicate,
		OutcomeNotReproducible, OutcomeRejected, OutcomeCancelled:
		return true
	}
	return false
}

func validateAuthority(actor, reason, decidedAt string) error {
	actor = strings.TrimSpace(actor)
	if !strings.HasPrefix(actor, "human:") && !strings.HasPrefix(actor, "policy:") {
		return fmt.Errorf("authorizedBy %q must be human:<identity> or policy:<name>", actor)
	}
	if strings.TrimSpace(reason) == "" {
		return fmt.Errorf("reason is required for a non-delivery completion")
	}
	if _, err := time.Parse(time.RFC3339, strings.TrimSpace(decidedAt)); err != nil {
		return fmt.Errorf("decidedAt %q is not RFC3339: %v", decidedAt, err)
	}
	return nil
}

// DecodeWorkflowRecord reads one version-2 workflow snapshot. An unknown field,
// version, state kind or status is refused; there is no legacy mapping.
func DecodeWorkflowRecord(raw []byte) (WorkflowRecord, error) {
	var record WorkflowRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return WorkflowRecord{}, fmt.Errorf("decode workflow: %w", err)
	}
	if record.V != 2 {
		return WorkflowRecord{}, fmt.Errorf("decode workflow: version %d is not 2", record.V)
	}
	if record.State == "" || record.Run == "" {
		return WorkflowRecord{}, fmt.Errorf("decode workflow: state and run are required")
	}
	switch record.StateKind {
	case "work", "holding", "terminal":
	default:
		return WorkflowRecord{}, fmt.Errorf("decode workflow: stateKind %q is not work, holding or terminal", record.StateKind)
	}
	switch record.Status {
	case StatusRunning:
		if record.Suspension != nil || record.Terminal != nil {
			return WorkflowRecord{}, fmt.Errorf("decode workflow: a running record carries no suspension or terminal")
		}
	case StatusSuspended:
		if record.Suspension == nil || record.Terminal != nil {
			return WorkflowRecord{}, fmt.Errorf("decode workflow: a suspended record needs a suspension and no terminal")
		}
		if strings.TrimSpace(record.Suspension.Reason) == "" {
			return WorkflowRecord{}, fmt.Errorf("decode workflow: a suspension needs a reason")
		}
	case StatusTerminal:
		if record.Terminal == nil || record.Suspension != nil {
			return WorkflowRecord{}, fmt.Errorf("decode workflow: a terminal record needs a terminal and no suspension")
		}
		if err := ValidateTerminalShape(*record.Terminal); err != nil {
			return WorkflowRecord{}, fmt.Errorf("decode workflow: %w", err)
		}
	default:
		return WorkflowRecord{}, fmt.Errorf("decode workflow: status %q is not running, suspended or terminal", record.Status)
	}
	return record, nil
}

// recordWorkflow writes the workflow snapshot. A write failure is a warning:
// the journal remains authoritative, and a missing snapshot is honestly absent.
func recordWorkflow(planning planningRecord, step, instance string, record WorkflowRecord, now func() time.Time) {
	if record.WorkloadCGroup == "" || record.ConcurrencyLimitGroup == "" {
		workload, group := stateWorkloadOf(planning, record.State)
		if record.WorkloadCGroup == "" {
			record.WorkloadCGroup = workload
		}
		if record.ConcurrencyLimitGroup == "" {
			record.ConcurrencyLimitGroup = group
		}
	}
	if err := writeWorkflowRecord(planning, step, instance, record, now); err != nil {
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

func writeWorkflowRecord(planning planningRecord, step, instance string, record WorkflowRecord, now func() time.Time) error {
	path := workflowRecordPath(planning)
	if path == "" {
		return nil
	}
	if now == nil {
		now = time.Now
	}
	record.V = 2
	record.TS = now().UTC().Format(time.RFC3339Nano)
	record.Issue = planning.IssueRef
	record.Run = planning.RunID
	record.Step = step
	record.Instance = instance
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

// readWorkflowRecord reads a workflow snapshot for status and dependencies. A
// missing file is nil, not an error.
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

// decisionRecordPath is the route run's authorised decision record. It lives
// under the run id rather than at one issue-wide path so an answer recorded for
// a superseded route can never be inherited by its replacement.
func decisionRecordPath(planning planningRecord) string {
	workflow := workflowRecordPath(planning)
	if workflow == "" || strings.TrimSpace(planning.RunID) == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(workflow), "decisions", planning.RunID+".json")
}

func readDecisionRecord(path string) (*DecisionRecord, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var decision DecisionRecord
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decision); err != nil {
		return nil, fmt.Errorf("decode decision: %w", err)
	}
	if err := ValidateDecision(&decision); err != nil {
		return nil, err
	}
	return &decision, nil
}

func writeDecisionRecord(planning planningRecord, decision DecisionRecord) error {
	path := decisionRecordPath(planning)
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	encoded, err := json.Marshal(decision)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(encoded, '\n'), 0o600)
}

// suspensionForStop names the reason and payload of a stop. A question refusal
// is a question suspension; a lease/runner failure is its own reason; every
// other refusal is a decision for the holding path or the operator.
func suspensionForStop(reason, failure, instanceDir string) Suspension {
	suspension := Suspension{
		Reason:  ReasonDecision,
		Since:   time.Now().UTC().Format(time.RFC3339Nano),
		Finding: reason,
	}
	// An escalation is a decision, not an infrastructure failure: a hard stop
	// from the question tool must still surface as a question suspension.
	if question, ok := readStepQuestion(instanceDir); ok && question.Refused {
		suspension.Reason = ReasonQuestion
		suspension.Question = question.Question
		suspension.Finding = question.Finding
		suspension.DecisionRef = question.DecisionRef
		return suspension
	}
	lower := strings.ToLower(reason)
	if strings.Contains(lower, "lease pending") {
		suspension.Reason = ReasonLease
		return suspension
	}
	if failure == failureInfrastructure {
		suspension.Reason = ReasonFailure
		return suspension
	}
	return suspension
}

// questionSuspension reports a refused question recorded beside the step. A
// question the responder answered does not suspend the route.
func questionSuspension(instanceDir string, decision *DecisionRecord, now func() time.Time) (Suspension, bool) {
	question, ok := readStepQuestion(instanceDir)
	if !ok || !question.Refused {
		return Suspension{}, false
	}
	// A decision recorded after the question resolves it. A question asked
	// after the decision is a new question and suspends again.
	if decision != nil && decision.DecidedAt != "" && question.At != "" {
		asked, askErr := time.Parse(time.RFC3339Nano, question.At)
		decided, decideErr := time.Parse(time.RFC3339Nano, decision.DecidedAt)
		if askErr == nil && decideErr == nil && !asked.After(decided) {
			return Suspension{}, false
		}
	}
	if now == nil {
		now = time.Now
	}
	return Suspension{
		Reason: ReasonQuestion, Since: now().UTC().Format(time.RFC3339Nano),
		Question: question.Question, Finding: question.Finding, DecisionRef: question.DecisionRef,
	}, true
}

// suspensionSummary is the human-readable line recorded in the leaf and
// journal. The technical cause stays in the journal decision column.
func suspensionSummary(suspension Suspension) string {
	if strings.TrimSpace(suspension.Question) != "" {
		if strings.TrimSpace(suspension.Finding) != "" {
			return suspension.Question + "\n" + suspension.Finding
		}
		return suspension.Question
	}
	if strings.TrimSpace(suspension.Finding) != "" {
		return suspension.Finding
	}
	return suspension.Reason
}

// stateWorkloadOf reads the machine's declared workload cgroup profile and
// concurrency limit group for one state. A missing or unreadable machine
// leaves both empty; the snapshot still records the state.
func stateWorkloadOf(planning planningRecord, state string) (string, string) {
	m, err := machine.Load(planning.MachinePath)
	if err != nil {
		return "", ""
	}
	return m.WorkloadCGroup(state), m.ConcurrencyLimitGroup(state)
}

// stateKindOf reads the machine's declared kind for one state. A missing or
// unreadable machine is work: the stop record must still be written.
func stateKindOf(planning planningRecord, state string) string {
	m, err := machine.Load(planning.MachinePath)
	if err != nil {
		return machine.StateKindWork
	}
	kind, err := m.StateKind(state)
	if err != nil {
		return machine.StateKindWork
	}
	return kind
}

// storedDecisionApplies reports whether a stored decision answers the
// currently suspended step. A decision left over from an earlier step must not
// be injected into a new step or a different escalation.
func storedDecisionApplies(planning planningRecord, decision *DecisionRecord) bool {
	if decision == nil {
		return false
	}
	workflow, err := readWorkflowRecord(planning)
	if err != nil || workflow == nil || workflow.Status != StatusSuspended || workflow.Suspension == nil {
		return false
	}
	correlation := readEscalationCorrelation(workflow.Suspension.DecisionRef)
	if correlation == "" {
		return true
	}
	return decision.CorrelationID == correlation
}

// readEscalationCorrelation reads the correlation ID from the escalation
// record a suspension points at. A missing or old record has no ID.
func readEscalationCorrelation(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var record struct {
		Version       int    `json:"version"`
		CorrelationID string `json:"correlationId"`
	}
	if json.Unmarshal(raw, &record) != nil || record.Version != 1 {
		return ""
	}
	return strings.TrimSpace(record.CorrelationID)
}

// stepQuestion is the question record Klipspringer writes beside a step.
type stepQuestion struct {
	Question      string
	Finding       string
	DecisionRef   string
	CorrelationID string
	At            string
	Refused       bool
}

// readStepQuestion reads Klipspringer's question records from the stopped
// step's directory. A missing record is not an error.
func readStepQuestion(instanceDir string) (stepQuestion, bool) {
	if strings.TrimSpace(instanceDir) == "" {
		return stepQuestion{}, false
	}
	escalationPath := filepath.Join(instanceDir, "escalation.json")
	if raw, err := os.ReadFile(escalationPath); err == nil {
		var escalation struct {
			Version       int    `json:"version"`
			CorrelationID string `json:"correlationId"`
			Step          string `json:"step"`
			At            string `json:"at"`
			Question      string `json:"question"`
			Decision      string `json:"decision"`
			Reason        string `json:"reason"`
			Owner         string `json:"owner"`
		}
		if json.Unmarshal(raw, &escalation) == nil && escalation.Version == 1 {
			record := stepQuestion{
				Question: escalation.Question, Finding: escalation.Reason,
				DecisionRef: escalationPath, CorrelationID: escalation.CorrelationID,
				At: escalation.At, Refused: escalation.Decision != "answer",
			}
			if owner := strings.TrimSpace(escalation.Owner); owner != "" {
				if record.Finding == "" {
					record.Finding = "owned by " + owner
				} else {
					record.Finding += "; owned by " + owner
				}
			}
			if record.Question == "" {
				record.Question = "The route is suspended for an operator decision."
			}
			if record.Question != "" || record.Finding != "" {
				return record, true
			}
		}
	}
	questionPath := filepath.Join(instanceDir, "question.json")
	responsePath := filepath.Join(instanceDir, "query.response.json")
	var questionRecord struct {
		At       string `json:"at"`
		Question struct {
			Questions []struct {
				Question string `json:"question"`
			} `json:"questions"`
		} `json:"question"`
	}
	record := stepQuestion{}
	if raw, err := os.ReadFile(questionPath); err == nil {
		if json.Unmarshal(raw, &questionRecord) == nil {
			parts := make([]string, 0, len(questionRecord.Question.Questions))
			for _, item := range questionRecord.Question.Questions {
				if strings.TrimSpace(item.Question) != "" {
					parts = append(parts, strings.TrimSpace(item.Question))
				}
			}
			record.Question = strings.Join(parts, "\n")
			record.At = questionRecord.At
		}
	}
	var response struct {
		At       string `json:"at"`
		Response struct {
			Decision string `json:"decision"`
			Reason   string `json:"reason"`
			Owner    string `json:"owner"`
		} `json:"response"`
	}
	record.Refused = record.Question != ""
	if raw, err := os.ReadFile(responsePath); err == nil {
		if json.Unmarshal(raw, &response) == nil {
			record.Finding = strings.TrimSpace(response.Response.Reason)
			record.DecisionRef = responsePath
			record.At = response.At
			record.Refused = response.Response.Decision != "answer"
			if owner := strings.TrimSpace(response.Response.Owner); owner != "" {
				if record.Finding == "" {
					record.Finding = "owned by " + owner
				} else {
					record.Finding += "; owned by " + owner
				}
			}
		}
	}
	if record.Question == "" && record.Finding == "" {
		return stepQuestion{}, false
	}
	if record.Question == "" {
		record.Question = "The route is suspended for an operator decision."
	}
	return record, true
}

// terminalCompletionFromEvidence reads the completion fields the terminal
// state's agent persisted. The first artifact carrying an outcome wins.
func terminalCompletionFromEvidence(records []EvidenceRecord) (TerminalCompletion, bool) {
	for _, record := range records {
		body, err := os.ReadFile(record.Artifact)
		if err != nil {
			continue
		}
		var terminal TerminalCompletion
		if json.Unmarshal(body, &terminal) != nil {
			continue
		}
		if terminal.Outcome != "" {
			return terminal, true
		}
	}
	return TerminalCompletion{}, false
}

// decisionLogSummary is the journal line for an accepted decision.
func decisionLogSummary(decision *DecisionRecord) string {
	if decision == nil {
		return ""
	}
	parts := []string{"decision=" + decision.Decision}
	if decision.CorrelationID != "" {
		parts = append(parts, "correlation="+decision.CorrelationID)
	}
	if decision.Outcome != "" {
		parts = append(parts, "outcome="+decision.Outcome)
	}
	if decision.AuthorizedBy != "" {
		parts = append(parts, "authorizedBy="+decision.AuthorizedBy)
	}
	if decision.Answer != "" {
		parts = append(parts, "answer="+decision.Answer)
	}
	return strings.Join(parts, " ")
}

// decisionFromEvidence reads the authorised disposition a holding state wrote
// into its evidence. A route that decides to close in-run carries the decision
// in that artifact; it does not have a separate --decision-file.
func decisionFromEvidence(records []EvidenceRecord) *DecisionRecord {
	for _, record := range records {
		body, err := os.ReadFile(record.Artifact)
		if err != nil {
			continue
		}
		var document struct {
			Outcome         string `json:"outcome"`
			TerminalOutcome string `json:"terminalOutcome"`
			CorrelationID   string `json:"correlationId"`
			AuthorizedBy    string `json:"authorizedBy"`
			Reason          string `json:"reason"`
			DecidedAt       string `json:"decidedAt"`
		}
		if json.Unmarshal(body, &document) != nil {
			continue
		}
		if document.Outcome != "abandon" || document.TerminalOutcome == "" {
			continue
		}
		decision := &DecisionRecord{
			V: 1, Decision: "disposition", Outcome: document.TerminalOutcome,
			CorrelationID: document.CorrelationID,
			AuthorizedBy:  document.AuthorizedBy, Reason: document.Reason, DecidedAt: document.DecidedAt,
		}
		if ValidateDecision(decision) == nil {
			return decision
		}
	}
	return nil
}

// terminalCompletion reads and validates the completion the terminal state's
// agent persisted. A route does not become terminal because its state name is
// in terminalStates; it becomes terminal because this contract is satisfied.
func terminalCompletion(records []EvidenceRecord, decision *DecisionRecord, state string) (TerminalCompletion, error) {
	terminal, ok := terminalCompletionFromEvidence(records)
	if !ok {
		return TerminalCompletion{}, fmt.Errorf("%w: terminal state %q evidence does not declare an outcome", ErrExecution, state)
	}
	if !terminal.Delivered && decision != nil {
		if terminal.AuthorizedBy == "" {
			terminal.AuthorizedBy = decision.AuthorizedBy
		}
		if terminal.Reason == "" {
			terminal.Reason = decision.Reason
		}
		if terminal.DecidedAt == "" {
			terminal.DecidedAt = decision.DecidedAt
		}
	}
	if err := ValidateTerminalCompletion(terminal, decision); err != nil {
		return TerminalCompletion{}, fmt.Errorf("%w: terminal state %q: %v", ErrExecution, state, err)
	}
	return terminal, nil
}

// terminalSummary is the journal/@state line for a completion.
func terminalSummary(terminal TerminalCompletion) string {
	summary := "outcome=" + terminal.Outcome + fmt.Sprintf(" delivered=%t", terminal.Delivered)
	if !terminal.Delivered && terminal.AuthorizedBy != "" {
		summary += " authorizedBy=" + terminal.AuthorizedBy
	}
	return summary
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

// ValidateDependency is the write-time shape of a declared dependency wait.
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
		wakeWhen = WakeWhenTerminal
	}
	if wakeWhen != WakeWhenTerminal && !validOutcome(wakeWhen) {
		return "", "", fmt.Errorf("wakeWhen %q must be terminal or a completion outcome", wakeWhen)
	}
	return dependsOn, wakeWhen, nil
}

// dependencyRecord reads the declared dependency's version-2 workflow record.
func dependencyRecord(planning planningRecord, ref string) (*WorkflowRecord, bool) {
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
			return nil, false
		}
		repository, number, err := registry.ParseRef(ref)
		if err != nil {
			return nil, false
		}
		layout, err := storage.Derive(planning.StorageRoot, repository, number)
		if err != nil {
			return nil, false
		}
		stateDir = layout.StateDir
	}
	body, err := os.ReadFile(filepath.Join(stateDir, "workflow.json"))
	if err != nil {
		return nil, false
	}
	record, err := DecodeWorkflowRecord(body)
	if err != nil {
		return nil, false
	}
	return &record, true
}

type dependencyDecision struct {
	state  string
	attrs  Suspension
	reason string
}

// evaluateDependency decides the suspension state for a declared dependency.
func evaluateDependency(planning planningRecord, dependsOn, wakeWhen string, now func() time.Time) (dependencyDecision, error) {
	dependsOn, wakeWhen, err := ValidateDependency(dependsOn, wakeWhen)
	if err != nil {
		return dependencyDecision{}, err
	}
	if dependsOn == "" {
		return dependencyDecision{}, nil
	}
	if now == nil {
		now = time.Now
	}
	since := now().UTC().Format(time.RFC3339Nano)
	record, found := dependencyRecord(planning, dependsOn)
	if found && record.Status == StatusTerminal && record.Terminal != nil {
		if wakeWhen == WakeWhenTerminal || record.Terminal.Outcome == wakeWhen {
			return dependencyDecision{}, nil
		}
		return dependencyDecision{
			state: StatusSuspended,
			attrs: Suspension{
				Reason: ReasonDecision, Since: since,
				Finding: fmt.Sprintf("dependency %s closed with outcome %s, not %s", dependsOn, record.Terminal.Outcome, wakeWhen),
				Dependency: &DependencySuspension{
					DependsOn: dependsOn, WakeWhen: wakeWhen,
				},
			},
			reason: fmt.Sprintf("dependency %s closed with outcome %s", dependsOn, record.Terminal.Outcome),
		}, nil
	}
	return dependencyDecision{
		state: StatusSuspended,
		attrs: Suspension{
			Reason: ReasonDependency, Since: since,
			Finding: fmt.Sprintf("waiting for dependency %s to reach %s", dependsOn, wakeWhen),
			Dependency: &DependencySuspension{
				DependsOn: dependsOn, WakeWhen: wakeWhen,
			},
		},
		reason: fmt.Sprintf("waiting for dependency %s to reach %s", dependsOn, wakeWhen),
	}, nil
}

// holdForDependency records a declared dependency wait and parks the run. The
// journal row is not a visit: replay ignores it.
func holdForDependency(planning planningRecord, options Options, document *machine.Machine, journal *Journal, runDir, current string, now func() time.Time) (string, bool, error) {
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
	kind := "work"
	if current != "" {
		if derived, kindErr := document.StateKind(current); kindErr == nil {
			kind = derived
		}
	}
	recordWorkflow(planning, "", "", WorkflowRecord{
		State: current, StateKind: kind, Status: StatusSuspended, Suspension: &decision.attrs,
	}, now)
	if leaf, _, leafErr := resolveLeaf(planning, runDir, ""); leafErr == nil && leaf != "" {
		markSuspended(planning, leaf, registryBucket(decision.attrs.Reason))
	}
	return decision.reason, true, nil
}
