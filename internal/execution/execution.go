// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package execution walks one accepted route, one agent instance per state visit.
//
// A state is complete only when its required evidence is named by the agent and
// every artifact exists and hashes; a missing artifact or an absent evidence name
// stops the route at that state. Where the walk goes next is not planned: the
// machine's guards are evaluated against the evidence just produced, and exactly
// one edge fires. Every transition is journaled, and a resumed run replays the
// journal — re-selecting each recorded edge from its recorded evidence — so a
// resume continues the walk instead of restarting it.
package execution

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ayode-institute/hartebeest/internal/announcement"
	"github.com/ayode-institute/hartebeest/internal/config"
	"github.com/ayode-institute/hartebeest/internal/klipspringer"
	"github.com/ayode-institute/hartebeest/internal/lease"
	"github.com/ayode-institute/hartebeest/internal/lifecycle"
	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/preflight"
	"github.com/ayode-institute/hartebeest/internal/reply"
	"github.com/ayode-institute/hartebeest/internal/request"
	"github.com/ayode-institute/hartebeest/internal/route"
	"github.com/ayode-institute/hartebeest/internal/router"
	"github.com/ayode-institute/hartebeest/internal/schema"
	"github.com/ayode-institute/hartebeest/internal/stepwatch"
	"github.com/ayode-institute/kudu"
)

// ErrExecution classifies every route-execution refusal.
var ErrExecution = errors.New("route execution refused")

// maxPlanningRecordBytes bounds the planning receipt read back.
const maxPlanningRecordBytes = 1 << 20

// Options is one execution. The route names the run directory; the planning
// receipt in that directory supplies the configuration, machine and checkout.
type Options struct {
	RoutePath string

	Klipspringer string
	OpenCode     string
	Blesbok      string
	ProviderID   string

	ReadyTimeout time.Duration
	IdleTimeout  time.Duration
	// MaxDuration is the per-step active cap forwarded to the reply reader.
	MaxDuration time.Duration
	// RouteMaxDuration is the hard wall-clock cap across the whole route
	// attempt. It is enforced in the execution loop and as a reply deadline;
	// zero falls back to the plan's frozen MaxDurationSeconds.
	RouteMaxDuration time.Duration
	// ToolTimeout bounds one open tool call. A state may override it with
	// machine State.ToolTimeout; zero uses stepwatch.DefaultToolTimeout.
	ToolTimeout time.Duration

	// LifecycleTimeouts overrides script bounds; zero values use the defaults.
	LifecycleTimeouts lifecycle.Timeouts

	Env      []string
	Password string
	Report   string
	// TmpRoot and ChildEnvironment are the local runtime policy compiled into
	// every step launch. They come from the operator overlay, never from a
	// repository.
	TmpRoot          string
	ChildEnvironment []string

	// StorageRoot is the storage-v2 root. A plan that froze its storage
	// geometry carries it; the flag lets an older run be resumed against a
	// root and is refused when it disagrees with the plan's.
	StorageRoot string

	// AcceptEvidence is the operator's acceptance at invocation: every step's
	// evidence is checked mechanically, and the operator has authorized the
	// route to advance on it. There is no implicit mode.
	AcceptEvidence bool

	// DisableNudge turns off the checkpoint nudge. Tests that assert reply
	// sequencing use it: the nudge polls the session, and a fixture that counts
	// every request would see one reply consumed by the poll.
	DisableNudge bool

	// LeaseClient, when set, backs the route's leases instead of a Kudu client
	// opened over the planning sassaby root. Tests inject one; production leaves
	// it nil so the store is the mounted one the plan names.
	LeaseClient lease.Client
	// LeaseTTL overrides the lease lifetime. Zero takes the package default.
	LeaseTTL time.Duration
	// LeaseRetryInterval is how long a blocked acquisition waits before the next
	// attempt. Zero takes DefaultLeaseRetryInterval; the delay backs off
	// exponentially up to a bounded maximum.
	LeaseRetryInterval time.Duration
	// LeasePendingTimeout bounds how long a route may wait for a held lease before
	// the pending record is marked overdue. Zero takes DefaultLeasePendingTimeout;
	// a negative value disables the overdue marker. Waiters never stop or lose
	// their queue ticket merely because the marker passes.
	LeasePendingTimeout time.Duration

	// DecisionPath is the authorised decision record that resumes a suspended
	// route or supplies a non-delivery completion. It is read once, validated,
	// copied into the route state, and logged in the journal.
	DecisionPath string
	// Decision is the decoded decision record, populated by Run from DecisionPath.
	Decision *DecisionRecord

	// DependsOn names another issue or route this launch waits for, and WakeWhen
	// is the terminal condition that wakes it: "terminal" (default) or a
	// completion outcome. When the dependency has not reached it, the writer
	// records a dependency suspension and parks the run.
	DependsOn string
	WakeWhen  string

	// Announcement is the per-issue tracker binding frozen by the plan. It is
	// the only hook source; absent means the route announces nothing.
	Announcement *announcement.Announcement

	Now func() time.Time
}

// StepResult records what happened to one visit of one state.
type StepResult struct {
	StepID         string
	State          string
	Agent          string
	From           string
	To             string
	Status         string
	Evidence       []EvidenceRecord
	InstanceRunDir string
}

// Outcome is the result of one execution, including a stopped run.
type Outcome struct {
	// IssueRef is the canonical issue this run addresses, carried so a hook can
	// announce a stop without re-reading the registry.
	IssueRef     string
	Announcement *announcement.Announcement
	RunDir       string
	RoutePath    string
	JournalPath  string
	Steps        []StepResult
	Stopped      string
	Terminal     string
	// Retryable reports a stop the harness caused where one relaunch of the
	// same step is safe: a refusal whose steer never reached a live session.
	// The caller may run the route once more; the second stop stands.
	Retryable bool

	storage *runStorage
}

// freezeReport copies the model-validation report into the run's inputs, once,
// and returns that path. A report that cannot be read is left where it was: the
// launch reports the refusal itself rather than hiding it behind a copy.
func freezeReport(path, runDir string) (string, error) {
	target := filepath.Join(runDir, "inputs", "model-validation-report.json")
	body, err := os.ReadFile(path)
	if err != nil {
		// The run already holds a copy: a source that cannot be read at this
		// instant is not a reason to refuse the step.
		if frozen, readErr := os.ReadFile(target); readErr == nil && len(frozen) > 0 {
			return target, nil
		}
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return "", err
	}
	if existing, err := os.ReadFile(target); err == nil && bytes.Equal(existing, body) {
		return target, nil
	}
	if err := os.WriteFile(target, body, 0o600); err != nil {
		return "", err
	}
	return target, nil
}

// Report is the read-only view `status` prints and serializes as JSON.
type Report struct {
	RunID    string       `json:"runId"`
	Route    *route.Route `json:"route,omitempty"`
	Entries  []Entry      `json:"entries,omitempty"`
	IssueDir string       `json:"issueDir,omitempty"`
	// State is the last @state row: the current route state/result. It is nil
	// when the run has not selected an issue or has no row yet.
	State *StateRow `json:"state,omitempty"`
	// Lease is the writer's local lease snapshot, when one was recorded. A nil
	// value with LeaseError empty means the writer recorded nothing.
	Lease      *LeaseRecord `json:"lease,omitempty"`
	LeaseError string       `json:"leaseError,omitempty"`
}

type planningRecord struct {
	Version            int                        `json:"version"`
	RunID              string                     `json:"runId"`
	ConfigPath         string                     `json:"configPath"`
	MachinePath        string                     `json:"machinePath"`
	Cwd                string                     `json:"cwd"`
	StateRoot          string                     `json:"stateRoot"`
	StorageRoot        string                     `json:"storageRoot,omitempty"`
	IssueDir           string                     `json:"issueDir,omitempty"`
	LogDir             string                     `json:"logDir,omitempty"`
	PlanDir            string                     `json:"planDir,omitempty"`
	EvidenceDir        string                     `json:"evidenceDir,omitempty"`
	StateDir           string                     `json:"stateDir,omitempty"`
	Project            string                     `json:"project,omitempty"`
	Issue              int                        `json:"issue,omitempty"`
	SassabyRoot        string                     `json:"sassabyRoot"`
	Report             string                     `json:"report,omitempty"`
	RegistryRoot       string                     `json:"registryRoot,omitempty"`
	RegistryLeaf       string                     `json:"registryLeaf,omitempty"`
	IssueRef           string                     `json:"issueRef,omitempty"`
	Announcement       *announcement.Announcement `json:"announcement,omitempty"`
	PlannerAgent       string                     `json:"plannerAgent"`
	Context            string                     `json:"context,omitempty"`
	MaxDurationSeconds int64                      `json:"maxDurationSeconds,omitempty"`
	Preflight          *preflight.Summary         `json:"preflight,omitempty"`
	preflightDelta     *lifecycle.Delta
}

type manifest struct {
	Inputs []inputRecord `json:"inputs"`
}

// inputRecord is one frozen input the plan recorded, named so the repin and the
// verifier can share it rather than each restating the shape.
type inputRecord struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// walk is the state the router carries between visits.
type walk struct {
	history  []router.Evidence
	upstream []EvidenceRecord
	handoff  *Handoff
	// decision is the most recent authorised disposition a completed holding
	// state recorded. It travels with the walk so a later terminal can close on
	// it without a second --decision-file.
	decision  *DecisionRecord
	lastState string
	visits    map[string]int
	attempts  map[string]int
	// visited is the states the walk actually entered, in order. It is what a
	// resumed run replays into its lease-span schedule: the ledger knows the
	// transitions, so it can tell whether a span was open at the stop and
	// whether a later start is a new epoch.
	visited []string
	// workAttempts counts the stops this state's own work caused. The retry
	// budget is spent from here and from completions, never from an
	// infrastructure failure: a provider that closed mid-stream is not a
	// seventh attempt at the work.
	workAttempts map[string]int
	// convergence is the record of the convergence that routed the walk into
	// the current state, reconstructed from the routed journal row on resume.
	// It is prompt context only; it changes no gate, handoff or evidence rule.
	convergence *ConvergenceRecord
}

// recordStop accounts one failed attempt. Only a failure the work caused spends
// the budget; an infrastructure stop is retried on its own.
func (w *walk) recordStop(state, failure string) {
	if failure != failureInfrastructure {
		w.workAttempts[state]++
	}
}

// retryBudgetUsed is what maxVisits bounds: completions plus failures the work
// caused. Infrastructure stops are retried without consuming it.
func (w *walk) retryBudgetUsed(state string) int {
	return w.visits[state] + w.workAttempts[state]
}

func newWalk() *walk {
	return &walk{visits: map[string]int{}, attempts: map[string]int{}, workAttempts: map[string]int{}}
}

// enteredState appends a state to the visit sequence. Consecutive duplicates
// are the same entry: the journal writes both a completed row and a routed row
// for one transition, and only the state change matters to a span.
func (w *walk) enteredState(state string) {
	if state == "" {
		return
	}
	if len(w.visited) > 0 && w.visited[len(w.visited)-1] == state {
		return
	}
	w.visited = append(w.visited, state)
}

