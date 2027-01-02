// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package planner runs one planning session: it freezes the inputs, composes
// the planning prompt, launches the special planner agent through Klipspringer,
// captures its reply, and validates that reply against the declared machine.
//
// A refused route is a first-class result, not an error: it is recorded with
// the rule and the offending step, and it never starts a step.
package planner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ayode-institute/hartebeest/internal/announcement"
	"github.com/ayode-institute/hartebeest/internal/config"
	"github.com/ayode-institute/hartebeest/internal/klipspringer"
	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/preflight"
	"github.com/ayode-institute/hartebeest/internal/registry"
	"github.com/ayode-institute/hartebeest/internal/registrylink"
	"github.com/ayode-institute/hartebeest/internal/reply"
	"github.com/ayode-institute/hartebeest/internal/request"
	"github.com/ayode-institute/hartebeest/internal/route"
	"github.com/ayode-institute/hartebeest/internal/run"
	"github.com/ayode-institute/hartebeest/internal/stepwatch"
	"github.com/ayode-institute/hartebeest/internal/storage"
)

// ErrPlanner classifies a planning run that could not produce a verdict.
var ErrPlanner = errors.New("planning refused")

// planningStep names the planner's instance in the per-agent logs. Planning is
// not a route state, so it uses a fixed, honest step id rather than borrowing a
// state name the machine never entered.
const planningStep = "planning-1"

// maxPromptBytes bounds the composed planning prompt; Klipspringer reads a
// prompt file of at most 8 MiB.
const maxPromptBytes = 8 << 20

// DefaultReadyTimeout is the startup budget a plan invocation uses when the
// caller does not set one.
const DefaultReadyTimeout = klipspringer.DefaultReadyTimeout

// DefaultIdleTimeout is the reply budget a plan invocation uses when the caller
// does not set one.
const DefaultIdleTimeout = reply.DefaultIdleTimeout

// ReplySource is the reply reader a planning run uses; a test supplies its own.
type ReplySource = reply.Source

// ExtractObject returns exactly one JSON object from a planner reply.
func ExtractObject(data []byte) ([]byte, error) { return reply.ExtractObject(data) }

var (
	rulePattern  = regexp.MustCompile(`\bR[0-9]{1,2}\b`)
	stepPatterns = []*regexp.Regexp{
		regexp.MustCompile(`step "([^"]+)"`),
		regexp.MustCompile(`state "([^"]+)"`),
		regexp.MustCompile(`step (\d+)`),
	}
)

// Options is one planning run. Every path is absolute except the binary names,
// which may be resolved on PATH.
type Options struct {
	ConfigPath   string
	MachinePath  string
	Cwd          string
	StateRoot    string
	SassabyRoot  string
	RegistryRoot string
	// StorageRoot is the storage-v2 root (absolute; the fleet uses ~/eland).
	// When it is set the run's raw directory is
	// <root>/<project>/<issue>/logs/<run-id> and the plan/evidence/state
	// directories are created beside it. When it is absent the run keeps the
	// legacy <state-root>/runs/<run-id> layout.
	StorageRoot string
	// RegistryLeaf is the issue leaf the planner's agent log publishes into.
	// Planning has no address of its own, so the caller must name one: the
	// single issue the plan serves, or an umbrella covering the plan's issues.
	RegistryLeaf string
	// IssueRef is that issue's canonical address, `owner/repository#number`. The
	// owner exists only in the operator's declaration; the leaf carries project
	// and number.
	IssueRef string
	Prompt   string
	Context  string
	Report   string
	// Surface is the harness's request fact for a selection-freezing route
	// (issue #8474): the corpus a step's frozen selection must exist inside,
	// and the selector's proposal the plan may widen but never narrow.
	Surface *route.SurfaceManifest
	// Announcement is the per-issue tracker side effect this plan freezes.
	// Nil means the repository has not enabled board automation.
	Announcement *announcement.Announcement

	Klipspringer string
	OpenCode     string
	Blesbok      string
	ProviderID   string

	ReadyTimeout time.Duration
	IdleTimeout  time.Duration
	MaxDuration  time.Duration

	Env      []string
	Password string
	// TmpRoot and ChildEnvironment are the operator's local runtime policy.
	TmpRoot          string
	ChildEnvironment []string
	Reply            ReplySource

	Now func() time.Time

	// SkipPreflight is reserved for tests that predate route preparation.
	// Production callers leave it false. Preparation carries test timeouts/seams.
	SkipPreflight bool
	Preparation   *preflight.Options
}

// Outcome is the result of one planning run. Exactly one of Route and Refusal
// is set; both are recorded in RunDir.
type Outcome struct {
	RunDir      string
	RoutePath   string
	Route       *route.Route
	RefusalPath string
	Refusal     *Refusal
}

// Refusal records why a reply was not accepted as a route.
type Refusal struct {
	Version     int    `json:"version"`
	Kind        string `json:"kind"`
	Rule        string `json:"rule,omitempty"`
	Step        string `json:"step,omitempty"`
	Message     string `json:"message"`
	ReplyPath   string `json:"reply,omitempty"`
	ReplySHA256 string `json:"replySha256,omitempty"`
	ReplyBytes  int64  `json:"replyBytes,omitempty"`
	At          string `json:"at"`
}