// replay folds the journal into the walk's current position. A completed entry
// re-selects its edge from its own recorded evidence, so the resume follows the
// same branches the run took; a stopped entry leaves the walk parked on that
// state, to be retried.
func replay(m *machine.Machine, accepted *route.Route, entries []Entry) (*walk, string, []StepResult, error) {
	position := newWalk()
	var replayed []StepResult
	current := accepted.Entry
	position.enteredState(current)
	previous := ""
	for index, entry := range entries {
		switch entry.Outcome {
		case "completed", "stopped":
		case "steer":
			// An intervention is recorded so a later investigation can see it; it
			// moves neither the walk nor the visit counters.
			continue
		case "decision":
			// The operator's authorised decision is logged for the record. It
			// moves neither the walk nor the visit counters; the step it resumes
			// re-enters at its own state.
			continue
		case "progress":
			// A checkpoint records what an attempt had produced, not that it
			// completed. It moves neither the walk nor the visit counters.
			continue
		case "contract.correction":
			// An attempt's output did not meet the step's contract and the agent
			// was asked to correct it inside the same visit. The correction is
			// evidence about that attempt, not a step of the walk: refusing the
			// row made every route that ever corrected a schema unresumable
			// (#8666: "journal entry 9 has outcome \"contract.correction\"").
			continue
		case "lease":
			// A step recorded the lease it took for its locks. The lease belongs
			// to the visit, not to the walk: it neither advances a state nor
			// counts an attempt, and a resumed visit mints or adopts its own.
			// Refusing the row made every leased route unresumable (#8123:
			// "journal entry 62 has outcome \"lease\"").
			continue
		case "dependency-wait":
			// A declared dependency was not satisfied when the run was launched.
			// The wait is not a visit: the walk never entered the state, so a
			// resume after the dependency completes starts where this run left
			// off and the wait spends none of the state's budget.
			continue
		case "lease-release":
			// The writer recorded the lease it gave back on the way out. Like the
			// acquisition row it is evidence about the hold, not a step of the
			// walk, so a resume ignores it.
			continue
		case "lifecycle.environment", "lifecycle.init", "lifecycle.deinit":
			// Lifecycle evidence belongs to the current visit and moves no walk state.
			continue
		case "preflight.verify", "preflight.refresh", "preflight.deinit":
			// Route-wide preparation evidence moves no walk state and spends no visit.
			continue
		case "preparation.refreshed":
			// A preparation record reconciled to a previously journaled,
			// machine-declared worktree HEAD transition. It moves no walk state
			// and spends no visit.
			continue
		case "hook-failed":
			// A state-transition hook that could not answer passes the transition — the
			// answer already met the state's own checks — but the failure is recorded so
			// a seam that never runs cannot be invisible. It moves nothing.
			continue
		case "exonerated":
			// A stop an operator judged to be the harness's fault rather than the
			// work's. The stop stays in the journal; this entry stops the state being
			// charged for it, because a budget that counts the harness's own defects
			// abandons work the harness broke. `attempts` is NOT decremented: it names
			// instance directories, and reusing an id would land on an existing one.
			if entry.State != current {
				return nil, "", nil, fmt.Errorf("%w: journal entry %d exonerates %q, but the walk is at %q",
					ErrExecution, index+1, entry.State, current)
			}
			if position.workAttempts[entry.State] > 0 {
				position.workAttempts[entry.State]--
			}
			continue
		case "repinned":
			// An operator authorised a change to a frozen input, and the digests were
			// re-recorded with a reason. It moves neither the walk nor the counters.
			continue
		case "routed":
			// The routed entry is the authority on the walk that actually ran.
			// A completed entry re-selects its edge from the verdict evidence,
			// but convergence can override that edge (a repeated finding routes
			// to disposition while the verdict still says approve). Trusting the
			// re-selection instead refused exactly that journal on resume.
			if entry.FromState != previous {
				return nil, "", nil, fmt.Errorf("%w: journal entry %d routed %q -> %q, but the walk was at %q",
					ErrExecution, index+1, entry.FromState, entry.ToState, previous)
			}
			current = entry.ToState
			position.convergence = entry.Convergence
			position.enteredState(current)
			continue
		default:
			return nil, "", nil, fmt.Errorf("%w: journal entry %d has outcome %q", ErrExecution, index+1, entry.Outcome)
		}
		if entry.Outcome == "stopped" && entry.State != current && current != "" && index > 0 {
			// A run stopped between a completed visit and the next step's launch:
			// the record still names the completed step, but the walk had already
			// advanced. The attempt belongs to the state it reached, so a resume
			// retries that phase instead of refusing the journal.
			before := entries[index-1]
			if before.Outcome == "completed" && before.State == entry.State && before.StepID == entry.StepID {
				position.attempts[current]++
				position.recordStop(current, entry.Failure)
				continue
			}
		}
		position.attempts[entry.State]++
		if entry.State != current {
			return nil, "", nil, fmt.Errorf("%w: journal entry %d concerns %q, but the walk is at %q",
				ErrExecution, index+1, entry.State, current)
		}
		if entry.Outcome == "stopped" {
			position.recordStop(entry.State, entry.Failure)
			continue
		}
		replayed = append(replayed, StepResult{
			StepID: entry.StepID, State: entry.State, Agent: entry.Agent,
			Status: "skipped", Evidence: entry.Evidence, InstanceRunDir: entry.InstanceRunDir,
		})
		position.visits[entry.State]++
		position.upstream = entry.Evidence
		position.handoff = entry.Handoff
		position.lastState = entry.State
		if m.IsHolding(entry.State) {
			if recorded := decisionFromEvidence(entry.Evidence); recorded != nil {
				position.decision = recorded
			}
		}
		for _, record := range entry.Evidence {
			position.history = append(position.history, router.Evidence{Name: record.Name, Path: record.Artifact})
		}
		if m.IsTerminal(entry.State) {
			previous, current = entry.State, ""
			continue
		}
		_, next, err := advance(m, position, entry.State, position.history)
		if err != nil {
			return nil, "", nil, fmt.Errorf("%w: replaying %s: %v", ErrExecution, entry.StepID, err)
		}
		previous, current = entry.State, next
	}
	// A completed entry's re-selected edge is provisional: a following routed
	// entry is authoritative because convergence can override it. Append only what
	// the walk actually entered. When the journal ends without a routed row, the
	// re-selected next state is the resumed current state.
	position.enteredState(current)
	return position, current, replayed, nil
}

// advance selects the edge out of a state and applies the machine's exhaustion
// bound. A state that has used up maxVisits sends the walk to the declared
// onExhausted terminal, so a bounded loop ends in a terminal with a reason
// rather than halting with none.
func advance(m *machine.Machine, position *walk, from string, history []router.Evidence) (router.Decision, string, error) {
	decision, err := router.Select(router.Input{Machine: m, From: from, History: history})
	if err != nil {
		return decision, "", err
	}
	// A suspending edge parks in place and spends none of the state's visit
	// budget; exhaustion cannot redirect it to another state.
	if decision.Edge.Suspend != nil {
		return decision, decision.To, nil
	}
	next := decision.To
	if position.visits[next] >= m.MaxVisits && m.OnExhausted != "" && m.OnExhausted != next {
		next = m.OnExhausted
	}
	return decision, next, nil
}

// Run executes the accepted route. Completed visits recorded in the journal are
// replayed, so the same entry point serves a first run and a resume.
func Run(ctx context.Context, options Options) (*Outcome, error) {
	if !options.AcceptEvidence {
		return nil, fmt.Errorf("%w: execution requires the operator's evidence acceptance (--accept evidence)", ErrExecution)
	}
	routePath, err := filepath.Abs(options.RoutePath)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	runDir := filepath.Dir(routePath)
	planning, err := loadPlanning(runDir)
	if err != nil {
		return nil, err
	}
	// The authorised decision is read once, validated, and copied into the
	// route state. The journal records that it was accepted; the terminal agent
	// and the writer read the copy, never the operator's source path.
	if options.Decision == nil {
		stored, storedErr := readDecisionRecord(decisionRecordPath(planning))
		if storedErr != nil {
			return nil, fmt.Errorf("%w: stored decision: %v", ErrExecution, storedErr)
		}
		if stored != nil && stored.Route != "" && stored.Route != planning.RunID {
			return nil, fmt.Errorf("%w: stored decision belongs to route %q, not %q", ErrExecution, stored.Route, planning.RunID)
		}
		options.Decision = stored
	}
	if strings.TrimSpace(options.DecisionPath) != "" {
		decision, decisionErr := readDecisionRecord(options.DecisionPath)
		if decisionErr != nil {
			return nil, fmt.Errorf("%w: decision: %v", ErrExecution, decisionErr)
		}
		if decision == nil {
			return nil, fmt.Errorf("%w: decision file %s is missing", ErrExecution, options.DecisionPath)
		}
		if decision.Route != "" && decision.Route != planning.RunID {
			return nil, fmt.Errorf("%w: decision belongs to route %q, not %q", ErrExecution, decision.Route, planning.RunID)
		}
		if decision.Route == "" {
			decision.Route = planning.RunID
		}
		if decision.Issue == "" {
			decision.Issue = planning.IssueRef
		}
		if decision.DecidedAt == "" {
			decision.DecidedAt = time.Now().UTC().Format(time.RFC3339)
		}
		suspended, suspendedErr := readWorkflowRecord(planning)
		if suspendedErr != nil {
			return nil, fmt.Errorf("%w: suspension: %v", ErrExecution, suspendedErr)
		}
		if suspended != nil && suspended.Status == StatusSuspended && suspended.Suspension != nil {
			correlation := readEscalationCorrelation(suspended.Suspension.DecisionRef)
			if correlation != "" {
				if decision.CorrelationID == "" {
					return nil, fmt.Errorf("%w: decision must carry correlationId %s", ErrExecution, correlation)
				}
				if decision.CorrelationID != correlation {
					return nil, fmt.Errorf("%w: decision correlationId %q does not match the suspension %q", ErrExecution, decision.CorrelationID, correlation)
				}
			}
			if decision.State == "" {
				decision.State = suspended.State
			}
		}
		if err := writeDecisionRecord(planning, *decision); err != nil {
			return nil, fmt.Errorf("%w: decision record: %v", ErrExecution, err)
		}
		options.Decision = decision
	}
	// The plan freezes the tracker side effect. A route with an announcement
	// never falls back to the process-wide hook.
	if planning.Announcement != nil {
		options.Announcement = planning.Announcement
	}
	configuration, machineDocument, accepted, err := loadPlan(runDir, routePath, planning)
	if err != nil {
		return nil, err
	}
	// A configured arbiter gets a callback endpoint before the first step can
	// ask. Without an arbiter no listener is opened and the question tool
	// escalates directly.
	questionBroker, err := newQuestionBroker(configuration, options, planning, runDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	if questionBroker != nil {
		defer questionBroker.Close()
	}
	data, err := request.Parse([]byte(planning.Context))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	journal, err := OpenJournal(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	defer journal.Close()
	now := options.Now
	if now == nil {
		now = time.Now
	}
	// A declared state may legitimately advance the worktree HEAD (for example
	// an implementing state commits its candidate). When the journal already
	// records that transition, refresh the frozen preparation to the evidenced
	// head before preflight verification; any unproven head change still meets
	// the ordinary P3 refusal inside Verify.
	if _, refreshErr := reconcilePreparationHead(ctx, runDir, &planning, configuration, machineDocument, options, journal, now); refreshErr != nil {
		_ = journal.Append(Entry{RunID: planning.RunID, Outcome: "preflight.verify", Reason: refreshErr.Error(), Preflight: &PreflightRecord{Action: "verify", Status: -1, Reason: refreshErr.Error()}})
		return nil, fmt.Errorf("%w: %v", ErrExecution, refreshErr)
	}
	var frozenPreflight []byte
	preflightReady := false
	if planning.Preflight != nil {
		frozenPreflight, err = readFrozenPreflight(runDir, *planning.Preflight)
		if err != nil {
			_ = journal.Append(Entry{RunID: planning.RunID, Outcome: "preflight.verify", Reason: err.Error(), Preflight: &PreflightRecord{Action: "verify", Status: -1, Reason: err.Error()}})
			return nil, fmt.Errorf("%w: %v", ErrExecution, err)
		}
		verification, verifyErr := preflight.Verify(ctx, *planning.Preflight, frozenPreflight, executionPreflightOptions(planning, options, runDir))
		if verifyErr != nil {
			_ = journal.Append(Entry{RunID: planning.RunID, Outcome: "preflight.verify", Reason: verifyErr.Error(), Preflight: &PreflightRecord{Action: "verify", Status: -1, Reason: verifyErr.Error()}})
			return nil, fmt.Errorf("%w: preparation verification: %v", ErrExecution, verifyErr)
		}
		if verification == nil {
			verifyErr = errors.New("preparation verification returned no result")
			_ = journal.Append(Entry{RunID: planning.RunID, Outcome: "preflight.verify", Reason: verifyErr.Error(), Preflight: &PreflightRecord{Action: "verify", Status: -1, Reason: verifyErr.Error()}})
			return nil, fmt.Errorf("%w: %v", ErrExecution, verifyErr)
		}
		planning.preflightDelta = verification.Delta
		if err := journal.Append(Entry{RunID: planning.RunID, Outcome: "preflight.verify", Preflight: &PreflightRecord{Action: "verify", Status: 0, SHA256: verification.DeltaSHA256}}); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrExecution, err)
		}
		if verification.Refreshed {
			record := &PreflightRecord{Action: "refresh", Status: 0, SHA256: planning.Preflight.IndexSHA256, Flags: []string{"index"}}
			if verification.Command != nil {
				record.Status = verification.Command.Status
				record.Duration = verification.Command.DurationMS
				record.Stdout = verification.Command.Stdout
				record.Stderr = verification.Command.Stderr
			}
			if err := journal.Append(Entry{RunID: planning.RunID, Outcome: "preflight.refresh", Preflight: record}); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrExecution, err)
			}
		}
		preflightReady = true
	}
	// A route that takes a lease must give it back on every way out: a terminal,
	// a stop, an abandoned step or a cancelled context. The release is deferred
	// here, before any step can take one, so no path can skip it.
	var holder *lease.Holder
	// leaseStep and leaseInstance are what the holder's observer publishes with
	// the snapshot; they follow the route as it advances.
	leaseStep, leaseInstance := "", ""
	leaseRecordStarted := false
	schedule := newSpanSchedule(accepted)
	var choicesMu sync.RWMutex
	var choicesSnapshot []LeaseChoiceBinding
	defer func() {
		if holder == nil {
			return
		}
		releaseCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		leaseID := holder.ID()
		keys := holder.Keys()
		releaseErr := holder.Release(releaseCtx)
		if releaseErr != nil {
			fmt.Fprintf(os.Stderr, "hartebeest: release lease: %v\n", releaseErr)
		}
		// A run that never took a lease has nothing to report. A failed release
		// is journaled as a failure: the process is exiting, and the next reader
		// must be able to tell a confirmed release from a hold left to expire.
		if leaseID == "" {
			return
		}
		appendLeaseRelease(journal, planning, leaseStep, leaseInstance, leaseID, keys, releaseErr)
	}()
	// A steer delivered while the run was stopped — or left beside the journal by a run
	// that could not adopt it — is folded in before the walk is replayed, so the record
	// is complete before anything reads it.
	if _, adoptErr := adoptSteers(journal, journal.Path(), runDir); adoptErr != nil {
		return nil, fmt.Errorf("%w: adopting steers written beside the journal: %v", ErrExecution, adoptErr)
	}
	if options.Decision != nil {
		if entryErr := journal.Append(Entry{
			RunID: planning.RunID, Outcome: "decision",
			Decision: decisionLogSummary(options.Decision),
			At:       now().UTC().Format(time.RFC3339Nano),
		}); entryErr != nil {
			return nil, fmt.Errorf("%w: log decision: %v", ErrExecution, entryErr)
		}
	}
	outcome := &Outcome{RunDir: runDir, RoutePath: routePath, JournalPath: journal.Path(), Announcement: planning.Announcement}
	if preflightReady {
		defer func() {
			if outcome.Terminal == "" || !lastCompletedStateIs(journal.Entries(), outcome.Terminal) {
				return
			}
			record, teardownErr := preflight.Teardown(context.Background(), *planning.Preflight, frozenPreflight, runDir, executionPreflightOptions(planning, options, runDir))
			reason := record.Reason
			if teardownErr != nil {
				reason = teardownErr.Error()
			}
			_ = journal.Append(Entry{RunID: planning.RunID, State: outcome.Terminal, Outcome: "preflight.deinit", Reason: reason, Preflight: &PreflightRecord{
				Action: "deinit", Script: "de-init.sh", SHA256: record.ScriptSHA256, Status: deinitStatus(record, teardownErr),
				Duration: record.DurationMS, Stdout: record.Stdout, Stderr: record.Stderr, Reason: reason,
			}})
		}()
	}
	store, err := resolveRunStorage(planning, runDir, options.StorageRoot)
	if err != nil {
		return outcome, err
	}
	if store.enabled() {
		if err := store.ensure(); err != nil {
			return outcome, err
		}
		store.mirrorPlan(runDir)
	}
	outcome.storage = store
	position, current, replayed, err := replay(machineDocument, accepted, journal.Entries())
	if err != nil {
		return outcome, err
	}
	// A resumed process has no in-memory span state. Replay the states the walk
	// actually visited, in order, so a step inside an open span acquires for the
	// current epoch and a step after a definitive exit does not.
	for _, state := range position.visited {
		schedule.advance(state)
	}
	// A resume restores every durable choice binding before any span is
	// re-evaluated, so replay never re-rolls an option already selected. The
	// journal is authoritative; the run-state file is the same binding written
	// before the step started.
	if !schedule.restoreBindingsFromEntries(accepted, journal.Entries()) {
		if saved, saveErr := readLeaseChoicesState(planning); saveErr == nil && saved != nil {
			schedule.restoreBindings(accepted, saved.Bindings)
		}
	}
	choicesSnapshot = schedule.choiceBindings(accepted)
	outcome.Steps = replayed
	// A resume or a new run is the operator acting on the issue: the previous
	// run's finished mark — succeeded or suspended — is the result being
	// acknowledged, so both are cleared before the walk continues. Resolve the
	// address the same way the launch does: a fresh route has no leaf record yet,
	// and its planning issue is still the address that carries the old mark.
	if leaf, _, leafErr := resolveLeaf(planning, runDir, ""); leafErr == nil && leaf != "" {
		clearFinished(planning, leaf)
		// A resume is an assertion that the route is being managed (#8380): the
		// board's entrainment mark and the console's live link are both removed by
		// the stop that preceded it, and no transition re-adds them until the
		// resumed state completes. Announce the resume itself - same hook, same
		// envelope, outcome "resumed" - and re-assert the live link so a reader
		// cannot see a running route as parked.
		// Only a resumed walk announces: a fresh run enters through its own first
		// transition (triaged -> planned), which already announces.
		resumedState := current
		if resumedState != "" && len(replayed) > 0 {
			announce(options.Announcement, runDir, planning.RunID, filepath.Base(runDir),
				resumedState+"->"+resumedState, resumedState, resumedState, "resumed", now)
		}
		markLive(planning, leaf)
	}
	// A completed visit carries the selection that makes the run addressable. If
	// the resolution after that completion failed, the record is missing; replay
	// has just re-derived the walk from the same evidence, so the record is
	// completed before @state is reconciled or another step launches.
	completeLeafRecord(planning, runDir, journal.Entries())
	// The journal is authoritative, so any @state row it implies but the leaf
	// does not hold is filled in before the walk continues. A registry that
	// cannot be written is logged, never a reason to refuse the local record.
	reconcileState(planning, runDir, journal.Entries(), machineDocument, now)
	// A declared dependency is checked at launch, before any visit. A wait is
	// recorded as its own canonical state and journal outcome; it is not a stop
	// and it spends none of the entry state's budget.
	if options.DependsOn != "" {
		reason, held, holdErr := holdForDependency(planning, options, machineDocument, journal, runDir, current, now)
		if holdErr != nil {
			return outcome, holdErr
		}
		if held {
			return outcome, fmt.Errorf("%w: %s", ErrExecution, reason)
		}
	}
	routeStarted := now()
	routeMaxDuration := options.RouteMaxDuration
	if routeMaxDuration == 0 && planning.MaxDurationSeconds > 0 {
		routeMaxDuration = time.Duration(planning.MaxDurationSeconds) * time.Second
	}
	var routeDeadline time.Time
	if routeMaxDuration > 0 {
		routeDeadline = routeStarted.Add(routeMaxDuration)
	}
	for current != "" {
		if ctx.Err() != nil {
			return outcome, ctx.Err()
		}
		step, ok := accepted.StepFor(current)
		if !ok {
			return outcome, fmt.Errorf("%w: state %q has no step in the route", ErrExecution, current)
		}
		state, ok := machineDocument.States[current]
		if !ok {
			return outcome, fmt.Errorf("%w: state %q is not declared by the machine", ErrExecution, current)
		}
		// R7 at run time: a bounded loop, checked before the state is entered
		// again, so an exhausted bound stops rather than starting a dead visit.
		// The bound is the machine's, not the work's: the refusal must not spend
		// the budget it reports, or one refusal makes every later resume dig the
		// same hole.
		if position.retryBudgetUsed(current) >= machineDocument.MaxVisits {
			return stop(outcome, journal, planning, now, current, step, position, visitID(current, position.attempts[current]+1), "",
				infrastructure(fmt.Errorf("state %q has used %d of its %d visits (%d completed, %d stopped for work reasons)",
					current, position.retryBudgetUsed(current), machineDocument.MaxVisits,
					position.visits[current], position.workAttempts[current])))
		}
		id := visitID(current, position.attempts[current]+1)
		instanceDir := filepath.Join(runDir, "steps", id)
		if err := ensureDirectory(instanceDir); err != nil {
			return outcome, err
		}
		kind, kindErr := machineDocument.StateKind(current)
		if kindErr != nil {
			return stop(outcome, journal, planning, now, current, step, position, id, instanceDir, kindErr)
		}
		recordWorkflow(planning, current, id, WorkflowRecord{
			State: current, StateKind: kind, Status: StatusRunning,
		}, now)
		// Background is the material a phase reads once — the issue body and its
		// thread — so only the entry state receives it; every other phase gets the
		// compact facts and its predecessor's brief.
		background := ""
		if current == accepted.Entry {
			background = data.Background
		}
		priorArtifacts, priorDirectory := previousArtifacts(runDir, current, position.attempts[current]+1)
		resume := resumeSection(current, priorArtifacts, priorDirectory)
		if options.Decision != nil {
			resume += decisionSection(options.Decision, current)
		}
		if err := os.WriteFile(filepath.Join(instanceDir, "prompt.txt"),
			stepPrompt(id, current, step, state, machineDocument, router.Env{Cwd: planning.Cwd, Machine: machineDocument, History: position.history}, instanceDir, data.Facts, background, position.upstream, position.handoff, position.convergence, resume), 0600); err != nil {
			return stop(outcome, journal, planning, now, current, step, position, id, instanceDir,
				fmt.Errorf("write step prompt: %w", err))
		}
		packet, ok := configuration.Packet(step.Agent)
		if !ok {
			return stop(outcome, journal, planning, now, current, step, position, id, instanceDir,
				fmt.Errorf("agent %q has no packet", step.Agent))
		}
		report := options.Report
		if report == "" {
			report = planning.Report
		}
		// The validation report is rewritten by the tool that owns it, and a
		// launch that reads it while it is being replaced refuses the step for a
		// file that exists a moment later. The run keeps its own copy: the
		// projection is frozen the same way, for the same reason.
		if report != "" {
			if frozen, err := freezeReport(report, runDir); err == nil {
				report = frozen
			}
		}
		password := options.Password
		if password == "" {
			password = klipspringer.RandomSecret()
		}
		if password == "" {
			return stop(outcome, journal, planning, now, current, step, position, id, instanceDir,
				fmt.Errorf("could not generate a session secret"))
		}
		leaf, issueRef, err := resolveLeaf(planning, runDir, instanceDir)
		if err != nil {
			return stop(outcome, journal, planning, now, current, step, position, id, instanceDir, err)
		}
		if outcome.IssueRef == "" {
			outcome.IssueRef = issueRef
		}
		if questionBroker != nil {
			questionBroker.SetStep(questionStep{
				ID: id, State: current, Agent: step.Agent,
				InstanceDir: instanceDir, Leaf: leaf, IssueRef: issueRef,
			})
		}
		// The step names the MCP servers it requires; the declaration is written
		// beside the prompt so the launch carries a complete, inspectable record
		// of what will be started from the worktree.
		allowPermissions := configuration.MCPPermissionsFor(step.Agent)
		if err := validateMCPAllowlistCoverage(step.MCP, allowPermissions); err != nil {
			return stop(outcome, journal, planning, now, current, step, position, id, instanceDir, infrastructure(err))
		}
		mcpPath := ""
		if len(step.MCP) > 0 {
			mcpPath = filepath.Join(instanceDir, "mcp.worktree.json")
			if err := writeWorktreeMCP(mcpPath, step.MCP, configuration.MCPServers()); err != nil {
				return stop(outcome, journal, planning, now, current, step, position, id, instanceDir, infrastructure(err))
			}
		}
		mcpAllowlistPath := filepath.Join(instanceDir, "mcp.allowlist.json")
		if err := writeMCPAllowlist(mcpAllowlistPath, step.Agent, allowPermissions); err != nil {
			return stop(outcome, journal, planning, now, current, step, position, id, instanceDir, infrastructure(err))
		}
		// A step that declares locks runs under the route's lease. The first locked
		// step of the segment acquires it; every later one reuses the same id, and a
		// step that needs a key outside the held set expands the lease atomically
		// rather than releasing the grants it still needs.
		stepEnv := append([]string{"KLIP_OPENCODE_PASSWORD=" + password}, options.Env...)
		stepEnv = append(stepEnv, leaseEnvironment(planning.SassabyRoot)...)
		stepEnv = append(stepEnv, attributionEnvironment(issueRef, planning.RunID)...)
		if questionBroker != nil {
			stepEnv = append(stepEnv,
				"KLIP_HARTEBEEST_SOCKET="+questionBroker.SocketPath(),
				"KLIP_HARTEBEEST_TOKEN="+questionBroker.Token(),
				"KLIP_QUESTION_TIMEOUT_MS=330000")
		}
		// In span mode the step's keys are whatever spans are open here; a choice
		// span yields candidate complete option key sets rather than a flattened
		// union of every option. The run holds ONE lease and acquires one complete
		// candidate set atomically. Before the first span opens the run holds
		// nothing at all. Legacy routes still declare per-step locks.
		spanMode := len(accepted.NodeLeases) > 0
		ensureKeys := step.Locks
		purpose := "route segment " + current
		var candidates []leaseCandidate
		if spanMode {
			schedule.advance(current)
			candidates = schedule.candidateLeases(accepted)
			ensureKeys = candidateKeyUnion(candidates)
			purpose = "route lease, first span open at " + current
		} else if len(step.Locks) > 0 {
			candidates = []leaseCandidate{{keys: append([]string(nil), step.Locks...)}}
		}
		leaseStep, leaseInstance = current, id
		// The run writer owns the board's live link: the leaf is live from the
		// moment its step begins until the step ends. The link is published before
		// the lease block, so a route waiting for a held lease is still visible: a
		// wait is not a stop and must not read as one.
		markLive(planning, leaf)
		if !leaseRecordStarted {
			// Every live route records "no lease held" before its first span opens.
			// That is different from a missing record, which a reader must report as
			// "not recorded" rather than infer.
			if recordErr := writeLeaseRecord(planning, LeaseRecord{
				State: LeaseStateNone, Step: current, Instance: id,
			}, now); recordErr != nil {
				warnState("lease record: %v", recordErr)
			}
			leaseRecordStarted = true
		}
		// A span that is definitively exited is over for its epoch. Hand its keys
		// back even when the next step needs no lease at all: a later re-entry
		// starts a new acquisition. When another span still needs keys, shrink only
		// the ones the walk has left; the held set stays continuous.
		if spanMode && holder != nil && len(schedule.held) > 0 {
			stale := subtract(schedule.held, ensureKeys)
			if len(stale) > 0 {
				if lost := holder.Lost(); lost != nil {
					if recordErr := writeLeaseRecord(planning, LeaseRecord{State: LeaseStateNone, Step: current, Instance: id}, now); recordErr != nil {
						warnState("lease record: %v", recordErr)
					}
					return stop(outcome, journal, planning, now, current, step, position, id, instanceDir, infrastructure(lost))
				}
				if len(ensureKeys) == 0 {
					leaseID, keys := holder.ID(), holder.Keys()
					if releaseErr := holder.Release(ctx); releaseErr != nil {
						appendLeaseRelease(journal, planning, current, id, leaseID, keys, releaseErr)
						return stop(outcome, journal, planning, now, current, step, position, id, instanceDir, infrastructure(releaseErr))
					}
					appendLeaseRelease(journal, planning, current, id, leaseID, keys, nil)
					schedule.held = nil
				} else {
					leaseID, keys := holder.ID(), holder.Keys()
					if shrinkErr := holder.Shrink(ctx, stale); shrinkErr != nil {
						return stop(outcome, journal, planning, now, current, step, position, id, instanceDir, infrastructure(shrinkErr))
					}
					if holder.ID() == "" {
						appendLeaseRelease(journal, planning, current, id, leaseID, keys, nil)
					}
				}
			}
		}
		if len(candidates) > 0 {
			if holder == nil {
				client := options.LeaseClient
				if client == nil {
					storeRoot := leaseStoreRoot(planning.SassabyRoot)
					opened, openErr := openLeaseStore(storeRoot)
					if openErr != nil {
						return stop(outcome, journal, planning, now, current, step, position, id, instanceDir,
							infrastructure(fmt.Errorf("a locked step needs the lease store at %s: %w", storeRoot, openErr)))
					}
					client = opened
				}
				holderOptions := []lease.Option{}
				if options.LeaseTTL > 0 {
					holderOptions = append(holderOptions, lease.WithTTL(options.LeaseTTL))
				}
				// The observer publishes the hold and its live expiry. It runs from
				// the renewer as well as the run loop, so a renewal moves expiresAt
				// without a reader computing it.
				holderOptions = append(holderOptions, lease.WithObserver(func(snapshot lease.Snapshot) {
					record := heldLeaseRecord(snapshot, leaseStep, leaseInstance)
					choicesMu.RLock()
					record.Choices = append([]LeaseChoiceBinding(nil), choicesSnapshot...)
					choicesMu.RUnlock()
					if recordErr := writeLeaseRecord(planning, record, now); recordErr != nil {
						warnState("lease record: %v", recordErr)
					}
				}))
				holder = lease.New(client, holderOptions...)
			}
			if lost := holder.Lost(); lost != nil {
				if recordErr := writeLeaseRecord(planning, LeaseRecord{State: LeaseStateNone, Step: current, Instance: id}, now); recordErr != nil {
					warnState("lease record: %v", recordErr)
				}
				return stop(outcome, journal, planning, now, current, step, position, id, instanceDir, infrastructure(lost))
			}
			retryInterval := options.LeaseRetryInterval
			if retryInterval <= 0 {
				retryInterval = DefaultLeaseRetryInterval
			}
			pendingTimeout := options.LeasePendingTimeout
			if pendingTimeout == 0 {
				pendingTimeout = DefaultLeasePendingTimeout
			}
			ensure := holder.EnsureQueued
			if spanMode {
				ensure = holder.EnsureExpandingQueued
			}
			var pendingSince time.Time
			attempt := 0
			leaseID := ""
			var selected leaseCandidate
			for {
				if spanMode {
					if recomputed := schedule.candidateLeases(accepted); len(recomputed) > 0 {
						candidates = recomputed
					}
				}
				var pendingCandidates []LeasePendingCandidate
				var acquiredID string
				found := false
				for _, candidate := range candidates {
					if len(candidate.keys) == 0 {
						continue
					}
					attemptResult, leaseErr := ensure(ctx, candidate.keys, kudu.HolderInput{
						Producer: "hartebeest",
						Subject:  issueRef,
						Run:      planning.RunID,
						Instance: id,
					}, purpose)
					if leaseErr != nil {
						return stop(outcome, journal, planning, now, current, step, position, id, instanceDir, infrastructure(leaseErr))
					}
					if attemptResult.LeaseID != "" {
						selected = candidate
						acquiredID = attemptResult.LeaseID
						found = true
						break
					}
					if attemptResult.Wait == nil {
						return stop(outcome, journal, planning, now, current, step, position, id, instanceDir,
							infrastructure(fmt.Errorf("lease attempt for %v produced neither a lease nor a wait", candidate.keys)))
					}
					pending := withQueueWait(schedule.pendingCandidate(accepted, candidate, leaseBlockers(attemptResult.Wait.Blockers)), attemptResult.Wait)
					pendingCandidates = append(pendingCandidates, pending)
				}
				if found {
					leaseID = acquiredID
					if len(selected.bindings) > 0 {
						schedule.applyBindings(selected.bindings)
						list := schedule.choiceBindings(accepted)
						choicesMu.Lock()
						choicesSnapshot = list
						choicesMu.Unlock()
						if stateErr := writeLeaseChoicesState(planning, list, now); stateErr != nil {
							warnState("lease choices state: %v", stateErr)
						}
						record := heldLeaseRecord(holder.Snapshot(), leaseStep, leaseInstance)
						record.Choices = append([]LeaseChoiceBinding(nil), list...)
						if recordErr := writeLeaseRecord(planning, record, now); recordErr != nil {
							warnState("lease record: %v", recordErr)
						}
					}
					break
				}
				if len(pendingCandidates) == 0 {
					return stop(outcome, journal, planning, now, current, step, position, id, instanceDir,
						infrastructure(fmt.Errorf("no lease candidate is available for %s", current)))
				}
				attempt++
				if pendingSince.IsZero() {
					pendingSince = now()
				}
				blockers := flattenCandidateBlockers(pendingCandidates)
				pendingKeys := candidateKeyUnion(candidates)
				tickets := leaseQueueTickets(pendingCandidates)
				ticket, hasTicket := firstQueueCandidate(pendingCandidates)
				var deadline time.Time
				if pendingTimeout > 0 {
					deadline = pendingSince.Add(pendingTimeout)
				}
				overdue := !deadline.IsZero() && !now().Before(deadline)
				leaseSuspension := &LeaseSuspension{
					Pending: append([]string(nil), pendingKeys...), RetryCount: attempt,
					HeldBy: workflowHeldBy(blockers), ExpiresAt: workflowExpiry(blockers),
					Overdue: overdue,
				}
				if hasTicket {
					leaseSuspension.TicketID = ticket.TicketID
					leaseSuspension.Position = ticket.Position
					leaseSuspension.WaitersAhead = ticket.WaitersAhead
					leaseSuspension.TicketExpiresAt = ticket.TicketExpiresAt
				}
				recordWorkflow(planning, current, id, WorkflowRecord{
					State: current, StateKind: kind, Status: StatusSuspended,
					Suspension: &Suspension{
						Reason: ReasonLease, Since: pendingSince.UTC().Format(time.RFC3339Nano),
						Lease: leaseSuspension,
					},
				}, now)
				pending := &LeasePending{
					Keys:     append([]string(nil), pendingKeys...),
					Blockers: blockers,
					Tickets:  tickets,
					Attempt:  attempt,
					Since:    pendingSince.UTC().Format(time.RFC3339Nano),
					Overdue:  overdue,
				}
				if hasTicket {
					pending.TicketID = ticket.TicketID
					pending.Position = ticket.Position
					pending.WaitersAhead = ticket.WaitersAhead
					pending.TicketExpiresAt = ticket.TicketExpiresAt
				}
				if len(pendingCandidates) > 1 || (len(pendingCandidates) == 1 && len(pendingCandidates[0].Choices) > 0) {
					pending.Candidates = pendingCandidates
				}
				if !deadline.IsZero() {
					pending.Deadline = deadline.UTC().Format(time.RFC3339Nano)
				}
				pendingRecord := LeaseRecord{State: LeaseStatePending, Step: current, Instance: id, Pending: pending}
				choicesMu.RLock()
				pendingRecord.Choices = append([]LeaseChoiceBinding(nil), choicesSnapshot...)
				choicesMu.RUnlock()
				if recordErr := writeLeaseRecord(planning, pendingRecord, now); recordErr != nil {
					warnState("lease record: %v", recordErr)
				}
				// Crossing the pending timeout is an overdue marker, not a stop:
				// the route keeps its queue ticket and position, and every held
				// key stays held. Cancellation and process shutdown still stop and
				// cancel the pending ticket through the deferred release below.
				timer := time.NewTimer(leaseRetryDelay(retryInterval, attempt))
				select {
				case <-ctx.Done():
					timer.Stop()
					if recordErr := writeLeaseRecord(planning, LeaseRecord{State: LeaseStateNone, Step: current, Instance: id}, now); recordErr != nil {
						warnState("lease record: %v", recordErr)
					}
					return stop(outcome, journal, planning, now, current, step, position, id, instanceDir,
						infrastructure(fmt.Errorf("lease pending canceled: %s", leaseCandidatesSummary(pendingCandidates))))
				case <-timer.C:
				}
			}
			stepEnv = append(stepEnv, "KUDU_LEASE_ID="+leaseID)
			if spanMode {
				if choices := schedule.activeLeaseChoices(accepted); len(choices) > 0 {
					if encoded, encodeErr := json.Marshal(choices); encodeErr == nil {
						stepEnv = append(stepEnv, "KUDU_LEASE_CHOICES="+string(encoded))
					} else {
						warnState("lease choices environment: %v", encodeErr)
					}
				}
			}
			recordWorkflow(planning, current, id, WorkflowRecord{
				State: current, StateKind: kind, Status: StatusRunning,
			}, now)
			if spanMode {
				schedule.held = append([]string(nil), selected.keys...)
			}
			if entryErr := journal.Append(Entry{
				RunID: planning.RunID, StepID: id, State: current, Agent: step.Agent,
				InstanceRunDir: instanceDir, Outcome: "lease", Reason: leaseID,
				LeaseChoices: schedule.choiceBindings(accepted),
			}); entryErr != nil {
				return stop(outcome, journal, planning, now, current, step, position, id, instanceDir, entryErr)
			}
		}
		// The step declaration is the artifact that authorises what this step may
		// require, so it is what an entry contract describes. Refuse before the
		// agent starts rather than after it has produced work.
		stepContract := configuration.AgentSchemas(step.Agent)
		if err := validateStepEntry(stepContract.Entry, stepContract.EntryPath, current, step); err != nil {
			return stop(outcome, journal, planning, now, current, step, position, id, instanceDir, err)
		}

		timeouts := options.LifecycleTimeouts
		if timeouts.Environment <= 0 {
			timeouts.Environment = lifecycle.DefaultTimeouts.Environment
		}
		if timeouts.Init <= 0 {
			timeouts.Init = lifecycle.DefaultTimeouts.Init
		}
		if timeouts.Deinit <= 0 {
			timeouts.Deinit = lifecycle.DefaultTimeouts.Deinit
		}
		if timeouts.Grace <= 0 {
			timeouts.Grace = lifecycle.DefaultTimeouts.Grace
		}
		visitLifecycle := &stepLifecycle{timeouts: timeouts, workDir: planning.Cwd}
		var liveSession *klipspringer.Session
		teardown := func() error {
			if liveSession != nil {
				clearLive(planning, leaf)
				stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				stopErr := liveSession.Stop(stopCtx)
				cancel()
				if stopErr != nil {
					_ = liveSession.ForceStop(5 * time.Second)
				}
				liveSession = nil
			}
			result := visitLifecycle.teardown()
			if result.Script.Name == "" {
				return nil
			}
			reason := ""
			if err := lifecycleError("deinit", result); err != nil {
				reason = err.Error()
			}
			return journal.Append(Entry{
				RunID: planning.RunID, StepID: id, State: current, Agent: step.Agent,
				InstanceRunDir: instanceDir, Outcome: "lifecycle.deinit", Reason: reason,
				Lifecycle: lifecycleRecord(result, nil), At: now().UTC().Format(time.RFC3339Nano),
			})
		}
		defer func() { _ = teardown() }()
		halt := func(cause error) (*Outcome, error) {
			if err := teardown(); err != nil {
				cause = err
			}
			return stop(outcome, journal, planning, now, current, step, position, id, instanceDir, cause)
		}
		if !routeDeadline.IsZero() && !now().Before(routeDeadline) {
			return halt(infrastructure(&reply.TimeoutError{
				Reason: ReasonMaxDuration,
				Detail: fmt.Sprintf("route max-duration deadline %s reached before step %s could continue",
					routeDeadline.UTC().Format(time.RFC3339), id),
			}))
		}
		headBefore := ""
		if planning.Preflight != nil {
			head, headErr := preflight.Head(ctx, planning.Cwd)
			if headErr != nil {
				return halt(infrastructure(headErr))
			}
			headBefore = head
		}

		if !specialAgent(configuration, step.Agent) {
			scripts, discoverErr := lifecycle.Discover(packet.Dir(), packet)
			if discoverErr != nil {
				return halt(discoverErr)
			}
			if environment, exists := scripts[lifecycle.EnvironmentScript]; exists {
				result, delta := lifecycle.Source(ctx, environment, planning.Cwd, instanceDir,
					declaredEnvironmentNames(stepEnv, options.ChildEnvironment), timeouts)
				reason := ""
				if err := lifecycleError("environment", result); err != nil {
					reason = err.Error()
				}
				if err := journal.Append(Entry{
					RunID: planning.RunID, StepID: id, State: current, Agent: step.Agent,
					InstanceRunDir: instanceDir, Outcome: "lifecycle.environment", Reason: reason,
					Lifecycle: lifecycleRecord(result, delta), At: now().UTC().Format(time.RFC3339Nano),
				}); err != nil {
					return halt(err)
				}
				if result.Err != nil {
					return halt(lifecycleError("environment", result))
				}
				// Delta values remain in unexported, process-local fields; journal
				// records carry only the exported name-and-digest view.
				visitLifecycle.delta = delta
			}
			if deinit, exists := scripts[lifecycle.DeinitScript]; exists {
				visitLifecycle.deinit = &deinit
			}
			if init, exists := scripts[lifecycle.InitScript]; exists {
				result := lifecycle.Run(ctx, init, planning.Cwd, visitLifecycle.delta.ScriptEnvironment(os.Environ()), timeouts.Init, timeouts.Grace)
				reason := ""
				if err := lifecycleError("init", result); err != nil {
					reason = err.Error()
				}
				if err := journal.Append(Entry{
					RunID: planning.RunID, StepID: id, State: current, Agent: step.Agent,
					InstanceRunDir: instanceDir, Outcome: "lifecycle.init", Reason: reason,
					Lifecycle: lifecycleRecord(result, nil), At: now().UTC().Format(time.RFC3339Nano),
				}); err != nil {
					return halt(err)
				}
				if result.Err != nil {
					return halt(lifecycleError("init", result))
				}
			}
		}
		launch := klipspringer.Options{
			Binary:           defaultName(options.Klipspringer, "klipspringer"),
			ConfigPath:       frozenPath(runDir, "agents.projection.json"),
			InstructionsPath: packet.ManifestPath(),
			StateRoot:        filepath.Join(instanceDir, "klipspringer"),
			SassabyRoot:      planning.SassabyRoot,
			ProjectDirectory: planning.Cwd,
			ReadyFile:        filepath.Join(instanceDir, "ready.json"),
			PromptFile:       filepath.Join(instanceDir, "prompt.txt"),
			Report:           report,
			OpenCode:         options.OpenCode,
			Blesbok:          options.Blesbok,
			ProviderID:       options.ProviderID,
			RegistryLeaf:     leaf,
			IssueRef:         issueRef,
			Step:             id,
			LogPath:          filepath.Join(instanceDir, "launch.log"),
			Env:              stepEnv,
			ReadyTimeout:     options.ReadyTimeout,
			TmpRoot:          options.TmpRoot,
			ChildEnvironment: options.ChildEnvironment,
			MCPWorktreePath:  mcpPath,
			MCPAllowlistPath: mcpAllowlistPath,
		}
		if store.enabled() {
			launch.StorageRoot = store.paths.Root
			launch.StateDir = store.paths.StateDir
			launch.LogDir = store.telemetryDir()
		}
		applyLaunchEnvironments(&launch, stepEnv, planning.Preflight, planning.preflightDelta, visitLifecycle.delta)
		envelope, err := klipspringer.Encode(launch)
		if err != nil {
			return halt(infrastructure(err))
		}
		if err := os.WriteFile(filepath.Join(instanceDir, "launch.json"), envelope, 0600); err != nil {
			return halt(infrastructure(err))
		}
		// The checkpoint watcher runs for the instance's lifetime: a step that is
		// stopped halfway still leaves a record of what it had produced, which is
		// what the next visit resumes from.
		instanceStarted := now()
		var progressTracker *progressTracker
		watchEntry := Entry{
			RunID: planning.RunID, StepID: id, State: current, Agent: step.Agent,
			InstanceRunDir: instanceDir,
		}
		stopWatch := watchArtifactsWithProgress(ctx, journal, watchEntry, func(artifacts []Artifact) {
			if progressTracker != nil {
				progressTracker.NoteArtifacts(artifacts)
			}
		})
		session, err := klipspringer.Launch(ctx, launch, filepath.Join(instanceDir, "launch.json"))
		if err != nil {
			stopWatch()
			return halt(infrastructure(err))
		}
		liveSession = session
		// The nudge enforces the draft budget: a step that completes turns without
		// refreshing its checkpoint is told so, once per budget, at a turn boundary.
		// Steers written beside the journal — the only way to record an instruction
		// delivered to a live step — are folded into the journal on the run's own
		// clock, so the journal stays the single record of what the agent was told.
		stopSteers := watchSteers(ctx, journal, filepath.Join(runDir, "journal.jsonl"), runDir)
		// The worker's row identity is the Klipspringer run name. A supervisor
		// observer may be publishing to the same leaf at the same time, so the
		// declaration must select this instance rather than the newest row.
		instance := filepath.Base(session.Ready.RunDir)
		toolTimeout := options.ToolTimeout
		if toolTimeout <= 0 {
			if declared := state.ToolTimeout; declared != "" {
				if parsed, parseErr := time.ParseDuration(declared); parseErr == nil && parsed > 0 {
					toolTimeout = parsed
				}
			}
		}
		if toolTimeout <= 0 {
			toolTimeout = stepwatch.DefaultToolTimeout
		}
		stateDir := effectiveStateDir(planning)
		stopProgress := func() {}
		progressTracker, stopProgress = startProgressTracker(ctx, planning, watchEntry, instance, step.Agent,
			toolTelemetryPath(planning.LogDir), stateDir,
			options.IdleTimeout, toolTimeout, routeDeadline, now)
		defer stopProgress()
		declaration := livenessDeclaration(leaf, stateDir, toolTelemetryPath(planning.LogDir), instance)
		pausedNow := func() bool {
			if declaration == nil {
				return false
			}
			current, ok := declaration(ctx)
			return ok && current.Verdict == "paused"
		}
		stopNudge := func() {}
		if !options.DisableNudge {
			stopNudge = watchNudge(ctx, journal, filepath.Join(runDir, "journal.jsonl"), Entry{
				RunID: planning.RunID, StepID: id, State: current, Agent: step.Agent,
				InstanceRunDir: instanceDir,
			}, sessionClient{URL: session.URL, SessionID: session.SessionID, Password: password}, pausedNow)
		}
		maxDuration := options.MaxDuration
		if maxDuration == 0 && planning.MaxDurationSeconds > 0 {
			maxDuration = time.Duration(planning.MaxDurationSeconds) * time.Second
		}
		source := &reply.HTTP{
			URL: session.URL, SessionID: session.SessionID, Password: password,
			IdleTimeout: options.IdleTimeout, MaxDuration: maxDuration,
			Deadline:    routeDeadline,
			Activity:    gatewayActivity(session.Ready.Gateway.TraceDir),
			Declaration: declaration,
		}
		answer, replyErr := source.LastAssistantAnswer(ctx)
		raw := answer.Text
		stopNudge()
		stopSteers()
		if replyErr != nil && steeredSince(filepath.Join(runDir, "journal.jsonl"), id, instanceStarted) {
			// An interrupted turn is not an answer, but it is also not the end of
			// the step when the interruption was the delivery mechanism for a
			// steer. Wait for the steered turn to appear and complete.
			deadline := time.Now().Add(2 * time.Minute)
			for replyErr != nil && time.Now().Before(deadline) && ctx.Err() == nil {
				select {
				case <-ctx.Done():
				case <-time.After(2 * time.Second):
				}
				if ctx.Err() != nil {
					break
				}
				answer, replyErr = source.LastAssistantAnswer(ctx)
				raw = answer.Text
			}
		}
		// The hook seam: a reply that fails validation is re-asked before the instance
		// is stopped, bounded and journaled. A hook may pass, or instruct the node that
		// just exited, and nothing else — it cannot alter evidence, re-route, or
		// complete the step.
		if replyErr == nil {
			var judge func([]byte) (*TransitionValidatorDecision, error)
			if state.OnExit == hookTransitionValidator && configuration.TransitionValidatorAgent() != "" {
				judge = func(answer []byte) (*TransitionValidatorDecision, error) {
					return runTransitionValidator(ctx, configuration, options, planning,
						runDir, instanceDir, leaf, issueRef, id, current, step.Agent, state, answer, nil, nil)
				}
			}
			raw, replyErr = reaskInvalidReply(ctx, source,
				sessionClient{URL: session.URL, SessionID: session.SessionID, Password: password},
				raw, answer.ID, id, current, state, planning.Cwd, instanceDir, runDir, journal,
				Entry{RunID: planning.RunID, StepID: id, State: current, Agent: step.Agent, InstanceRunDir: instanceDir}, judge,
				machineDocument.RequireHandoff && !stateAllowsSuspend(state), machineDocument.IsTerminal(current))
		}
		stopProgress()
		stopWatch()
		// The agent has produced its answer; the instance is no longer live even
		// while the harness drains it, so the live link cannot outlive the stop
		// row the agent log writes on its way out.
		// The exit contract is corrected HERE, while the session that can still take
		// the correction is alive. Everything the check needs — the answer, the
		// artifacts, the steer channel — exists before this point; after the stop it
		// exists only as a diagnostic nobody can act on.
		if contract := configuration.AgentSchemas(step.Agent); contract.Exit != nil {
			since := answer.ID
			corrected, correctionErr := correctEvidence(contract.Exit, contract.ExitPath, raw, correctionChannel{
				parse: func(raw []byte) ([]EvidenceRecord, error) {
					object, objectErr := reply.ExtractObject(raw)
					if objectErr != nil {
						return nil, objectErr
					}
					records, _, evidenceErr := parseEvidence(object, id, state.Exit, planning.Cwd, instanceDir, runDir)
					return records, evidenceErr
				},
				steer: func(text string) error {
					_, steerErr := (sessionClient{URL: session.URL, SessionID: session.SessionID, Password: password}).steer(ctx, text)
					return steerErr
				},
				read: func() ([]byte, error) {
					// Wait for a turn NEWER than the one just refused. Reading the
					// newest turn again returns the same refused sentence, consumes
					// every correction and stops a session that was about to answer.
					next, nextErr := source.NextAssistantAnswer(ctx, since)
					if nextErr != nil {
						return nil, nextErr
					}
					since = next.ID
					return []byte(next.Text), nil
				},
				onCorrection: func(attempt int, failure *schema.Failure) error {
					return journal.Append(Entry{
						RunID: planning.RunID, StepID: id, State: current, Agent: step.Agent,
						InstanceRunDir: instanceDir, Outcome: "contract.correction",
						Reason: fmt.Sprintf("attempt %d (%s): %s", attempt, contract.ExitPath, failure),
					})
				},
			})
			if correctionErr != nil {
				return halt(correctionErr)
			}
			raw = corrected
		}
		clearLive(planning, leaf)
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		stopErr := session.Stop(stopCtx)
		cancel()
		if replyErr != nil || stopErr != nil {
			// A refused or half-closed step must not leave the instance running:
			// the gateway and the runtime outlive the Klipspringer process, and a
			// run nobody is reading still bills for their calls.
			_ = session.ForceStop(5 * time.Second)
		}
		liveSession = nil
		if err := teardown(); err != nil {
			return halt(infrastructure(err))
		}
		where := entryOf(current, step, position, id, instanceDir)
		if replyErr != nil {
			return halt(infrastructure(replyErr))
		}
		if stopErr != nil {
			return halt(infrastructure(stopErr))
		}
		object, err := reply.ExtractObject(raw)
		if err != nil {
			return halt(err)
		}
		if err := refuseDraft(object); err != nil {
			return halt(err)
		}
		records, rawHandoff, err := parseEvidence(object, id, state.Exit, planning.Cwd, instanceDir, runDir)
		if err == nil && len(state.Evidence) > 0 {
			// The name being present is not the answer being right. Validate the
			// artifact's declared shape HERE, in the step, so an agent can correct
			// its reply instead of the route stopping at routing with the work done.
			err = validateEvidenceShape(id, state.Evidence, records)
		}
		if err == nil {
			// The agent's own exit contract, when it declares one, is checked at
			// the same seam. The artifact names are the machine's; the document
			// shape is the agent's.
			contract := configuration.AgentSchemas(step.Agent)
			err = validateEvidenceSchemas(contract.Exit, contract.ExitPath, id, records)
		}
		if err == nil && step.Spec != nil {
			// A frozen api-check selection is a promise about what RAN. The
			// evidence must cite the same digest and scenario set, or the step
			// cannot claim it executed the plan's selection.
			err = validateSurfaceEvidence(id, step.Spec, records)
		}
		if err != nil {
			return halt(err)
		}
		handoff, err := parseHandoff(rawHandoff, resolveInRoots(runDir, planning.Cwd))
		if err != nil {
			return halt(err)
		}
		// A refused question suspends the route at this state. The step does not
		// advance: the operator's answer re-enters it. The evidence the agent
		// produced is preserved beside the instance for the resume.
		if suspension, ok := questionSuspension(instanceDir, options.Decision, now); ok {
			return stopWithSuspension(outcome, journal, planning, now, current, step, position, id, instanceDir,
				suspension, fmt.Errorf("question refused at state %s", current))
		}
		// This state's own evidence is part of the history the router reads.
		for _, record := range records {
			position.history = append(position.history, router.Evidence{Name: record.Name, Path: record.Artifact})
		}

		// The walk is decided here, from what this state actually produced, and
		// the brief must address the phase that decision reaches. Both are
		// checked before the step is recorded complete, so a step whose stated
		// outcome and routing evidence disagree never counts as a visit.
		//
		// The brief is validated against the edge the evidence selected, not the
		// exhaustion-adjusted target: the revision bound is the machine's to
		// apply, and a node cannot be expected to address a terminal it was never
		// told it had reached.
		decision := router.Decision{}
		next := ""
		convergenceReason := ""
		var convergenceRecord *ConvergenceRecord
		var visitPlanCheck *PlanCheckRecord
		var completion TerminalCompletion
		if machineDocument.IsTerminal(current) {
			if handoff != nil {
				return halt(
					fmt.Errorf("%w: terminal state %q leaves no handoff; there is no phase to address", ErrExecution, current))
			}
			decisionForClose := options.Decision
			if decisionForClose == nil && machineDocument.IsHolding(position.lastState) {
				decisionForClose = position.decision
			}
			if decisionForClose == nil && machineDocument.IsHolding(position.lastState) {
				decisionForClose = decisionFromEvidence(position.upstream)
			}
			completion, err = terminalCompletion(records, decisionForClose, current)
			if err != nil {
				return halt(err)
			}
		} else {
			decision, next, err = advance(machineDocument, position, current, position.history)
			if err != nil {
				return halt(err)
			}
			if decision.Edge.Suspend != nil {
				suspension, suspendErr := suspensionForEdge(decision, position.history, now)
				if suspendErr != nil {
					return halt(suspendErr)
				}
				detail := suspension.Finding
				if detail == "" && suspension.Dependency != nil {
					detail = fmt.Sprintf("parked on dependency %s", suspension.Dependency.DependsOn)
				}
				return stopWithSuspension(outcome, journal, planning, now, current, step, position, id, instanceDir,
					suspension, infrastructure(fmt.Errorf("state %s suspended in place: %s", current, detail)))
			}
			if err := requireBrief(machineDocument.RequireHandoff, handoff, machineDocument.IsTerminal(current)); err != nil {
				return halt(err)
			}
			// A declared convergence policy wins over the verdict's edge: two
			// consecutive reviews naming the same finding are not progress, even
			// when a commit landed between them. The dispatcher gets the decision
			// instead of another fixing visit. The record is kept even when the
			// convergence route equals the verdict's edge, so the repetition is
			// never silently lost.
			if target, repeated := convergenceRoute(machineDocument, current, records, journal.Entries()); target != "" {
				policy := machineDocument.States[current].Convergence
				next = target
				convergenceRecord = &ConvergenceRecord{
					Evidence: policy.Evidence,
					Findings: append([]string(nil), repeated...),
					After:    policy.After,
					Route:    target,
				}
				convergenceReason = fmt.Sprintf("convergence: finding(s) %s repeated in %d reviews; routed to %s",
					strings.Join(repeated, ", "), policy.After, target)
			}
			if err := checkHandoffTarget(handoff, decision.To, machineDocument); err != nil {
				return halt(err)
			}
			if next == decision.To {
				if err := router.Entry(ctx, decision.Edge, router.Env{Cwd: planning.Cwd, Machine: machineDocument, History: position.history, InstanceDir: instanceDir}); err != nil {
					return halt(err)
				}
				visitPlanCheck, err = planCheckRecordForEdge(decision.Edge, planning.Cwd, instanceDir)
				if err != nil {
					return halt(err)
				}
			}
		}
		journalDecision := decisionSummary(records, journal.Entries())
		if machineDocument.IsTerminal(current) {
			journalDecision = terminalSummary(completion)
		}
		var worktreeHead *WorktreeHeadRecord
		if headBefore != "" {
			headAfter, headErr := preflight.Head(ctx, planning.Cwd)
			if headErr != nil {
				return halt(infrastructure(headErr))
			}
			worktreeHead, err = observedWorktreeHeadTransition(current, state, headBefore, headAfter)
			if err != nil {
				return halt(err)
			}
		}
		if err := journal.Append(Entry{
			RunID: planning.RunID, StepID: id, State: current, Agent: step.Agent,
			FromState: where.FromState, ToState: current, Outcome: "completed",
			Visit: position.attempts[current] + 1, Evidence: records, Handoff: handoff,
			Decision:       journalDecision,
			PlanCheck:      visitPlanCheck,
			WorktreeHead:   worktreeHead,
			InstanceRunDir: instanceDir, At: now().UTC().Format(time.RFC3339Nano),
		}); err != nil {
			return outcome, fmt.Errorf("%w: %v", ErrExecution, err)
		}
		if next != decision.To {
			// The revision bound closed the edge the brief addresses. The
			// completion keeps the brief as its record, but the exhaustion
			// terminal is the machine's destination, not this node's, so the
			// brief is not delivered to a phase it was not written for.
			handoff = nil
		}
		// The step that selects the issue is the step that makes the run addressable:
		// its artifacts now exist, so the leaf can be computed once and every later
		// spawn receives it. A refusal here fails closed, before another instance
		// starts, because a run whose record has no address is not deliverable.
		resolvedLeaf, resolvedRef, resolveErr := resolveLeaf(planning, runDir, instanceDir)
		if resolveErr != nil {
			if machineDocument.IsTerminal(current) {
				// The walk is over. The address this visit launched with is the
				// row's address; record the terminal row, then report the refusal.
				summary := terminalSummary(completion)
				appendCompletedState(planning, leaf, issueRef, id, step.Agent, instance,
					current, current, summary, summary, records,
					now().Sub(instanceStarted).Milliseconds(), true, now)
				markTerminal(planning, leaf, completion)
				recordWorkflow(planning, current, id, WorkflowRecord{
					State: current, StateKind: machine.StateKindTerminal,
					Status: StatusTerminal, Terminal: &completion,
				}, now)
				return outcome, resolveErr
			}
			// The completion is journaled and the walk has already advanced. The
			// refusal is the next step's launch, so the stop names that step: a
			// stop under the completed state would park the walk where the journal
			// has already left it, and the next resume would refuse the record.
			nextStep, ok := accepted.StepFor(next)
			if !ok {
				return outcome, resolveErr
			}
			return stop(outcome, journal, planning, now, next, nextStep, position,
				visitID(next, position.attempts[next]+1), "", resolveErr)
		}
		leaf, issueRef = resolvedLeaf, resolvedRef
		position.visits[current]++
		position.attempts[current]++
		position.upstream = records
		position.handoff = handoff
		position.lastState = current
		position.convergence = convergenceRecord
		if machineDocument.IsHolding(current) {
			if recorded := decisionFromEvidence(records); recorded != nil {
				position.decision = recorded
			}
		}
		outcome.Steps = append(outcome.Steps, StepResult{
			StepID: id, State: current, Agent: step.Agent, From: where.FromState, To: next,
			Status: "completed", Evidence: records, InstanceRunDir: instanceDir,
		})
		if machineDocument.IsTerminal(current) {
			// The journal holds the completion; @state now records the terminal
			// row, whose `to` names the terminal the walk ended in.
			summary := terminalSummary(completion)
			appendCompletedState(planning, leaf, issueRef, id, step.Agent, instance,
				current, current, summary, summary, records,
				now().Sub(instanceStarted).Milliseconds(), true, now)
			// The route ended: its completion outcome decides the index.
			markTerminal(planning, leaf, completion)
			store.recordStep(id, records)
			store.writeVerdict(Verdict{
				Run: planning.RunID, Issue: issueRef, Terminal: true,
				State: current, Step: id, Agent: step.Agent,
				Outcome: completion.Outcome, Evidence: evidencePaths(records),
			})
			recordWorkflow(planning, current, id, WorkflowRecord{
				State: current, StateKind: machine.StateKindTerminal,
				Status: StatusTerminal, Terminal: &completion,
			}, now)
			outcome.Terminal = current
			current = ""
			break
		}
		reason := decision.Reason()
		switch {
		case convergenceReason != "":
			reason = convergenceReason
		case next != decision.To:
			// The declared edge was shut by the revision bound: the walk leaves for
			// the declared exhaustion terminal, whose own preconditions this edge
			// does not describe.
			reason = fmt.Sprintf("state %q exhausted maxVisits=%d", current, machineDocument.MaxVisits)
		}
		if err := journal.Append(Entry{
			RunID: planning.RunID, State: current, FromState: current, ToState: next,
			Outcome: "routed", Reason: reason, Convergence: convergenceRecord,
			At: now().UTC().Format(time.RFC3339Nano),
		}); err != nil {
			return outcome, fmt.Errorf("%w: %v", ErrExecution, err)
		}
		announce(options.Announcement, runDir, planning.RunID,
			id, current+"->"+next, current, next, "completed", now)
		detail := stateReason(decision, reason)
		if next != decision.To {
			detail = reason
		}
		appendCompletedState(planning, leaf, issueRef, id, step.Agent, instance,
			current, next, decision.Value, detail, records,
			now().Sub(instanceStarted).Milliseconds(), false, now)
		store.recordStep(id, records)
		current = next
	}
	return outcome, nil
}