type planningRecord struct {
	Version             int                        `json:"version"`
	RunID               string                     `json:"runId"`
	StartedAt           string                     `json:"startedAt"`
	CompletedAt         string                     `json:"completedAt"`
	Endpoint            string                     `json:"endpoint"`
	SessionID           string                     `json:"sessionId"`
	ConfigPath          string                     `json:"configPath"`
	MachinePath         string                     `json:"machinePath"`
	Cwd                 string                     `json:"cwd"`
	StateRoot           string                     `json:"stateRoot"`
	StorageRoot         string                     `json:"storageRoot,omitempty"`
	IssueDir            string                     `json:"issueDir,omitempty"`
	LogDir              string                     `json:"logDir,omitempty"`
	PlanDir             string                     `json:"planDir,omitempty"`
	EvidenceDir         string                     `json:"evidenceDir,omitempty"`
	StateDir            string                     `json:"stateDir,omitempty"`
	Project             string                     `json:"project,omitempty"`
	Issue               int                        `json:"issue,omitempty"`
	Report              string                     `json:"report,omitempty"`
	SassabyRoot         string                     `json:"sassabyRoot"`
	RegistryRoot        string                     `json:"registryRoot,omitempty"`
	RegistryLeaf        string                     `json:"registryLeaf,omitempty"`
	IssueRef            string                     `json:"issueRef,omitempty"`
	Announcement        *announcement.Announcement `json:"announcement,omitempty"`
	PlanningStep        string                     `json:"planningStep,omitempty"`
	PlannerAgent        string                     `json:"plannerAgent"`
	ConfigurationSHA256 string                     `json:"configurationSha256"`
	ProjectionSHA256    string                     `json:"projectionSha256"`
	CatalogSHA256       string                     `json:"catalogSha256"`
	MachineSHA256       string                     `json:"machineSha256"`
	PromptSHA256        string                     `json:"promptSha256"`
	Context             string                     `json:"context,omitempty"`
	ReplySHA256         string                     `json:"replySha256"`
	RouteSHA256         string                     `json:"routeSha256"`
	MaxDurationSeconds  int64                      `json:"maxDurationSeconds,omitempty"`
	Preflight           *preflight.Summary         `json:"preflight,omitempty"`
}

// Plan executes one planning run. A route refusal is returned in Outcome with a
// nil error; every other failure returns an error and a recorded failure.json.
func Plan(ctx context.Context, options Options) (*Outcome, error) {
	if err := validate(options); err != nil {
		return nil, err
	}
	// The receipt is consumed later by the transition validator, whose working directory is
	// not the operator's. Store the inputs it names as absolute paths so a
	// relative --config/--machine/--report survives that hand-off.
	options.ConfigPath = absoluteInput(options.ConfigPath)
	options.MachinePath = absoluteInput(options.MachinePath)
	options.Report = absoluteInput(options.Report)
	if err := registry.Ensure(options.RegistryLeaf); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPlanner, err)
	}
	// The planning step is a live instance too: the run writer publishes its leaf
	// while Klipspringer runs, and clears it when this process returns.
	if options.RegistryRoot != "" && options.RegistryLeaf != "" {
		if err := registrylink.Live(options.RegistryRoot, options.RegistryLeaf); err != nil {
			fmt.Fprintf(os.Stderr, "hartebeest: registry link: %v\n", err)
		}
		defer func() {
			if err := registrylink.Clear(options.RegistryRoot, options.RegistryLeaf); err != nil {
				fmt.Fprintf(os.Stderr, "hartebeest: registry link: %v\n", err)
			}
		}()
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	started := now().UTC()
	configuration, err := config.Load(options.ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPlanner, err)
	}
	machineDocument, err := machine.Load(options.MachinePath)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPlanner, err)
	}
	plannerAgent := configuration.RoutePlannerAgent()
	plannerPacket, ok := configuration.Packet(plannerAgent)
	if !ok {
		return nil, fmt.Errorf("%w: the special agent %q has no packet", ErrPlanner, plannerAgent)
	}
	projection, err := configuration.Projection()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPlanner, err)
	}
	catalogBytes, err := readBounded(configuration.CatalogPath())
	if err != nil {
		return nil, err
	}
	machineBytes, err := readBounded(machineDocument.Path)
	if err != nil {
		return nil, err
	}
	packetBytes, err := readBounded(plannerPacket.ManifestPath())
	if err != nil {
		return nil, err
	}
	prompt := []byte(options.Prompt)
	data, err := request.Parse([]byte(options.Context))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPlanner, err)
	}
	composed := composePrompt(options.Prompt, data, machineBytes, catalogBytes, machineDocument,
		configuration.MCPServers(), configuration.MCPPermitted())
	if len(composed) > maxPromptBytes {
		return nil, fmt.Errorf("%w: the composed prompt is %d bytes; the limit is %d", ErrPlanner, len(composed), maxPromptBytes)
	}
	directory, layout, err := createRunDir(options)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPlanner, err)
	}
	var paths *storage.Paths
	if layout != nil {
		concrete := layout.Paths(directory.ID())
		paths = &concrete
		if err := paths.Ensure(); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrPlanner, err)
		}
	}
	record := func(name string, data []byte) (run.Input, error) {
		var input run.Input
		var err error
		if paths != nil {
			input, err = directory.WriteIn("inputs", name, data)
		} else {
			input, err = directory.Write(name, data)
		}
		if err != nil {
			return run.Input{}, fmt.Errorf("%w: %v", ErrPlanner, err)
		}
		return input, nil
	}
	var preparation *preflight.Preparation
	var preparationSummary *preflight.Summary
	if !options.SkipPreflight {
		preparationOptions := preflight.Options{}
		if options.Preparation != nil {
			preparationOptions = *options.Preparation
		}
		preparationOptions.Worktree = options.Cwd
		preparationOptions.ConfigPath = options.ConfigPath
		preparationOptions.StateRoot = options.StateRoot
		preparationOptions.StorageRoot = options.StorageRoot
		preparationOptions.IssueRef = options.IssueRef
		preparationOptions.RunID = directory.ID()
		preparationOptions.RunDir = directory.Path()
		preparationOptions.Env = append([]string(nil), options.Env...)
		preparationOptions.ChildEnvironment = append([]string(nil), options.ChildEnvironment...)
		preparationOptions.MCPNames = append([]string(nil), configuration.MCPPermittedFor(plannerAgent)...)
		preparationOptions.MCPServers = map[string]preflight.MCPServer{}
		for name, server := range configuration.MCPServers() {
			preparationOptions.MCPServers[name] = preflight.MCPServer{Path: server.Path}
		}
		preparation, err = preflight.Prepare(ctx, preparationOptions)
		if err != nil {
			if preparation != nil && len(preparation.Bytes) > 0 {
				_, _ = record("preparation.json", preparation.Bytes)
			}
			return nil, failure(directory, paths, "preparation", err)
		}
		if preparation == nil || len(preparation.Bytes) == 0 {
			return nil, failure(directory, paths, "preparation", errors.New("preflight returned no preparation record"))
		}
		frozen, recordErr := record("preparation.json", preparation.Bytes)
		if recordErr != nil {
			return nil, recordErr
		}
		summary := preparation.Summary
		summary.RecordPath = frozen.Path
		summary.RecordSHA256 = frozen.SHA256
		summary.RecordBytes = frozen.Bytes
		preparationSummary = &summary
	}

	authored, err := record("agents.authored.json", configuration.Raw())
	if err != nil {
		return nil, err
	}
	projected, err := record("agents.projection.json", projection)
	if err != nil {
		return nil, err
	}
	catalog, err := record("catalog.json", catalogBytes)
	if err != nil {
		return nil, err
	}
	machineInput, err := record("machine.json", machineBytes)
	if err != nil {
		return nil, err
	}
	promptInput, err := record("prompt.txt", prompt)
	if err != nil {
		return nil, err
	}
	if options.Surface != nil {
		encoded, marshalErr := json.Marshal(options.Surface)
		if marshalErr != nil {
			return nil, fmt.Errorf("%w: surface manifest: %v", ErrPlanner, marshalErr)
		}
		if _, err := record("surface-manifest.json", append(encoded, '\n')); err != nil {
			return nil, err
		}
	}
	if _, err = record("planner.packet.json", packetBytes); err != nil {
		return nil, err
	}
	planningPrompt, err := record("planning.prompt", composed)
	if err != nil {
		return nil, err
	}
	// The Blesbok report is an input the plan validates against, so the run
	// freezes the exact bytes it used beside the other inputs. A missing report
	// is left to the launch to refuse: the flag's contract is Blesbok's.
	if strings.TrimSpace(options.Report) != "" {
		if info, statErr := os.Stat(options.Report); statErr == nil && info.Mode().IsRegular() {
			body, readErr := readBounded(options.Report)
			if readErr != nil {
				return nil, readErr
			}
			if _, err = record("report", body); err != nil {
				return nil, err
			}
		}
	}

	state := filepath.Join(options.StateRoot, "klipspringer")
	if paths != nil {
		// The per-step raw directory is the Klipspringer state root; the issue
		// state directory is passed separately, so liveness.json and
		// supervision.json do not live inside one step.
		state = filepath.Join(paths.LogDir, "steps", planningStep, "klipspringer")
	}
	if err := os.MkdirAll(state, 0700); err != nil {
		return nil, fmt.Errorf("%w: klipspringer state root: %v", ErrPlanner, err)
	}
	password := options.Password
	if password == "" {
		password = klipspringer.RandomSecret()
	}
	if password == "" {
		return nil, fmt.Errorf("%w: could not generate a session secret", ErrPlanner)
	}
	launchEnv := append([]string{"KLIP_OPENCODE_PASSWORD=" + password}, options.Env...)
	var launchUnset []string
	childEnvironment := append([]string(nil), options.ChildEnvironment...)
	if preparation != nil && preparationSummary != nil {
		launchUnset = preparation.Delta.UnsetNames()
		topLevel := preparation.Delta.Overrides()
		pinned := []string{}
		child := preparation.Delta.ChildEnvironment(nil)
		if preparationSummary.PukuHomeSource == "preparation" && preparationSummary.PukuHome != "" {
			if _, operatorSet := os.LookupEnv("PUKU_HOME"); !operatorSet {
				pinned = append(pinned, "PUKU_HOME="+preparationSummary.PukuHome)
				child = append(child, "PUKU_HOME=replace:"+preparationSummary.PukuHome)
			}
		}
		launchEnv = append(append(topLevel, pinned...), launchEnv...)
		childEnvironment = append(child, options.ChildEnvironment...)
	}
	launch := klipspringer.Options{
		Binary:           defaultName(options.Klipspringer, "klipspringer"),
		ConfigPath:       filepath.Join(directory.Path(), projected.Path),
		InstructionsPath: plannerPacket.ManifestPath(),
		StateRoot:        state,
		SassabyRoot:      options.SassabyRoot,
		ProjectDirectory: options.Cwd,
		ReadyFile:        filepath.Join(directory.Path(), "ready.json"),
		PromptFile:       filepath.Join(directory.Path(), planningPrompt.Path),
		Report:           options.Report,
		OpenCode:         options.OpenCode,
		Blesbok:          options.Blesbok,
		ProviderID:       options.ProviderID,
		RegistryLeaf:     options.RegistryLeaf,
		IssueRef:         options.IssueRef,
		Step:             planningStep,
		LogPath:          filepath.Join(directory.Path(), "launch.log"),
		Env:              launchEnv,
		Unset:            launchUnset,
		ReadyTimeout:     options.ReadyTimeout,
		TmpRoot:          options.TmpRoot,
		ChildEnvironment: childEnvironment,
	}
	if paths != nil {
		launch.StorageRoot = paths.Root
		launch.StateDir = paths.StateDir
		launch.LogDir = filepath.Join(paths.LogDir, "telemetry")
	}
	envelope, err := klipspringer.Encode(launch)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPlanner, err)
	}
	if _, err = directory.Write("launch.json", envelope); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPlanner, err)
	}
	session, err := klipspringer.Launch(ctx, launch, filepath.Join(directory.Path(), "launch.json"))
	if err != nil {
		return nil, failure(directory, paths, "launch", err)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = session.Stop(stopCtx)
	}()

	source := options.Reply
	if source == nil {
		stateDir, logDir := "", ""
		if paths != nil {
			stateDir, logDir = paths.StateDir, paths.LogDir
		}
		source = &reply.HTTP{
			URL: session.URL, SessionID: session.SessionID, Password: password,
			IdleTimeout: options.IdleTimeout, MaxDuration: options.MaxDuration,
			Activity:    stepwatch.Activity(session.Ready.Gateway.TraceDir),
			Declaration: stepwatch.Declaration(options.RegistryLeaf, stateDir, stepwatch.ToolTelemetryPath(logDir), filepath.Base(session.Ready.RunDir)),
		}
	}
	reply, err := source.LastAssistant(ctx)
	if err != nil {
		return nil, failure(directory, paths, "planner-reply", err)
	}
	replyInput, err := record("reply.raw", reply)
	if err != nil {
		return nil, err
	}
	object, err := ExtractObject(reply)
	if err != nil {
		return refusal(directory, paths, "malformed-reply", "", "", err.Error(), replyInput, now)
	}
	replyJSON, err := record("reply.json", object)
	if err != nil {
		return nil, err
	}
	if reason, refused := plannerRefusal(object); refused {
		return refusal(directory, paths, "planner-refused", "", "", reason, replyInput, now)
	}
	acceptedObject, err := injectPrompt(object, options.Prompt)
	if err != nil {
		return refusal(directory, paths, "malformed-reply", "", "", err.Error(), replyInput, now)
	}
	object = acceptedObject
	routeOptions := route.Options{Agents: configuration.Agents(), SpecialAgent: plannerAgent, Prompt: options.Prompt, MCP: configuration.MCPPermitted(), Leases: configuration.LeasePermitted(), Surface: options.Surface}
	parsed, err := route.Parse(object, machineDocument, routeOptions)
	if err != nil {
		rule, step := refusalLocation(err.Error())
		return refusal(directory, paths, "route-refused", rule, step, err.Error(), replyInput, now)
	}
	if options.Announcement != nil {
		// The planner does not author the announcement: it is the repository's
		// tracker binding, frozen beside the route.
		parsed.Announcement = options.Announcement
	}
	// Machine-declared workload keys are not authored by the planner; freeze
	// them into the accepted route so Eland can read the entry state's controls
	// before a workflow snapshot exists.
	if options.Announcement != nil || machineDocument.HasWorkloadDeclarations() {
		encoded, marshalErr := json.Marshal(parsed)
		if marshalErr != nil {
			return nil, fmt.Errorf("%w: route with machine workload fields: %v", ErrPlanner, marshalErr)
		}
		object = encoded
		parsed, err = route.Parse(object, machineDocument, routeOptions)
		if err != nil {
			rule, step := refusalLocation(err.Error())
			return refusal(directory, paths, "route-refused", rule, step, err.Error(), replyInput, now)
		}
	}
	accepted, err := record("route.accepted.json", object)
	if err != nil {
		return nil, err
	}
	// Execution enters a run by its route path, so the accepted route is kept at
	// the run root as well as in the frozen inputs snapshot.
	routePath := filepath.Join(directory.Path(), "route.accepted.json")
	if accepted.Path != "route.accepted.json" {
		if err := os.WriteFile(routePath, object, 0600); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrPlanner, err)
		}
	}
	storageRootValue, issueDirValue, logDirValue, planDirValue, evidenceDirValue, stateDirValue, projectValue := "", "", "", "", "", "", ""
	issueValue := 0
	if layout != nil {
		storageRootValue, issueDirValue, projectValue, issueValue = layout.Root, layout.IssueDir, layout.Project, layout.Issue
		logDirValue, planDirValue, evidenceDirValue, stateDirValue = paths.LogDir, paths.PlanDir, paths.EvidenceDir, paths.StateDir
	}
	if _, err = directory.WriteJSON("planning.json", planningRecord{
		Version:             1,
		RunID:               directory.ID(),
		StartedAt:           started.Format(time.RFC3339Nano),
		CompletedAt:         now().UTC().Format(time.RFC3339Nano),
		Endpoint:            session.URL,
		SessionID:           session.SessionID,
		ConfigPath:          configuration.Path(),
		MachinePath:         machineDocument.Path,
		Cwd:                 options.Cwd,
		StateRoot:           options.StateRoot,
		StorageRoot:         storageRootValue,
		IssueDir:            issueDirValue,
		LogDir:              logDirValue,
		PlanDir:             planDirValue,
		EvidenceDir:         evidenceDirValue,
		StateDir:            stateDirValue,
		Project:             projectValue,
		Issue:               issueValue,
		Report:              options.Report,
		SassabyRoot:         options.SassabyRoot,
		RegistryRoot:        options.RegistryRoot,
		RegistryLeaf:        options.RegistryLeaf,
		IssueRef:            options.IssueRef,
		Announcement:        options.Announcement,
		PlanningStep:        planningStep,
		PlannerAgent:        plannerAgent,
		ConfigurationSHA256: authored.SHA256,
		ProjectionSHA256:    projected.SHA256,
		CatalogSHA256:       catalog.SHA256,
		MachineSHA256:       machineInput.SHA256,
		PromptSHA256:        promptInput.SHA256,
		Context:             options.Context,
		ReplySHA256:         replyInput.SHA256,
		RouteSHA256:         accepted.SHA256,
		MaxDurationSeconds:  int64(options.MaxDuration / time.Second),
		Preflight:           preparationSummary,
	}); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPlanner, err)
	}
	if err = directory.WriteManifest(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPlanner, err)
	}
	if paths != nil {
		for _, document := range []string{"route.accepted.json", "planning.json"} {
			mirror(paths, filepath.Join(directory.Path(), document), paths.PlanDir, document)
		}
		mirror(paths, filepath.Join(directory.Path(), replyJSON.Path), paths.PlanDir, "reply.json")
		mirror(paths, filepath.Join(directory.Path(), planningPrompt.Path), paths.PlanDir, "planning.prompt")
	}
	return &Outcome{RunDir: directory.Path(), RoutePath: routePath, Route: parsed}, nil
}