// entryOf builds the journal identity of one visit.
func entryOf(state string, step route.Step, position *walk, id, instanceDir string) Entry {
	return Entry{
		StepID: id, State: state, Agent: step.Agent,
		FromState: "", ToState: state,
		Visit:          position.attempts[state] + 1,
		InstanceRunDir: instanceDir,
	}
}

// visitID names one visit: the state, and which visit to it this is. A retried
// or re-entered state never overwrites the visit before it.
func visitID(state string, visit int) string {
	return fmt.Sprintf("%s-%d", state, visit)
}

// stop journals the refusal against the step that stopped. The identity is built
// here from the caller's own visit, never carried in from an earlier step: a
// stop recorded under its predecessor's name sends the next resume to the wrong
// state and hides which phase actually failed.
func stop(outcome *Outcome, journal *Journal, planning planningRecord, now func() time.Time, state string, step route.Step, position *walk, id, instanceDir string, cause error) (*Outcome, error) {
	reason := cause.Error()
	if len(reason) > 4096 {
		reason = reason[:4096]
	}
	suspension := suspensionForCause(reason, cause, instanceDir)
	return stopWithSuspension(outcome, journal, planning, now, state, step, position, id, instanceDir, suspension, cause)
}

// suspensionForCause preserves a structured reply timeout reason instead of
// collapsing a semantic idle/tool timeout or route deadline into "failure".
func suspensionForCause(reason string, cause error, instanceDir string) Suspension {
	suspension := suspensionForStop(reason, classifyFailure(cause), instanceDir)
	if timeoutReason, timeoutDetail, ok := reply.TimeoutReason(cause); ok {
		suspension.Reason = timeoutReason
		if strings.TrimSpace(timeoutDetail) != "" {
			suspension.Finding = timeoutDetail
		}
	}
	return suspension
}