// injectPrompt replaces only the top-level prompt value spans in a reply
// object. The untouched reply remains the evidence; this copy is what validation
// and the accepted-route record consume.
func injectPrompt(document []byte, prompt string) ([]byte, error) {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(prompt); err != nil {
		return nil, fmt.Errorf("encode operator prompt: %v", err)
	}
	encodedPrompt := bytes.TrimSuffix(encoded.Bytes(), []byte("\n"))

	decoder := json.NewDecoder(bytes.NewReader(document))
	token, err := decoder.Token()
	if err != nil {
		return nil, fmt.Errorf("invalid planner object: %v", err)
	}
	opening, ok := token.(json.Delim)
	if !ok || opening != '{' {
		return nil, errors.New("planner reply is not an object")
	}
	insertion := decoder.InputOffset()
	type replacement struct {
		start int64
		end   int64
	}
	var replacements []replacement
	members := 0
	for decoder.More() {
		token, err = decoder.Token()
		if err != nil {
			return nil, fmt.Errorf("invalid planner object key: %v", err)
		}
		key, ok := token.(string)
		if !ok {
			return nil, errors.New("planner object key is not a string")
		}
		var raw json.RawMessage
		if err = decoder.Decode(&raw); err != nil {
			return nil, fmt.Errorf("invalid planner object value: %v", err)
		}
		members++
		if key == "prompt" {
			end := decoder.InputOffset()
			replacements = append(replacements, replacement{start: end - int64(len(raw)), end: end})
		}
	}
	token, err = decoder.Token()
	if err != nil {
		return nil, fmt.Errorf("invalid planner object: %v", err)
	}
	closing, ok := token.(json.Delim)
	if !ok || closing != '}' {
		return nil, errors.New("planner reply object is not closed")
	}
	if err = decoder.Decode(new(any)); err == nil {
		return nil, errors.New("trailing content after the planner object")
	} else if !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("invalid content after the planner object: %v", err)
	}

	if len(replacements) == 0 {
		result := make([]byte, 0, len(document)+len(encodedPrompt)+len(`"prompt":,`))
		result = append(result, document[:insertion]...)
		result = append(result, `"prompt":`...)
		result = append(result, encodedPrompt...)
		if members != 0 {
			result = append(result, ',')
		}
		result = append(result, document[insertion:]...)
		return result, nil
	}

	result := make([]byte, 0, len(document)+len(encodedPrompt))
	cursor := int64(0)
	for _, replacement := range replacements {
		result = append(result, document[cursor:replacement.start]...)
		result = append(result, encodedPrompt...)
		cursor = replacement.end
	}
	result = append(result, document[cursor:]...)
	return result, nil
}

func refusal(directory *run.Dir, paths *storage.Paths, kind, rule, step, message string, reply run.Input, now func() time.Time) (*Outcome, error) {
	recorded := Refusal{
		Version:     1,
		Kind:        kind,
		Rule:        rule,
		Step:        step,
		Message:     message,
		ReplyPath:   reply.Path,
		ReplySHA256: reply.SHA256,
		ReplyBytes:  reply.Bytes,
		At:          now().UTC().Format(time.RFC3339Nano),
	}
	if _, err := directory.WriteJSON("refusal.json", recorded); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPlanner, err)
	}
	if err := directory.WriteManifest(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPlanner, err)
	}
	if paths != nil {
		refusalPath := filepath.Join(directory.Path(), "refusal.json")
		mirror(paths, refusalPath, paths.PlanDir, "refusal.json")
		mirror(paths, refusalPath, paths.EvidenceDir, "refusal.json")
		mirror(paths, filepath.Join(directory.Path(), reply.Path), paths.PlanDir, "reply.raw")
	}
	return &Outcome{RunDir: directory.Path(), RefusalPath: filepath.Join(directory.Path(), "refusal.json"), Refusal: &recorded}, nil
}

func failure(directory *run.Dir, paths *storage.Paths, kind string, cause error) error {
	recorded := map[string]any{"version": 1, "kind": kind, "message": cause.Error(), "at": time.Now().UTC().Format(time.RFC3339Nano)}
	if rule := preflight.RefusalRule(cause); kind == "preparation" && rule != "" {
		recorded["rule"] = rule
	}
	_, _ = directory.WriteJSON("failure.json", recorded)
	_ = directory.WriteManifest()
	if paths != nil {
		failurePath := filepath.Join(directory.Path(), "failure.json")
		mirror(paths, failurePath, paths.PlanDir, "failure.json")
		mirror(paths, failurePath, paths.EvidenceDir, "failure.json")
	}
	return fmt.Errorf("%w: %v", ErrPlanner, cause)
}

// createRunDir allocates the run directory in the layout the invocation asked
// for: <issue>/logs/<run-id> under storage v2, or <state-root>/runs/<run-id>
// otherwise.
func createRunDir(options Options) (*run.Dir, *storage.Layout, error) {
	layout, err := planningLayout(options)
	if err != nil {
		return nil, nil, err
	}
	if layout != nil {
		if err := layout.Ensure(); err != nil {
			return nil, nil, err
		}
		directory, err := run.CreateIn(layout.LogsDir, options.Cwd)
		return directory, layout, err
	}
	directory, err := run.Create(options.StateRoot, options.Cwd)
	return directory, nil, err
}

// planningLayout derives the issue's storage geometry from --storage-root and
// the canonical planning issue. An absent root keeps the legacy run layout.
func planningLayout(options Options) (*storage.Layout, error) {
	if strings.TrimSpace(options.StorageRoot) == "" {
		return nil, nil
	}
	repository, number, err := registry.ParseRef(options.IssueRef)
	if err != nil {
		return nil, fmt.Errorf("%w: --storage-root needs the canonical planning issue: %v", ErrPlanner, err)
	}
	layout, err := storage.Derive(options.StorageRoot, repository, number)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPlanner, err)
	}
	return &layout, nil
}

// mirror copies one run document into a plan or evidence directory. The run
// tree remains the authority; a mirror that cannot be written is reported but
// never rewrites the journal or the plan.
func mirror(paths *storage.Paths, source, destination, name string) {
	if paths == nil || destination == "" {
		return
	}
	body, err := readBounded(source)
	if err != nil {
		return
	}
	if err := os.MkdirAll(destination, 0o700); err != nil {
		return
	}
	temporary := filepath.Join(destination, ".tmp-"+strconv.FormatInt(time.Now().UnixNano(), 16))
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return
	}
	_, writeErr := file.Write(body)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		_ = os.Remove(temporary)
		return
	}
	if err := os.Rename(temporary, filepath.Join(destination, name)); err != nil {
		_ = os.Remove(temporary)
	}
}