// stopWithSuspension journals one suspension with a caller-supplied reason. A
// question refusal uses this path to remain at the current state instead of
// advancing the route.
func stopWithSuspension(outcome *Outcome, journal *Journal, planning planningRecord, now func() time.Time, state string, step route.Step, position *walk, id, instanceDir string, suspension Suspension, cause error) (*Outcome, error) {
	reason := cause.Error()
	if len(reason) > 4096 {
		reason = reason[:4096]
	}
	if suspension.Since == "" {
		suspension.Since = now().UTC().Format(time.RFC3339Nano)
	}
	summary := suspensionSummary(suspension)
	where := entryOf(state, step, position, id, instanceDir)
	where.RunID = planning.RunID
	where.Outcome = "stopped"
	where.Reason = summary
	where.Decision = reason
	where.PlanCheck = planCheckRecordForRefusal(cause)
	where.Failure = classifyFailure(cause)
	where.At = now().UTC().Format(time.RFC3339Nano)
	if errors.Is(cause, errSteerUnanswered) {
		outcome.Retryable = true
	}
	if err := journal.Append(where); err != nil {
		return outcome, fmt.Errorf("%w: %v (original: %v)", ErrExecution, err, cause)
	}
	recordWorkflow(planning, where.State, where.StepID, WorkflowRecord{
		State: where.State, StateKind: stateKindOf(planning, where.State),
		Status: StatusSuspended, Suspension: &suspension,
	}, now)
	// The journal is committed; @state and the evidence mirror follow it and
	// cannot fail the stop. The stopped row belongs to the leaf the run actually
	// used. That may be the planning fallback rather than a recorded selection: a
	// run that never re-resolved after its first step still has one address, and
	// losing its stop row is losing the only fleet-visible trace of it.
	leaf, issueRef, leafErr := resolveLeaf(planning, outcome.RunDir, instanceDir)
	if leafErr != nil {
		warnState("resolve leaf for stop: %v", leafErr)
	}
	appendStoppedState(planning, leaf, issueRef, where, instanceDir, now)
	// The stop is also the fleet's suspension: the issue is parked until an
	// operator resumes it, forgives the stop, repins the run or lets the route
	// end. The index is enumeration; the stopped @state row is the fact.
	if leafErr == nil && leaf != "" {
		markSuspended(planning, leaf, registryBucket(suspension.Reason))
	}
	if outcome.storage.enabled() {
		verdict := Verdict{
			Run: planning.RunID, Terminal: false, Issue: issueRef,
			State: where.State, Step: where.StepID, Agent: where.Agent,
			Outcome: "stopped", Reason: where.Reason,
			Evidence: evidencePaths(where.Evidence),
		}
		outcome.storage.recordStep(where.StepID, where.Evidence)
		outcome.storage.writeVerdict(verdict)
	}
	outcome.Stopped = where.StepID
	if outcome.Stopped == "" {
		outcome.Stopped = where.State
	}
	return outcome, fmt.Errorf("%w: state %s stopped: %v", ErrExecution, where.State, cause)
}