func refusalLocation(message string) (string, string) {
	rule := rulePattern.FindString(message)
	step := ""
	for _, pattern := range stepPatterns {
		if match := pattern.FindStringSubmatch(message); len(match) == 2 {
			step = match[1]
			break
		}
	}
	return rule, step
}

func validate(options Options) error {
	for name, value := range map[string]string{
		"config":       options.ConfigPath,
		"machine":      options.MachinePath,
		"cwd":          options.Cwd,
		"state-root":   options.StateRoot,
		"sassaby-root": options.SassabyRoot,
	} {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%w: %s is required", ErrPlanner, name)
		}
	}
	for name, value := range map[string]string{
		"cwd":          options.Cwd,
		"state-root":   options.StateRoot,
		"sassaby-root": options.SassabyRoot,
	} {
		if !filepath.IsAbs(value) {
			return fmt.Errorf("%w: %s must be an absolute path", ErrPlanner, name)
		}
	}
	if strings.TrimSpace(options.StorageRoot) != "" && !filepath.IsAbs(options.StorageRoot) {
		return fmt.Errorf("%w: --storage-root must be an absolute path", ErrPlanner)
	}
	if strings.TrimSpace(options.RegistryLeaf) == "" {
		return fmt.Errorf("%w: a planning launch needs the leaf its agent log publishes into (--planning-issue)", ErrPlanner)
	}
	if strings.TrimSpace(options.IssueRef) == "" {
		return fmt.Errorf("%w: a planning launch needs the canonical issue its rows name (--planning-issue)", ErrPlanner)
	}
	if !filepath.IsAbs(options.RegistryLeaf) {
		return fmt.Errorf("%w: registry leaf must be an absolute path", ErrPlanner)
	}
	if strings.TrimSpace(options.Prompt) == "" {
		return fmt.Errorf("%w: an operator prompt is required", ErrPlanner)
	}
	if !utf8.ValidString(options.Prompt) {
		return fmt.Errorf("%w: operator prompt must be valid UTF-8", ErrPlanner)
	}
	if options.IdleTimeout < 0 || options.ReadyTimeout < 0 {
		return fmt.Errorf("%w: timeouts cannot be negative", ErrPlanner)
	}
	return nil
}

// absoluteInput resolves one path the planning receipt records. An empty value
// stays empty; an unresolvable relative value is left as given so the load that
// follows reports the real error.
func absoluteInput(value string) string {
	if strings.TrimSpace(value) == "" {
		return value
	}
	absolute, err := filepath.Abs(value)
	if err != nil {
		return value
	}
	return absolute
}

func readBounded(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrPlanner, path)
	}
	if info.Size() > run.MaxArtifactBytes {
		return nil, fmt.Errorf("%w: %s is %d bytes; the limit is %d", ErrPlanner, path, info.Size(), run.MaxArtifactBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPlanner, err)
	}
	return data, nil
}