// Status reads the route and journal of one run. The journal is never changed;
// the one write it may make is the @state reconciliation the contract requires:
// rows the journal implies but the leaf is missing are appended.
func Status(runDir string, storageRoot ...string) (*Report, error) {
	directory, err := filepath.Abs(runDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	planning, err := loadPlanning(directory)
	if err != nil {
		return nil, err
	}
	override := ""
	if len(storageRoot) > 0 {
		override = storageRoot[0]
	}
	store, err := resolveRunStorage(planning, directory, override)
	if err != nil {
		return nil, err
	}
	if store.enabled() {
		if err := store.ensure(); err != nil {
			warnState("status directories: %v", err)
		} else {
			store.mirrorPlan(directory)
		}
	}
	_, machineDocument, accepted, err := loadPlan(directory, filepath.Join(directory, "route.accepted.json"), planning)
	if err != nil {
		return nil, err
	}
	journalPath := filepath.Join(directory, "journal.jsonl")
	// Reconcile only when no live run holds the journal. A status against a
	// live run must not race the run's own @state appends; it reads the record
	// and leaves repair to the next status or resume after the writer stops.
	held := journalWriterActive(journalPath)
	journal, err := OpenJournalRead(journalPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	if !held {
		reconcileState(planning, directory, journal.Entries(), machineDocument, time.Now)
	}
	report := &Report{RunID: planning.RunID, Route: accepted, Entries: journal.Entries()}
	if store.enabled() {
		report.IssueDir = store.paths.IssueDir
	}
	if leaf, _, found, leafErr := recordedLeafTarget(directory, planning); leafErr == nil && found {
		if row, rowErr := latestStateRow(leaf); rowErr != nil {
			warnState("read latest row: %v", rowErr)
		} else {
			report.State = row
		}
	}
	// A legacy run may have been resumed against an explicit storage root, so the
	// state directory resolved for this read wins over the receipt's empty one.
	leasePlanning := planning
	if store.enabled() {
		leasePlanning.StateDir = store.paths.StateDir
	}
	leaseRecord, leaseErr := readLeaseRecord(leasePlanning)
	if leaseErr != nil {
		report.LeaseError = leaseErr.Error()
	} else {
		report.Lease = leaseRecord
	}
	return report, nil
}

func executionPreflightOptions(planning planningRecord, options Options, runDir string) preflight.Options {
	return preflight.Options{
		Worktree: planning.Cwd, ConfigPath: planning.ConfigPath,
		StateRoot: planning.StateRoot, StorageRoot: planning.StorageRoot,
		IssueRef: planning.IssueRef, RunID: planning.RunID, RunDir: runDir,
		Env: append([]string(nil), options.Env...), ChildEnvironment: append([]string(nil), options.ChildEnvironment...),
		Now: options.Now,
	}
}

func readFrozenPreflight(runDir string, summary preflight.Summary) ([]byte, error) {
	if summary.RecordPath == "" || filepath.IsAbs(summary.RecordPath) {
		return nil, fmt.Errorf("%w: preparation record path %q is not run-relative", ErrExecution, summary.RecordPath)
	}
	clean := filepath.Clean(summary.RecordPath)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("%w: preparation record path escapes the run", ErrExecution)
	}
	data, err := readBounded(filepath.Join(runDir, clean), preflight.MaxPreparationRecordBytes)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(data)
	if hex.EncodeToString(digest[:]) != summary.RecordSHA256 || int64(len(data)) != summary.RecordBytes {
		return nil, fmt.Errorf("%w: frozen preparation record digest or length differs from planning.json", ErrExecution)
	}
	return data, nil
}

func lastCompletedStateIs(entries []Entry, state string) bool {
	for index := len(entries) - 1; index >= 0; index-- {
		if entries[index].Outcome == "completed" {
			return entries[index].State == state
		}
	}
	return false
}

func deinitStatus(record preflight.DeinitRecord, err error) int {
	if err != nil || record.Status == "failed" {
		return -1
	}
	return 0
}

func loadPlanning(runDir string) (planningRecord, error) {
	var planning planningRecord
	data, err := readBounded(filepath.Join(runDir, "planning.json"), maxPlanningRecordBytes)
	if err != nil {
		return planning, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	if err := json.Unmarshal(data, &planning); err != nil {
		return planning, fmt.Errorf("%w: planning receipt: %v", ErrExecution, err)
	}
	if planning.Version != 1 || planning.RunID == "" || planning.ConfigPath == "" || planning.MachinePath == "" || planning.Cwd == "" || planning.SassabyRoot == "" {
		return planning, fmt.Errorf("%w: planning receipt is incomplete", ErrExecution)
	}
	return planning, nil
}

func loadPlan(runDir, routePath string, planning planningRecord) (*config.Config, *machine.Machine, *route.Route, error) {
	var data manifest
	raw, err := readBounded(filepath.Join(runDir, "inputs.json"), maxPlanningRecordBytes)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, nil, nil, fmt.Errorf("%w: input manifest: %v", ErrExecution, err)
	}
	configuration, err := config.Load(planning.ConfigPath)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	machineDocument, err := machine.Load(planning.MachinePath)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	if err := verifyFrozen(data, "agents.authored.json", configuration.Raw()); err != nil {
		return nil, nil, nil, err
	}
	projection, err := configuration.Projection()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	if err := verifyFrozen(data, "agents.projection.json", projection); err != nil {
		return nil, nil, nil, err
	}
	machineBytes, err := os.ReadFile(machineDocument.Path)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	if err := verifyFrozen(data, "machine.json", machineBytes); err != nil {
		return nil, nil, nil, err
	}
	prompt, err := os.ReadFile(frozenPath(runDir, "prompt.txt"))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	surface, err := frozenSurface(runDir, data)
	if err != nil {
		return nil, nil, nil, err
	}
	accepted, err := route.Load(routePath, machineDocument, route.Options{Agents: configuration.Agents(), SpecialAgent: configuration.RoutePlannerAgent(), Prompt: string(prompt), MCP: configuration.MCPPermitted(), Leases: configuration.LeasePermitted(), Surface: surface})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	// A convergence route is an implicit edge. It needs a step just as a declared
	// edge does, or the router could select a state the route never staffed.
	for name, state := range machineDocument.States {
		if state.Convergence == nil {
			continue
		}
		if _, ok := accepted.StepFor(state.Convergence.Route); !ok {
			return nil, nil, nil, fmt.Errorf("%w: state %q converges to %q, which the route does not declare a step for",
				ErrExecution, name, state.Convergence.Route)
		}
	}
	return configuration, machineDocument, accepted, nil
}

func verifyFrozen(data manifest, name string, current []byte) error {
	sum := sha256.Sum256(current)
	digest := hex.EncodeToString(sum[:])
	for _, input := range data.Inputs {
		if input.Name != name {
			continue
		}
		if input.SHA256 != digest {
			return fmt.Errorf("%w: %s changed since planning (recorded %s, now %s)", ErrExecution, name, input.SHA256, digest)
		}
		return nil
	}
	return fmt.Errorf("%w: the plan records no %s", ErrExecution, name)
}

// inputPath is where a frozen input's bytes live. A manifest written before the
// path field existed records only the name at the run root.
func inputPath(input inputRecord) string {
	if input.Path != "" {
		return input.Path
	}
	return input.Name
}

func defaultName(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// frozenPath resolves one frozen input's location. A storage-v2 plan files its
// inputs under inputs/, and the manifest records that relative path; a legacy
// plan filed them at the run root.
func frozenPath(runDir, name string) string {
	raw, err := os.ReadFile(filepath.Join(runDir, "inputs.json"))
	if err == nil {
		var data manifest
		if json.Unmarshal(raw, &data) == nil {
			for _, input := range data.Inputs {
				if input.Name != name {
					continue
				}
				if input.Path != "" {
					return filepath.Join(runDir, input.Path)
				}
				break
			}
		}
	}
	return filepath.Join(runDir, name)
}

// frozenSurface loads the plan's frozen surface manifest, when it recorded one.
// The digest is checked against the run's input record before the bytes are
// trusted, so a manifest edited after planning cannot widen or narrow what the
// route is validated against.
func frozenSurface(runDir string, data manifest) (*route.SurfaceManifest, error) {
	for _, input := range data.Inputs {
		if input.Name != "surface-manifest.json" {
			continue
		}
		path := filepath.Join(runDir, inputPath(input))
		body, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("%w: surface manifest: %v", ErrExecution, err)
		}
		sum := sha256.Sum256(body)
		if hex.EncodeToString(sum[:]) != input.SHA256 {
			return nil, fmt.Errorf("%w: surface manifest no longer matches its recorded digest", ErrExecution)
		}
		return route.LoadSurfaceManifest(path)
	}
	return nil, nil
}