func defaultName(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

// composePrompt is the exact input the planner receives: the operator prompt
// verbatim, the machine and the catalog, the route contract, and one rule about
// the answer's shape.
func composePrompt(operator string, data request.Data, machineBytes, catalogBytes []byte, document *machine.Machine, servers map[string]config.MCPServer, permitted map[string][]string) []byte {
	var builder strings.Builder
	// The operator prompt is labelled so its boundary is unambiguous. The
	// harness, not the planner, supplies the route's prompt member from it.
	sum := sha256.Sum256([]byte(operator))
	fmt.Fprintf(&builder, "## Operator prompt (exactly %d bytes, sha256 %x)\n\n", len(operator), sum)
	builder.WriteString(operator)
	builder.WriteString("\n\n<!-- end of operator prompt; the harness writes the prompt member -->\n\n---\n\n")
	if background := strings.TrimSpace(data.Background); background != "" {
		builder.WriteString("## Background (read once)\n\n")
		builder.WriteString(background)
		builder.WriteString("\n\n")
	}
	if facts := strings.TrimSpace(data.Facts); facts != "" {
		builder.WriteString("## Request facts\n\n")
		builder.WriteString(facts)
		builder.WriteString("\n\n")
	}
	builder.WriteString("You plan exactly one route through the state machine below for the operator prompt above. ")
	builder.WriteString("You never execute a step: every step names the agent that will act in it. ")
	builder.WriteString("You do not decide the path. The machine owns the edges and the condition under which each may fire, ")
	builder.WriteString("and the runtime takes exactly one edge after each state, chosen from the evidence that state actually produced. ")
	builder.WriteString("Your route names the states in scope, the agent and objective for each, and acknowledges every edge among them. ")
	builder.WriteString("Where a step must use an MCP server, name it in that step's mcp list; the launcher builds and starts exactly those from the worktree before the step runs, so a step that needs none declares none. ")
	builder.WriteString("Dropping an edge is how a route would silently disband a gate, so it is refused; inventing one is refused too. ")
	builder.WriteString("Do not verify a step agent's preconditions or the contents of its packet: the step's own instance enforces them when it runs.\n\n")
	// Three rules the routes learned the hard way: a plan that cites criteria it
	// does not quote, or that demands a record the runner never writes, sends an
	// agent to block on something no step in the route can produce.
	builder.WriteString("## What a plan carries\n\n")
	builder.WriteString("Every acceptance criterion the route is judged against is written out in the plan, with its text, not only its identifier: a reviewer that must judge against AC-N cannot read a label alone. ")
	builder.WriteString("A requirement for a runner record — a provider run id, a tool server's commit or fingerprint, a launch identity — names the path the runner writes it to: the step's instance directory holds launch.json (the run, the gateway and the model) and mcp.json (each server's name, commit, pid and url). A plan never requires an artifact the runner does not write, and never asks an agent to invent one. ")
	builder.WriteString("A delivery step opens the pull request for its branch at the reviewed head, or updates the pull request that already exists for that branch; it pushes the head it delivered and never leaves an older pull request behind. ")
	// The head moves under a route: planning commits the plan, implementation
	// commits the change, and each review approves the head it read. A plan that
	// binds delivery to a head named before those commits asks it to push
	// something no review saw, and the delivery refuses — correctly.
	builder.WriteString("Name the delivery head as the one the route approved, never as a head quoted in the operator prompt: the plan and the change each commit, so the head the operator names is an ancestor at best. ")
	builder.WriteString("Every precondition a delivery step enforces — target approval, stack claimability, migration ledger, outgoing gates and holds — is satisfied by evidence the plan names and a step produces; a plan that leaves one unmet sends delivery to a disposition it cannot win.\n\n")
	builder.WriteString("## State machine\n\n```json\n")
	builder.Write(machineBytes)
	builder.WriteString("\n```\n\n")
	builder.WriteString("## Edges, as the machine declares them\n\n")
	for _, name := range sortedStateNames(document) {
		state := document.States[name]
		for _, edge := range state.Next {
			fmt.Fprintf(&builder, "- %s -> %s", name, edge.To)
			if edge.Suspend != nil {
				builder.WriteString(" (suspends in place)")
			}
			if len(edge.When) == 0 {
				builder.WriteString(" (unconditional)")
			} else {
				builder.WriteString(" when ")
				builder.WriteString(renderGuards(edge.When))
			}
			if len(edge.Requires) > 0 {
				conditions := make([]string, 0, len(edge.Requires))
				for _, requirement := range edge.Requires {
					conditions = append(conditions, requirement.Condition+" ("+requirement.Check+")")
				}
				builder.WriteString("; entering it requires ")
				builder.WriteString(strings.Join(conditions, ", "))
			}
			builder.WriteString("\n")
		}
	}
	builder.WriteString("\n## Capability catalog\n\n```json\n")
	builder.Write(catalogBytes)
	builder.WriteString("\n```\n\n")
	builder.WriteString("## MCP servers a step may declare\n\n")
	if len(servers) == 0 {
		builder.WriteString("The configuration declares no MCP servers, so no step may declare one.\n\n")
	} else {
		builder.WriteString("Each declared server is built from the worktree at the head the route runs against and started for that step alone. Declare one only where the step must use it: a step that edits configuration needs none, while a step that runs the BVT needs api-check. A declaration outside the agent's set is refused, so check the table before naming one.\n\n")
		builder.WriteString("| agent | may declare |\n|---|---|\n")
		agents := make([]string, 0, len(permitted))
		for agent := range permitted {
			agents = append(agents, agent)
		}
		sort.Strings(agents)
		for _, agent := range agents {
			builder.WriteString("| " + agent + " | " + strings.Join(permitted[agent], ", ") + " |\n")
		}
		builder.WriteString("\nThe servers are " + strings.Join(sortedServerNames(servers), ", ") + ".\n\n")
	}
	builder.WriteString("## Route schema\n\n")
	builder.WriteString("Return exactly one JSON object with these members and no others:\n\n")
	fmt.Fprintf(&builder, "The harness writes the route's \"prompt\" member from the %d bytes above, before validation; omit it, or leave anything you like there — it is replaced.\n\n", len(operator))
	builder.WriteString("```json\n{\n  \"version\": 2,\n")
	builder.WriteString("  \"machine\": {\"id\": \"<machine id>\", \"version\": <machine version>, \"sha256\": \"<machine digest>\"},\n")
	builder.WriteString("  \"entry\": \"<the machine's start state>\",\n")
	builder.WriteString("  \"steps\": {\"<state>\": {\"agent\": \"<an agent the state admits>\", \"objective\": \"<what a visit to this state achieves>\", \"mcp\": [\"<a server this agent may declare>\"]}},\n")
	builder.WriteString("  \"edges\": [\"<from>-><to>\"],\n")
	builder.WriteString("  \"terminal\": [\"<terminal states the walk may end in>\"],\n")
	builder.WriteString("  \"leaseChoices\": [{\"name\": \"<choice set>\", \"options\": [{\"name\": \"alpha\", \"leases\": [\"<key>\"]}, {\"name\": \"beta\", \"leases\": [\"<key>\"]}, {\"name\": \"gamma\", \"leases\": [\"<key>\"]}]}],\n")
	builder.WriteString("  \"nodeLeases\": [{\"fromNode\": \"<state>\", \"throughNode\": \"<state>\", \"leases\": [\"<key>\"], \"exitWhen\": {\"outsideStates\": [\"<state>\", \"<state>\"]}}, {\"fromNode\": \"<state>\", \"throughNode\": \"<state>\", \"choice\": \"<choice set>\"}],\n")
	builder.WriteString("  \"rationale\": \"<one short paragraph>\"\n}\n```\n\n")
	builder.WriteString("A step that runs api-check may carry the selection it must execute, exactly as the selector returned it:\n\n")
	builder.WriteString("```json\n\"<state>\": {\"agent\": \"<admitted agent>\", \"objective\": \"...\", \"mcp\": [\"api-check\"],\n  \"spec\": {\"kind\": \"api-check-selection\", \"suites\": [\"<suite file>\"], \"scenarios\": [\"<suite file>#<scenario name>\"],\n           \"derivedFrom\": {\"routes\": [\"<METHOD /path>\"], \"stacks\": [\"<stack>\"]},\n           \"escalation\": {\"to\": \"corpus\", \"reason\": \"<why>\"},\n           \"digest\": \"<the sha256 the selector printed for exactly this object>\"}}\n```\n\n")
	fmt.Fprintf(&builder, "The machine is %q version %d with digest %s; the route's machine member must equal it exactly.\n\n", document.ID, document.Version, document.Digest)
	builder.WriteString("Rules, all enforced:\n")
	builder.WriteString("- R1: version is 2 and no member outside the schema appears. A list of steps is no longer a route.\n")
	builder.WriteString("- R3: entry is the machine's start state, every state in steps is declared by the machine, and every state in steps is reachable from entry through the edges you acknowledge. The route is the SUBGRAPH this change traverses, not the whole reachable graph: a branch the change does not take is simply left out, and its absence is the statement that this plan does not carry it.\n")
	builder.WriteString("- R4: each state's agent is admitted by that state, is defined by the configuration, is not the special planner agent, and each objective is non-empty.\n")
	builder.WriteString("- R5: every edge you write is \"<from>-><to>\", is a machine edge, and both ends have a step; an edge named twice is refused. Edges you do not write are not carried.\n")
	builder.WriteString("- R6: terminal names states in the machine's terminalStates list, and at least one is reachable from entry. A terminal route ends at a declared terminal; holding states are steps, never terminals.\n")
	fmt.Fprintf(&builder, "- R7: the runtime allows at most %d visit(s) of any one state.\n", document.MaxVisits)
	fmt.Fprintf(&builder, "- R8: the harness fills \"prompt\" with exactly the %d bytes under ## Operator prompt (sha256 %x) before the route is validated. You are not asked to reproduce it: omit the member, or leave it; it is replaced. An externally supplied route is still refused when its prompt does not equal the operator prompt.\n", len(operator), sum)
	builder.WriteString("- R9: at most 64 states and at most 1 MiB.\n")
	builder.WriteString("- R10: a step's mcp list names only servers its agent may declare; the configuration defines them, and a step may not invent or repeat one.\n")
	builder.WriteString("- R12 (issue #8474): a step's `spec` freezes an api-check selection and is checked against the request's surface corpus. Every suite and scenario in it must exist in that corpus, every scenario is `<suite file>#<scenario name>` from a suite the selection lists, and a listed suite must select at least one scenario. `escalation.to` may only be `corpus`, and then the selection must equal the corpus exactly. `digest` must be the sha256 the selector printed for exactly this object. The selection must contain every suite and scenario of the request's PROPOSAL: widen, never narrow. A step with a spec must declare the api-check server. Include a spec only when the request carries a proposal; never invent one.\n")
	builder.WriteString("- R11: leases are declared as SPANS, not per step: `nodeLeases`: [{\"fromNode\": \"<state>\", \"throughNode\": \"<state>\", \"leases\": [\"<key>\"]}] or [{\"atNode\": \"<state>\", \"leases\": [\"<key>\"]}]. The keys are held from the entry of fromNode until the exit of throughNode. A fromNode..throughNode span may add `exitWhen`: `{\"outsideStates\": [\"<state>\", ...]}`, an allow-list of states in which the span stays open; entering any other state closes the span even when throughNode is still reachable through a rework loop, and a later fresh entry to fromNode reopens it. outsideStates must be non-empty, name only states the route declares, and include both fromNode and throughNode; exitWhen is refused on an atNode span. Omit exitWhen to keep the default terminus-reachability rule. Every key must be in the opening agent allowed set, and a span that can never open is refused.\n")
	builder.WriteString("- R14 (lease choices): a route may declare an arbitrary N-way `leaseChoices` set (N >= 1), for example `{\"name\": \"zone\", \"options\": [{\"name\": \"alpha\", \"leases\": [\"resource-a\"]}, {\"name\": \"beta\", \"leases\": [\"resource-b\"]}, {\"name\": \"gamma\", \"leases\": [\"resource-c\"]}]}`. Choice-set names and option names are unique, each option's leases list is non-empty, and every option key must be in the opening agent allowed set because any option may be selected. A span referencing a choice set uses `{\"fromNode\": ..., \"throughNode\": ..., \"choice\": \"<set>\"}` or `atNode` instead of `leases`; `option` restricts that span to one named option, and `reuse` names an earlier span id (or explicit `id` on the earlier span) whose selected option this span shares. By default each distinct-consuming span binds a different option; the number of distinct-consuming spans in a set must not exceed the option count, and two distinct spans may not both select the same explicit option. Fixed `leases` and `choice` are mutually exclusive. No pair of overlapping spans may require a common key under any allowed binding; overlapping spans that are not nested cannot share a key.\n\n")
	builder.WriteString("Answer with exactly one JSON object and nothing else: no prose, no code fence, no second object.\n\n")
	builder.WriteString("If no legal route exists for the prompt, refuse instead and return exactly:\n\n")
	builder.WriteString("```json\n{\"version\": 1, \"refusal\": \"<one sentence naming what is missing>\"}\n```")
	return []byte(builder.String())
}

// sortedServerNames lists the configuration's MCP servers in a stable order.
func sortedServerNames(servers map[string]config.MCPServer) []string {
	names := make([]string, 0, len(servers))
	for name := range servers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// sortedStateNames lists the machine's states in a stable order.
func sortedStateNames(document *machine.Machine) []string {
	names := make([]string, 0, len(document.States))
	for name := range document.States {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// renderGuards states an edge's condition in words.
func renderGuards(guards []machine.Guard) string {
	parts := make([]string, 0, len(guards))
	for _, guard := range guards {
		if len(guard.Equals) > 0 {
			parts = append(parts, fmt.Sprintf("%s.%s equals %s", guard.Evidence, guard.Field, strings.TrimSpace(string(guard.Equals))))
			continue
		}
		values := make([]string, 0, len(guard.In))
		for _, value := range guard.In {
			values = append(values, strings.TrimSpace(string(value)))
		}
		parts = append(parts, fmt.Sprintf("%s.%s is one of [%s]", guard.Evidence, guard.Field, strings.Join(values, ", ")))
	}
	return strings.Join(parts, " and ")
}

// plannerRefusal recognizes the declared refusal shape. A reply that is neither
// a route nor this refusal is refused by route validation, never interpreted.
func plannerRefusal(object []byte) (string, bool) {
	var refusal struct {
		Version int    `json:"version"`
		Refusal string `json:"refusal"`
	}
	decoder := json.NewDecoder(bytes.NewReader(object))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&refusal); err != nil {
		return "", false
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return "", false
	}
	if refusal.Version != 1 || strings.TrimSpace(refusal.Refusal) == "" {
		return "", false
	}
	return refusal.Refusal, true
}
