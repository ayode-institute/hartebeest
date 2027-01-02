// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Command hartebeest validates a Hartebeest configuration, derives the capability
// catalog a special agent plans from, plans a route through a declared state
// machine, and executes an accepted route one step at a time.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/ayode-institute/hartebeest/internal/announcement"
	"github.com/ayode-institute/hartebeest/internal/catalog"
	"github.com/ayode-institute/hartebeest/internal/config"
	"github.com/ayode-institute/hartebeest/internal/execution"
	"github.com/ayode-institute/hartebeest/internal/klipspringer"
	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/planner"
	"github.com/ayode-institute/hartebeest/internal/registry"
	"github.com/ayode-institute/hartebeest/internal/route"
	"github.com/ayode-institute/hartebeest/internal/router"
	"github.com/ayode-institute/hartebeest/internal/runtimeconfig"
	"github.com/ayode-institute/hartebeest/materialize"
)

// version is stamped from the Git tag by `make build` and install.sh
// (`-ldflags "-X main.version=…"`); a plain `go build` keeps the source default.
// A constant cannot be stamped, and renaming this silently reverts released
// binaries to the development string.
var version = "0.1.0-dev"

// errUsage separates a malformed invocation from a refused document.
var errUsage = errors.New("usage error")

// errRefused marks a recorded route refusal: the run succeeded, the answer did
// not. main exits 1 for it, and the refusal path is already on stdout.
var errRefused = errors.New("route refused")

const usage = `hartebeest — plan and execute a route through a declared state machine.

usage:
  hartebeest validate --config PATH        validate a configuration and everything it references
  hartebeest catalog build --agents DIR    derive the capability catalog from a role tree
                           [--output PATH]   (default: standard output)
  hartebeest projection --config PATH      write the Blesbok-safe projection of the configuration
                         [--output PATH]
  hartebeest machine validate --machine P  validate a declared state machine
  hartebeest machine checks                 list the entry preconditions a machine may name
  hartebeest machine resolve --machine P    decide which edge a state takes for an evidence set
            --state S [--evidence NAME=PATH ...] [--evidence-dir DIR] [--explain]
                                             exits 0 one edge, 3 none, 4 more than one
  hartebeest route validate --machine P    validate one planned route against its machine
            --route P [--config P] [--special-agent NAME] [--prompt TEXT]
  hartebeest plan --config PATH            plan one route and record the evidence
            --machine PATH --cwd DIR --state-root DIR --sassaby-root DIR [--registry-root DIR]
            [--storage-root DIR] (absolute; the fleet uses ~/eland)
            --planning-issue PROJECT#N (the issue whose leaf receives the planner's logs)
            [--tracker-locator LOCATOR] (defaults to --planning-issue for github)
            --prompt TEXT [--context PATH] [--surface-manifest PATH]
            [--klipspringer PATH] [--opencode PATH]
            [--blesbok PATH] [--provider-id blesbok|modelrouter]
            [--report PATH]
  hartebeest run --route PATH              execute an accepted route, one instance per visit,
            --accept evidence                launching the programs the plan recorded
            [--storage-root DIR] [--klipspringer PATH] [--opencode PATH] [--blesbok PATH]
            [--provider-id blesbok|modelrouter] [--report PATH] [--max-duration D]
            [--tool-timeout D] [--depends-on REF] [--wake-when terminal|outcome] [--decision-file PATH]
  hartebeest resume --run DIR              continue a run at its first incomplete step,
            --accept evidence                launching the programs the plan recorded
            [--storage-root DIR] [--klipspringer PATH] [--opencode PATH] [--blesbok PATH]
            [--provider-id blesbok|modelrouter] [--report PATH] [--max-duration D]
            [--tool-timeout D] [--depends-on REF] [--wake-when terminal|outcome] [--decision-file PATH]
  hartebeest status --run DIR              print a run's route and journal
            [--storage-root DIR] [--json]    (reconcile the issue leaf's @state rows)
  hartebeest status --ready-file PATH      report one live instance's route and
            [--json] [--klipspringer PATH]   Klipspringer/Blesbok status
  hartebeest archive --run DIR             write the run's archivist record
            [--stop]                         (backfill a stop archive)
  hartebeest env --run DIR --step STEP      print the effective child environment for a step
            [--klipspringer PATH]            (no launch; the run-config decides)
  hartebeest steer --run DIR --text TEXT   deliver one instruction into the run's live instance
                   [--ready-file PATH]      (recover the run from a step ready file)
                   [--interrupt]           interrupt the current turn and deliver immediately
                   [--klipspringer PATH]
  hartebeest pause --ready-file PATH       hold the live instance at its next response/tool boundary
                   [--run DIR]              (or select the live step in a run)
                   [--klipspringer PATH]
  hartebeest resume --ready-file PATH      release a paused live instance
                   [--klipspringer PATH]
  hartebeest stop --ready-file PATH         stop the Klipspringer a step ready file names
                   [--force] [--timeout D]  (SIGKILL after the wait; default 30s)
  hartebeest forgive --run DIR --step ID   stop charging a state for a stop the harness caused
                    --reason TEXT          (the stop stays in the journal; the reason is recorded)
  hartebeest repin --run DIR --reason TEXT re-record the digests of inputs an operator changed
                                          deliberately (each old -> new digest is journaled)
  hartebeest materialize --role NAME       build one self-contained instruction root
            --packet DIR --pool DIR --root DIR
  hartebeest version                       print the build version
  hartebeest help                          print this text

A configuration is a Klipspringer agents.json document with the Hartebeest-owned
"special-agents", "instructions", "capabilities" and optional "mcp" nodes. See
docs/design.md for the accepted shape and the refusals Hartebeest applies.
`

func main() {
	// A vendored contract this build cannot enforce would otherwise fail at the
	// first launch, after a route has begun. Fail here, by name, before anything
	// starts.
	if err := klipspringer.ValidateVendoredContract(); err != nil {
		fmt.Fprintf(os.Stderr, "hartebeest: %v\n", err)
		os.Exit(1)
	}
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "hartebeest: %v\n", err)
		if errors.Is(err, errUsage) {
			os.Exit(2)
		}
		var coded interface{ ExitCode() int }
		if errors.As(err, &coded) {
			os.Exit(coded.ExitCode())
		}
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stdout, usage)
		return fmt.Errorf("%w: a command is required", errUsage)
	}
	switch args[0] {
	case "validate":
		return validate(args[1:], stdout, stderr)
	case "catalog":
		return catalogCommand(args[1:], stdout, stderr)
	case "materialize":
		return materializeCommand(args[1:], stdout, stderr)
	case "machine":
		return machineCommand(args[1:], stdout, stderr)
	case "route":
		return routeCommand(args[1:], stdout, stderr)
	case "projection":
		return projectionCommand(args[1:], stdout, stderr)
	case "plan":
		return planCommand(args[1:], stdout, stderr)
	case "run":
		return runCommand(args[1:], stdout, stderr, false)
	case "resume":
		// `resume --run DIR --accept evidence` continues a stopped route;
		// `resume --ready-file PATH` releases a paused live instance.
		if hasReadyFileFlag(args[1:]) {
			return controlCommand(args[1:], stdout, stderr, false)
		}
		return runCommand(args[1:], stdout, stderr, true)
	case "env":
		return envCommand(args[1:], stdout, stderr)
	case "status":
		return statusCommand(args[1:], stdout, stderr)
	case "archive":
		return archiveCommand(args[1:], stdout, stderr)
	case "steer":
		return steerCommand(args[1:], stdout, stderr)
	case "pause":
		return controlCommand(args[1:], stdout, stderr, true)
	case "stop":
		return stopCommand(args[1:], stdout, stderr)
	case "forgive":
		return forgiveCommand(args[1:], stdout, stderr)
	case "repin":
		return repinCommand(args[1:], stdout, stderr)
	case "version":
		if len(args) > 1 {
			return fmt.Errorf("%w: version takes no arguments", errUsage)
		}
		fmt.Fprintf(stdout, "hartebeest %s\n", version)
		return nil
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return nil
	default:
		return fmt.Errorf("%w: unknown command %q", errUsage, args[0])
	}
}

// steerCommand delivers one instruction into a running step. It exists because a
// step that is going wrong has no other lever: stopping it throws away the work
// the attempt has already produced, and waiting can cost hours.
func steerCommand(args []string, stdout, stderr io.Writer) error {
	set := flag.NewFlagSet("steer", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	runDir := set.String("run", "", "the run to steer")
	readyFile := set.String("ready-file", "", "the step ready file to steer; the run is recovered from it")
	text := set.String("text", "", "the instruction to deliver")
	interrupt := set.Bool("interrupt", false, "interrupt the running turn and deliver immediately")
	klipspringerBinary := set.String("klipspringer", "", "the Klipspringer binary")
	if err := set.Parse(args); err != nil {
		return errUsage
	}
	if set.NArg() > 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, set.Arg(0))
	}
	if strings.TrimSpace(*text) == "" {
		return fmt.Errorf("%w: --text is required", errUsage)
	}
	if (strings.TrimSpace(*runDir) == "") == (strings.TrimSpace(*readyFile) == "") {
		return fmt.Errorf("%w: steer takes exactly one of --run or --ready-file", errUsage)
	}
	provided := map[string]bool{}
	set.Visit(func(parsed *flag.Flag) { provided[parsed.Name] = true })
	policy, policyErr := runtimePolicy(stderr)
	if policyErr != nil {
		return policyErr
	}
	options := execution.SteerOptions{
		RunDir: *runDir, Text: *text, Interrupt: *interrupt,
		Klipspringer: resolveKlipspringer(*klipspringerBinary, provided["klipspringer"], policy.Binaries),
	}
	if strings.TrimSpace(*readyFile) != "" {
		if !filepath.IsAbs(*readyFile) || filepath.Clean(*readyFile) != *readyFile {
			return fmt.Errorf("%w: --ready-file must be a clean absolute path", errUsage)
		}
		derived, err := runDirForReadyFile(*readyFile)
		if err != nil {
			return err
		}
		options.RunDir = derived
		options.ReadyFile = *readyFile
		options.StepID = stepForReadyFile(*readyFile)
	}
	var result *execution.SteerResult
	var err error
	if options.ReadyFile != "" {
		result, err = execution.SteerReadyFile(context.Background(), options)
	} else {
		result, err = execution.Steer(context.Background(), options)
	}
	if err != nil {
		return err
	}
	recorded := result.Recorded
	if recorded == "" {
		recorded = "unrecorded"
	}
	fmt.Fprintf(stdout, "steer %s %s %s interrupted=%t recorded=%s\n", result.StepID, result.SessionID, result.InboxID, result.Interrupted, recorded)
	return nil
}

// hasReadyFileFlag distinguishes the live pause/resume control from the route
// resume command that already owns `resume --run DIR`.
func hasReadyFileFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--ready-file" || strings.HasPrefix(arg, "--ready-file=") {
			return true
		}
	}
	return false
}

// controlCommand holds or releases a live step instance through Klipspringer's
// ready-file control. It mirrors steer's --run/--ready-file targeting: a plan's
// ready file sits at the run root and a route step's under steps/.
func controlCommand(args []string, stdout, stderr io.Writer, paused bool) error {
	action := "resume"
	if paused {
		action = "pause"
	}
	set := flag.NewFlagSet(action, flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	runDir := set.String("run", "", "the run whose live instance is controlled")
	readyFile := set.String("ready-file", "", "the step ready file to control; the run is recovered from it")
	klipspringerBinary := set.String("klipspringer", "", "the Klipspringer binary")
	if err := set.Parse(args); err != nil {
		return errUsage
	}
	if set.NArg() > 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, set.Arg(0))
	}
	if (strings.TrimSpace(*runDir) == "") == (strings.TrimSpace(*readyFile) == "") {
		return fmt.Errorf("%w: %s takes exactly one of --run or --ready-file", errUsage, action)
	}
	provided := map[string]bool{}
	set.Visit(func(parsed *flag.Flag) { provided[parsed.Name] = true })
	policy, policyErr := runtimePolicy(stderr)
	if policyErr != nil {
		return policyErr
	}
	options := execution.ControlOptions{
		RunDir:       *runDir,
		Klipspringer: resolveKlipspringer(*klipspringerBinary, provided["klipspringer"], policy.Binaries),
	}
	viaReadyFile := strings.TrimSpace(*readyFile) != ""
	if viaReadyFile {
		if !filepath.IsAbs(*readyFile) || filepath.Clean(*readyFile) != *readyFile {
			return fmt.Errorf("%w: --ready-file must be a clean absolute path", errUsage)
		}
		derived, err := runDirForReadyFile(*readyFile)
		if err != nil {
			return err
		}
		options.RunDir = derived
		options.ReadyFile = *readyFile
		options.StepID = stepForReadyFile(*readyFile)
	}
	var result *execution.ControlResult
	var err error
	switch {
	case paused && viaReadyFile:
		result, err = execution.PauseReadyFile(context.Background(), options)
	case paused:
		result, err = execution.Pause(context.Background(), options)
	case viaReadyFile:
		result, err = execution.ResumeReadyFile(context.Background(), options)
	default:
		result, err = execution.Resume(context.Background(), options)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%s %s %s paused=%t\n", action, result.StepID, result.SessionID, result.Paused)
	return nil
}

// stopReport is the machine-readable result of one stop. An expected refusal is
// a result, not a command failure: the caller records the outcome it asked for.
type stopReport struct {
	PID       int    `json:"pid"`
	ReadyFile string `json:"readyFile"`
	RunDir    string `json:"runDir,omitempty"`
	Outcome   string `json:"outcome"`
	Message   string `json:"message,omitempty"`
}

func stopCommand(args []string, stdout, stderr io.Writer) error {
	set := flag.NewFlagSet("stop", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	readyFile := set.String("ready-file", "", "the step ready file naming the Klipspringer to stop")
	klipspringerBinary := set.String("klipspringer", "", "the Klipspringer binary; defaults to the runtime policy")
	force := set.Bool("force", false, "send SIGKILL when SIGINT does not stop the process in time")
	timeout := set.Duration("timeout", 30*time.Second, "how long to wait after SIGINT")
	if err := set.Parse(args); err != nil {
		return errUsage
	}
	if set.NArg() > 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, set.Arg(0))
	}
	if strings.TrimSpace(*readyFile) == "" {
		return fmt.Errorf("%w: --ready-file is required", errUsage)
	}
	if !filepath.IsAbs(*readyFile) || filepath.Clean(*readyFile) != *readyFile {
		return fmt.Errorf("%w: --ready-file must be a clean absolute path", errUsage)
	}
	provided := map[string]bool{}
	set.Visit(func(parsed *flag.Flag) { provided[parsed.Name] = true })
	policy, policyErr := runtimePolicy(stderr)
	if policyErr != nil {
		return policyErr
	}
	binary := resolveKlipspringer(*klipspringerBinary, provided["klipspringer"], policy.Binaries)
	report := stopReport{ReadyFile: *readyFile}
	derived, err := runDirForReadyFile(*readyFile)
	if err != nil {
		return err
	}
	report.RunDir = derived
	body, err := readReadyFile(*readyFile)
	if err != nil {
		report.Outcome = "not-found"
		report.Message = "ready file is unreadable: " + err.Error()
		return printStopReport(stdout, report)
	}
	var ready struct {
		URL        string          `json:"url"`
		SessionID  string          `json:"sessionID"`
		PID        int             `json:"pid"`
		Supervisor json.RawMessage `json:"supervisor"`
	}
	if json.Unmarshal(body, &ready) != nil || ready.PID <= 0 || ready.URL == "" || ready.SessionID == "" {
		report.Outcome = "not-found"
		report.Message = "ready file names no live instance"
		return printStopReport(stdout, report)
	}
	report.PID = ready.PID
	envelope := filepath.Join(filepath.Dir(*readyFile), "launch.json")
	if !klipspringer.SupervisorForReady(klipspringer.Ready{PID: ready.PID, Supervisor: ready.Supervisor}, envelope, binary) {
		report.Outcome = "refused"
		report.Message = fmt.Sprintf("pid %d is not the Klipspringer for %s", ready.PID, envelope)
		return printStopReport(stdout, report)
	}
	report.Outcome, report.Message = klipspringer.Stop(ready.PID, *timeout, *force)
	return printStopReport(stdout, report)
}

// readReadyFile bounds the read before it allocates: a ready file is a small
// document, and a corrupt one must not be read into memory in full.
func readReadyFile(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, 64<<10+1))
	if err != nil {
		return nil, err
	}
	if len(body) > 64<<10 {
		return nil, fmt.Errorf("ready file exceeds 64 KiB")
	}
	return body, nil
}

func printStopReport(stdout io.Writer, report stopReport) error {
	encoded, err := json.Marshal(report)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, string(encoded))
	return err
}

func validate(args []string, stdout, stderr io.Writer) error {
	set := flag.NewFlagSet("validate", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	path := set.String("config", "", "path to the configuration document")
	if err := set.Parse(args); err != nil {
		return errUsage
	}
	if set.NArg() > 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, set.Arg(0))
	}
	if strings.TrimSpace(*path) == "" {
		return fmt.Errorf("%w: --config is required", errUsage)
	}
	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "valid %s\n", cfg.Path())
	fmt.Fprintf(stdout, "agents %d %s\n", len(cfg.Agents()), strings.Join(cfg.Agents(), " "))
	fmt.Fprintf(stdout, "%s %s\n", config.RoutePlanner, cfg.RoutePlannerAgent())
	fmt.Fprintf(stdout, "packets %d\n", len(cfg.Agents()))
	fmt.Fprintf(stdout, "catalog %s %d agents\n", cfg.CatalogPath(), len(cfg.Catalog().Agents))
	return nil
}

func materializeCommand(args []string, stdout, stderr io.Writer) error {
	set := flag.NewFlagSet("materialize", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	role := set.String("role", "", "the agent the root is built for")
	packet := set.String("packet", "", "the role tree, normally <repo>/agents/<role>")
	pool := set.String("pool", "", "the shared document root")
	root := set.String("root", "", "the directory to build")
	if err := set.Parse(args); err != nil {
		return errUsage
	}
	if set.NArg() > 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, set.Arg(0))
	}
	manifest, err := materialize.Build(materialize.Options{Role: *role, Packet: *packet, Pool: *pool, Root: *root})
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "materialized %s role=%s files=%d\n", *root, manifest.Role, len(manifest.Files))
	return nil
}

func catalogCommand(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: catalog needs a subcommand: build", errUsage)
	}
	if args[0] != "build" {
		return fmt.Errorf("%w: unknown catalog subcommand %q", errUsage, args[0])
	}
	set := flag.NewFlagSet("catalog build", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	agents := set.String("agents", "", "path to the role tree (one directory per agent)")
	output := set.String("output", "", "write the catalog here instead of standard output")
	if err := set.Parse(args[1:]); err != nil {
		return errUsage
	}
	if set.NArg() > 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, set.Arg(0))
	}
	if strings.TrimSpace(*agents) == "" {
		return fmt.Errorf("%w: --agents is required", errUsage)
	}
	doc, err := catalog.Build(*agents)
	if err != nil {
		return err
	}
	encoded, err := doc.Encode()
	if err != nil {
		return err
	}
	if strings.TrimSpace(*output) == "" {
		_, err = stdout.Write(encoded)
		return err
	}
	if err := os.WriteFile(*output, encoded, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "catalog %s %d agents\n", *output, len(doc.Agents))
	return nil
}

func machineCommand(args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "checks" {
		if len(args) > 1 {
			return fmt.Errorf("%w: machine checks takes no argument", errUsage)
		}
		for _, check := range router.Checks() {
			fmt.Fprintln(stdout, check)
		}
		return nil
	}
	if len(args) > 0 && args[0] == "resolve" {
		return machineResolveCommand(args[1:], stdout, stderr)
	}
	if len(args) == 0 || args[0] != "validate" {
		return fmt.Errorf("%w: machine needs the subcommand validate, checks or resolve", errUsage)
	}
	set := flag.NewFlagSet("machine validate", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	path := set.String("machine", "", "path to the machine document")
	if err := set.Parse(args[1:]); err != nil {
		return errUsage
	}
	if strings.TrimSpace(*path) == "" {
		return fmt.Errorf("%w: --machine is required", errUsage)
	}
	m, err := machine.Load(*path)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "valid machine %s v%d\n", m.ID, m.Version)
	fmt.Fprintf(stdout, "states %d %s\n", len(m.States), strings.Join(sortedKeys(m.States), " "))
	fmt.Fprintf(stdout, "terminalStates %s\n", strings.Join(m.TerminalStates, " "))
	fmt.Fprintf(stdout, "holdingStates %s\n", strings.Join(m.HoldingStates, " "))
	fmt.Fprintf(stdout, "edges %d\n", countEdges(m))
	fmt.Fprintf(stdout, "digest %s\n", m.Digest)
	return nil
}

// countEdges totals the declared transitions, for the validate summary.
func countEdges(m *machine.Machine) int {
	total := 0
	for _, state := range m.States {
		total += len(state.Next)
	}
	return total
}

func routeCommand(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "validate" {
		return fmt.Errorf("%w: route needs the subcommand validate", errUsage)
	}
	set := flag.NewFlagSet("route validate", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	machinePath := set.String("machine", "", "path to the machine the route was planned on")
	routePath := set.String("route", "", "path to the route document")
	configPath := set.String("config", "", "optional configuration: every step agent must be defined there")
	specialAgent := set.String("special-agent", "", "optional planner key: it may plan, never execute")
	prompt := set.String("prompt", "", "optional operator prompt the route must quote byte for byte")
	if err := set.Parse(args[1:]); err != nil {
		return errUsage
	}
	if strings.TrimSpace(*machinePath) == "" || strings.TrimSpace(*routePath) == "" {
		return fmt.Errorf("%w: --machine and --route are required", errUsage)
	}
	m, err := machine.Load(*machinePath)
	if err != nil {
		return err
	}
	options := route.Options{SpecialAgent: *specialAgent, Prompt: *prompt}
	if strings.TrimSpace(*configPath) != "" {
		cfg, err := config.Load(*configPath)
		if err != nil {
			return err
		}
		options.Agents = cfg.Agents()
		options.MCP = cfg.MCPPermitted()
		if options.SpecialAgent == "" {
			options.SpecialAgent = cfg.RoutePlannerAgent()
		}
	}
	r, err := route.Load(*routePath, m, options)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "valid route %s\n", r.Path)
	fmt.Fprintf(stdout, "machine %s v%d sha256:%s\n", m.ID, m.Version, m.Digest)
	printRoute(stdout, r)
	return nil
}

func projectionCommand(args []string, stdout, stderr io.Writer) error {
	set := flag.NewFlagSet("projection", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	configPath := set.String("config", "", "path to the configuration document")
	output := set.String("output", "", "write the projection here instead of standard output")
	if err := set.Parse(args); err != nil {
		return errUsage
	}
	if set.NArg() > 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, set.Arg(0))
	}
	if strings.TrimSpace(*configPath) == "" {
		return fmt.Errorf("%w: --config is required", errUsage)
	}
	raw, err := os.ReadFile(*configPath)
	if err != nil {
		return err
	}
	configuration, err := config.Parse(raw)
	if err != nil {
		return err
	}
	projection, err := configuration.Projection()
	if err != nil {
		return err
	}
	if strings.TrimSpace(*output) == "" {
		_, err = stdout.Write(projection)
		return err
	}
	if err := os.WriteFile(*output, projection, 0600); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "projection %s %d bytes\n", *output, len(projection))
	return nil
}

// resolvePlanningLeaf turns the planning issue the operator names into the one
// leaf the planner's agent log publishes into. Planning has no address of its
// own, so the operator must name the single issue the plan serves or the
// umbrella that covers the plan's issues. The leaf is computed once here, by the
// registry's own address function, and handed to every writer.
func resolvePlanningLeaf(root, raw string) (string, string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", "", fmt.Errorf("%w: --planning-issue is required; a planning launch has no address of its own", errUsage)
	}
	// The operator names the issue canonically, owner and all: the owner is the one
	// piece the leaf cannot supply, and every row must name it.
	repository, number, err := registry.ParseRef(value)
	if err != nil {
		return "", "", fmt.Errorf("%w: --planning-issue %v", errUsage, err)
	}
	project := repository
	if slash := strings.LastIndexByte(project, '/'); slash >= 0 {
		project = project[slash+1:]
	}
	leaf, err := registry.Leaf(root, project, number)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", errUsage, err)
	}
	if err := registry.Ensure(leaf); err != nil {
		return "", "", fmt.Errorf("%w: %v", errUsage, err)
	}
	return leaf, fmt.Sprintf("%s#%d", repository, number), nil
}

func planCommand(args []string, stdout, stderr io.Writer) error {
	set := flag.NewFlagSet("plan", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	configPath := set.String("config", "", "path to the configuration document")
	machinePath := set.String("machine", "", "path to the machine document")
	cwd := set.String("cwd", "", "the checkout the planner works against")
	stateRoot := set.String("state-root", "", "the durable state root; it must lie outside the checkout")
	sassabyRoot := set.String("sassaby-root", "", "a mounted Sassaby filesystem for the launch's evidence")
	storageRoot := set.String("storage-root", "", "the fleet storage root (absolute; the fleet uses ~/eland)")
	registryRoot := set.String("registry-root", "", "the per-issue record registry this run writes into (default $XDG_STATE_HOME/registry)")
	planningIssue := set.String("planning-issue", "", "the issue whose leaf receives the planner's agent log: owner/repository#number (required)")
	trackerLocator := set.String("tracker-locator", "", "the issue locator for the tracker announcement (defaults to --planning-issue for github)")
	prompt := set.String("prompt", "", "the operator prompt, recorded byte for byte")
	contextPath := set.String("context", "", "request data (issue, scope, head, fleet state) supplied to the planner, not quoted in the route")
	surfaceManifest := set.String("surface-manifest", "", "the harness's surface corpus and selector proposal; frozen into the plan for R12 (issue #8474)")
	klipspringerBinary := set.String("klipspringer", "", "the Klipspringer binary")
	opencode := set.String("opencode", "opencode", "the native runtime Klipspringer drives")
	blesbok := set.String("blesbok", "blesbok", "the Blesbok binary Klipspringer starts")
	provider := set.String("provider-id", "blesbok", "the provider Klipspringer selects (blesbok or modelrouter)")
	report := set.String("report", "", "Blesbok's model-validation report (absolute; Blesbok refuses without one)")
	readyTimeout := set.Duration("ready-timeout", planner.DefaultReadyTimeout, "how long to wait for the launch's ready file")
	idleTimeout := set.Duration("idle-timeout", planner.DefaultIdleTimeout, "how long without a new completed agent turn before the step is abandoned")
	maxDuration := set.Duration("max-duration", 0, "optional total cap for the session (0 = none)")
	if err := set.Parse(args); err != nil {
		return errUsage
	}
	if set.NArg() > 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, set.Arg(0))
	}
	provided := map[string]bool{}
	set.Visit(func(parsed *flag.Flag) { provided[parsed.Name] = true })
	localPath, legacyLocal := runtimeconfig.ResolveLocalPath(strings.TrimSpace(os.Getenv("HARTEBEEST_LOCAL_CONFIG")))
	if legacyLocal {
		fmt.Fprintf(stderr, "hartebeest: warning: %s is deprecated; move it to %s\n", localPath, runtimeconfig.DefaultLocalPath())
	}
	local, localErr := runtimeconfig.LoadLocal(localPath)
	if localErr != nil {
		return localErr
	}
	if strings.TrimSpace(*sassabyRoot) == "" {
		*sassabyRoot = local.RegistryDirectory
	}
	if strings.TrimSpace(*registryRoot) == "" && local.RegistryDirectory != "" {
		*registryRoot = local.RegistryDirectory
	}
	for name, value := range map[string]string{
		"--config": *configPath, "--machine": *machinePath, "--cwd": *cwd,
		"--state-root": *stateRoot, "--sassaby-root": *sassabyRoot, "--prompt": *prompt,
	} {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%w: %s is required", errUsage, name)
		}
	}
	if strings.TrimSpace(*storageRoot) != "" && !filepath.IsAbs(*storageRoot) {
		return fmt.Errorf("%w: --storage-root must be an absolute path", errUsage)
	}
	var surface *route.SurfaceManifest
	if strings.TrimSpace(*surfaceManifest) != "" {
		loaded, loadErr := route.LoadSurfaceManifest(*surfaceManifest)
		if loadErr != nil {
			return loadErr
		}
		surface = loaded
	}
	contextText := ""
	if strings.TrimSpace(*contextPath) != "" {
		data, err := os.ReadFile(*contextPath)
		if err != nil {
			return err
		}
		if len(data) > 1<<20 {
			return fmt.Errorf("%w: context exceeds 1 MiB", errUsage)
		}
		contextText = string(data)
	}
	root := strings.TrimSpace(*registryRoot)
	if root == "" {
		resolved, err := registry.DefaultRoot()
		if err != nil {
			return err
		}
		root = resolved
	}
	if !filepath.IsAbs(root) {
		return fmt.Errorf("%w: --registry-root must be an absolute path: %q", errUsage, root)
	}
	planningLeaf, planningIssueRef, err := resolvePlanningLeaf(root, *planningIssue)
	if err != nil {
		return err
	}
	locator := strings.TrimSpace(*trackerLocator)
	if locator == "" {
		locator = planningIssueRef
	}
	announcementConfig, err := announcement.Load(*cwd, locator)
	if err != nil {
		return err
	}
	if announcementConfig != nil && announcementConfig.Provider != "github" && strings.TrimSpace(*trackerLocator) == "" {
		return fmt.Errorf("%w: provider %q needs --tracker-locator; the planning issue address is a github locator", errUsage, announcementConfig.Provider)
	}
	policy, policyErr := runtimePolicy(stderr)
	if policyErr != nil {
		return policyErr
	}
	*klipspringerBinary = resolveKlipspringer(*klipspringerBinary, provided["klipspringer"], policy.Binaries)
	selection := launchDefaults(launchSelection{openCode: *opencode, blesbok: *blesbok}, provided, policy.Binaries)
	outcome, err := planner.Plan(context.Background(), planner.Options{
		ConfigPath: *configPath, MachinePath: *machinePath, Cwd: *cwd,
		StateRoot: *stateRoot, SassabyRoot: *sassabyRoot, StorageRoot: *storageRoot,
		RegistryRoot: root, RegistryLeaf: planningLeaf, IssueRef: planningIssueRef,
		Announcement: announcementConfig,
		Prompt:       *prompt, Context: contextText, Surface: surface,
		Klipspringer: *klipspringerBinary, OpenCode: selection.openCode, Blesbok: selection.blesbok,
		ProviderID: *provider, Report: *report, ReadyTimeout: *readyTimeout, IdleTimeout: *idleTimeout, MaxDuration: *maxDuration,
		TmpRoot: policy.TmpRoot, ChildEnvironment: policy.Encoded(),
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "run %s\n", outcome.RunDir)
	if outcome.Refusal != nil {
		fmt.Fprintf(stdout, "route refused %s\n", outcome.RefusalPath)
		fmt.Fprintf(stdout, "kind %s rule %s step %s\n", outcome.Refusal.Kind, outcome.Refusal.Rule, outcome.Refusal.Step)
		fmt.Fprintf(stdout, "reason %s\n", outcome.Refusal.Message)
		return fmt.Errorf("%w: %s", errRefused, outcome.Refusal.Message)
	}
	fmt.Fprintf(stdout, "route accepted %s\n", outcome.RoutePath)
	printRoute(stdout, outcome.Route)
	return nil
}

// launchSelection is the set of programs one execution launches, named as the
// flags name them.
type launchSelection struct {
	openCode, blesbok, provider, report string
}

// launchDefaults fills the programs a launch hands to Klipspringer from the
// host's runtime policy. An explicit flag always wins; an absent policy value
// leaves Hartebeest's built-in name in place. This is Hartebeest's selection,
// not its caller's: the process that starts Hartebeest does not name the
// programs Hartebeest's Klipspringer step starts.
func launchDefaults(flags launchSelection, provided map[string]bool, binaries runtimeconfig.Binaries) launchSelection {
	if !provided["opencode"] && binaries.Opencode != "" {
		flags.openCode = binaries.Opencode
	}
	if !provided["blesbok"] && binaries.Blesbok != "" {
		flags.blesbok = binaries.Blesbok
	}
	return flags
}

// resolveKlipspringer applies the host policy to a --klipspringer flag that was
// not given. An explicit flag wins; an absent policy entry keeps the built-in
// name.
func resolveKlipspringer(flag string, provided bool, binaries runtimeconfig.Binaries) string {
	if !provided && strings.TrimSpace(binaries.Klipspringer) != "" {
		return binaries.Klipspringer
	}
	if strings.TrimSpace(flag) != "" {
		return flag
	}
	return "klipspringer"
}

// runDirForReadyFile recovers the Hartebeest run from a step ready path. The
// planning receipt is not usable here: it is written when the plan ends, which
// is exactly when a live plan can no longer be steered. The layout is
// <run>/ready.json for a plan and <run>/steps/<step>/ready.json for a step.
func runDirForReadyFile(readyFile string) (string, error) {
	dir := filepath.Dir(readyFile)
	if _, err := os.Stat(filepath.Join(dir, "launch.json")); err != nil {
		return "", fmt.Errorf("ready file %q has no launch envelope in %s", readyFile, dir)
	}
	if filepath.Base(filepath.Dir(dir)) == "steps" {
		return filepath.Dir(filepath.Dir(dir)), nil
	}
	return dir, nil
}

// stepForReadyFile names the step a ready file belongs to. A plan's ready file
// sits at the run root; its step is the planner's conventional planning-1.
func stepForReadyFile(readyFile string) string {
	dir := filepath.Dir(readyFile)
	if filepath.Base(filepath.Dir(dir)) == "steps" {
		return filepath.Base(dir)
	}
	return "planning-1"
}

// withRecorded overlays the selection the plan recorded on the flags the operator
// did not give. An explicit flag always wins: an operator may be deliberately
// resuming against a replacement runtime, and a resume must be able to say so.
func withRecorded(flags launchSelection, provided map[string]bool, recorded execution.LaunchRecord) launchSelection {
	if !provided["opencode"] && recorded.OpenCode != "" {
		flags.openCode = recorded.OpenCode
	}
	if !provided["blesbok"] && recorded.Blesbok != "" {
		flags.blesbok = recorded.Blesbok
	}
	if !provided["provider-id"] && recorded.ProviderID != "" {
		flags.provider = recorded.ProviderID
	}
	if !provided["report"] && recorded.Report != "" {
		flags.report = recorded.Report
	}
	return flags
}

// runContext is the signal-aware context a run executes under. SIGINT and
// SIGTERM are stops, not aborts: execution returns through its cleanup path and
// the deferred release gives the lease back before the process exits.
func runContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

func runCommand(args []string, stdout, stderr io.Writer, resume bool) error {
	set := flag.NewFlagSet("run", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	routePath := set.String("route", "", "path to the accepted route (run)")
	runDir := set.String("run", "", "path to the run directory (resume)")
	accept := set.String("accept", "", "the operator's acceptance: evidence")
	storageRoot := set.String("storage-root", "", "the fleet storage root (absolute; the fleet uses ~/eland)")
	klipspringerBinary := set.String("klipspringer", "", "the Klipspringer binary")
	opencode := set.String("opencode", "opencode", "the native runtime Klipspringer drives")
	blesbok := set.String("blesbok", "blesbok", "the Blesbok binary Klipspringer starts")
	provider := set.String("provider-id", "blesbok", "the provider Klipspringer selects (blesbok or modelrouter)")
	report := set.String("report", "", "Blesbok's model-validation report (absolute; defaults to the plan's)")

	readyTimeout := set.Duration("ready-timeout", planner.DefaultReadyTimeout, "how long to wait for each launch's ready file")
	idleTimeout := set.Duration("idle-timeout", planner.DefaultIdleTimeout, "how long without a new completed agent turn before the step is abandoned")
	maxDuration := set.Duration("max-duration", 0, "optional total cap for the route attempt (0 = none)")
	toolTimeout := set.Duration("tool-timeout", 0, "optional execution budget for one open tool call (0 = state toolTimeout or 1h default)")
	leaseRetryInterval := set.Duration("lease-retry-interval", execution.DefaultLeaseRetryInterval,
		"how long a blocked lease acquisition waits before retrying (backs off exponentially)")
	leasePendingTimeout := set.Duration("lease-pending-timeout", execution.DefaultLeasePendingTimeout,
		"how long a route may wait for a held lease before the pending wait is marked overdue (waiting continues with its queue ticket preserved; negative disables the marker)")
	decisionFile := set.String("decision-file", "",
		"the authorised decision record that resumes a suspended route or closes it with a non-delivery outcome")
	dependsOn := set.String("depends-on", "",
		"another issue or route this launch waits for (owner/repository#number or an absolute run/route path)")
	wakeWhen := set.String("wake-when", "",
		"the dependency terminal condition: terminal (default) or a completion outcome")
	if err := set.Parse(args); err != nil {
		return errUsage
	}
	if set.NArg() > 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, set.Arg(0))
	}
	if *accept != "evidence" {
		return fmt.Errorf("%w: --accept evidence is required", errUsage)
	}
	if strings.TrimSpace(*storageRoot) != "" && !filepath.IsAbs(*storageRoot) {
		return fmt.Errorf("%w: --storage-root must be an absolute path", errUsage)
	}
	if _, _, err := execution.ValidateDependency(*dependsOn, *wakeWhen); err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	provided := map[string]bool{}
	set.Visit(func(parsed *flag.Flag) { provided[parsed.Name] = true })
	target := *routePath
	if resume {
		if strings.TrimSpace(*runDir) == "" {
			return fmt.Errorf("%w: --run is required", errUsage)
		}
		target = filepath.Join(*runDir, "route.accepted.json")
	}
	if strings.TrimSpace(target) == "" {
		return fmt.Errorf("%w: --route is required", errUsage)
	}
	// Both entry points launch the plan's steps, and the plan recorded the programs
	// it was validated against. A launch that takes whatever the PATH resolves
	// instead can run a different runtime than the plan ever saw — a klipspringer
	// version check that fired on the wrong `opencode` is how this was found.
	recorded, err := execution.RecordedLaunch(filepath.Dir(target))
	if err != nil {
		return err
	}
	policy, policyErr := runtimePolicy(stderr)
	if policyErr != nil {
		return policyErr
	}
	*klipspringerBinary = resolveKlipspringer(*klipspringerBinary, provided["klipspringer"], policy.Binaries)
	selection := withRecorded(launchDefaults(launchSelection{openCode: *opencode, blesbok: *blesbok, provider: *provider, report: *report}, provided, policy.Binaries), provided, recorded)
	*opencode, *blesbok, *provider, *report = selection.openCode, selection.blesbok, selection.provider, selection.report
	options := execution.Options{
		RoutePath: target, AcceptEvidence: true,
		Klipspringer: *klipspringerBinary, OpenCode: *opencode, Blesbok: *blesbok,
		ProviderID: *provider, Report: *report, ReadyTimeout: *readyTimeout, IdleTimeout: *idleTimeout, MaxDuration: *maxDuration,
		RouteMaxDuration:   *maxDuration,
		ToolTimeout:        *toolTimeout,
		LeaseRetryInterval: *leaseRetryInterval, LeasePendingTimeout: *leasePendingTimeout,
		DecisionPath: *decisionFile,
		DependsOn:    *dependsOn, WakeWhen: *wakeWhen,
		StorageRoot: *storageRoot, TmpRoot: policy.TmpRoot, ChildEnvironment: policy.Encoded(),
	}
	// A stop by signal is a normal route stop, not a process abort: execution
	// returns through its cleanup path, and the deferred release gives the lease
	// back before this command exits. SIGKILL cannot run a handler; the lease
	// then survives until its TTL, which Eland reports.
	ctx, stop := runContext()
	defer stop()
	// One relaunch is the fallback for a refusal whose steer never reached a live
	// session. The wait in reply.NextAssistantAnswer keeps the normal race out of
	// this path; a session that is already gone gets one fresh instance, and the
	// second stop stands.
	var outcome *execution.Outcome
	for attempt := 0; ; attempt++ {
		outcome, err = execution.Run(ctx, options)
		if err == nil || attempt > 0 || outcome == nil || !outcome.Retryable {
			break
		}
		fmt.Fprintln(stderr, "the steered turn never arrived; relaunching the step once")
	}
	// A suspended route is archived before this process exits: the archivist
	// collects the unresolved findings and the stop facts, and the artifact is
	// published to the leaf's local archivist.md for Oribi to read.
	if outcome != nil && outcome.Stopped != "" && outcome.Terminal == "" {
		// The stop is announced before the archivist runs: a board should not wait
		// on an archivist to learn the route halted.
		execution.AnnounceEnd(options, outcome, nil)
		archiveCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		if archiveErr := execution.ArchiveStop(archiveCtx, options, outcome); archiveErr != nil {
			fmt.Fprintf(stderr, "archivist: %v\n", archiveErr)
		}
		cancel()
	}
	// An abandoned route is also an ending: announce it after the archivist, so the
	// closeout exists before a board is told the issue is no longer handled.
	execution.AnnounceEnd(options, outcome, nil)
	if outcome != nil {
		if publishErr := execution.PublishArchive(outcome.RunDir); publishErr != nil {
			fmt.Fprintf(stderr, "archivist log: %v\n", publishErr)
		}
	}
	if outcome != nil {
		fmt.Fprintf(stdout, "run %s\n", outcome.RunDir)
		for _, step := range outcome.Steps {
			fmt.Fprintf(stdout, "%s %s [%s] %s", step.Status, step.StepID, step.State, step.Agent)
			if step.To != "" {
				fmt.Fprintf(stdout, " -> %s", step.To)
			}
			fmt.Fprintln(stdout)
		}
		if outcome.Terminal != "" {
			fmt.Fprintf(stdout, "terminal %s\n", outcome.Terminal)
		}
		fmt.Fprintf(stdout, "journal %s\n", outcome.JournalPath)
		if outcome.Stopped != "" {
			fmt.Fprintf(stdout, "stopped %s\n", outcome.Stopped)
		}
	}
	return err
}

// archiveCommand publishes the newest archive artifact of an existing run to the
// leaf's local archivist report. It is the backfill path for runs that stopped
// before the archivist-on-stop rule existed.
func archiveCommand(args []string, stdout, stderr io.Writer) error {
	set := flag.NewFlagSet("archive", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	runDir := set.String("run", "", "path to the run directory")
	stop := set.Bool("stop", false, "archive a stopped run before it is parked; requires the launch flags or the recorded launch")
	storageRoot := set.String("storage-root", "", "the fleet storage root (absolute; the fleet uses ~/eland)")
	klipspringerBinary := set.String("klipspringer", "", "the Klipspringer binary")
	opencode := set.String("opencode", "opencode", "the native runtime Klipspringer drives")
	blesbok := set.String("blesbok", "blesbok", "the Blesbok binary Klipspringer starts")
	provider := set.String("provider-id", "blesbok", "the provider Klipspringer selects (blesbok or modelrouter)")
	report := set.String("report", "", "Blesbok's model-validation report (absolute; defaults to the plan's)")
	readyTimeout := set.Duration("ready-timeout", planner.DefaultReadyTimeout, "how long to wait for the archive launch's ready file")
	idleTimeout := set.Duration("idle-timeout", planner.DefaultIdleTimeout, "how long without a new completed archivist turn")
	if err := set.Parse(args); err != nil {
		return errUsage
	}
	if set.NArg() > 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, set.Arg(0))
	}
	if strings.TrimSpace(*runDir) == "" {
		return fmt.Errorf("%w: --run is required", errUsage)
	}
	absolute, err := filepath.Abs(*runDir)
	if err != nil {
		return err
	}
	if !*stop {
		if err := execution.PublishArchive(absolute); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "archive published %s\n", absolute)
		return nil
	}
	if strings.TrimSpace(*storageRoot) != "" && !filepath.IsAbs(*storageRoot) {
		return fmt.Errorf("%w: --storage-root must be an absolute path", errUsage)
	}
	provided := map[string]bool{}
	set.Visit(func(parsed *flag.Flag) { provided[parsed.Name] = true })
	recorded, err := execution.RecordedLaunch(absolute)
	if err != nil {
		return err
	}
	policy, policyErr := runtimePolicy(stderr)
	if policyErr != nil {
		return policyErr
	}
	*klipspringerBinary = resolveKlipspringer(*klipspringerBinary, provided["klipspringer"], policy.Binaries)
	selection := withRecorded(launchDefaults(launchSelection{openCode: *opencode, blesbok: *blesbok, provider: *provider, report: *report}, provided, policy.Binaries), provided, recorded)
	options := execution.Options{
		RoutePath: filepath.Join(absolute, "route.accepted.json"), AcceptEvidence: true,
		Klipspringer: *klipspringerBinary, OpenCode: selection.openCode, Blesbok: selection.blesbok,
		ProviderID: selection.provider, Report: selection.report,
		ReadyTimeout: *readyTimeout, IdleTimeout: *idleTimeout, StorageRoot: *storageRoot,
		TmpRoot: policy.TmpRoot, ChildEnvironment: policy.Encoded(),
	}
	if err := execution.ArchiveStoppedRun(context.Background(), options, absolute); err != nil {
		return err
	}
	if err := execution.PublishArchive(absolute); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "archive published %s\n", absolute)
	return nil
}

// runtimePolicy loads the operator's local runtime policy. HARTEBEEST_RUNTIME_CONFIG
// names an alternate file; the default is ~/.config/hartebeest/runtime.json. A
// missing file is an empty policy.
func runtimePolicy(stderr io.Writer) (runtimeconfig.Config, error) {
	path, legacy := runtimeconfig.ResolvePath(strings.TrimSpace(os.Getenv("HARTEBEEST_RUNTIME_CONFIG")))
	if legacy {
		fmt.Fprintf(stderr, "hartebeest: warning: %s is deprecated; move it to %s\n", path, runtimeconfig.DefaultPath())
	}
	return runtimeconfig.Load(path)
}

// envCommand prints the effective child environment one step's recorded
// run-config resolves to. It launches nothing; Klipspringer's own env command
// is the single implementation of the merge.
func envCommand(args []string, stdout, stderr io.Writer) error {
	set := flag.NewFlagSet("env", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	runDir := set.String("run", "", "path to the run directory")
	step := set.String("step", "", "step id")
	klipspringer := set.String("klipspringer", "", "the Klipspringer binary")
	if err := set.Parse(args); err != nil {
		return errUsage
	}
	if strings.TrimSpace(*runDir) == "" || strings.TrimSpace(*step) == "" {
		return fmt.Errorf("%w: env requires --run and --step", errUsage)
	}
	provided := map[string]bool{}
	set.Visit(func(parsed *flag.Flag) { provided[parsed.Name] = true })
	policy, policyErr := runtimePolicy(stderr)
	if policyErr != nil {
		return policyErr
	}
	binary := resolveKlipspringer(*klipspringer, provided["klipspringer"], policy.Binaries)
	envelope := filepath.Join(*runDir, "steps", *step, "launch.json")
	if _, err := os.Stat(envelope); err != nil {
		return fmt.Errorf("env: no launch envelope for step %q: %w", *step, err)
	}
	command := exec.Command(binary, "env", "--run-config", envelope)
	command.Stdout = stdout
	command.Stderr = stderr
	return command.Run()
}

func statusCommand(args []string, stdout, stderr io.Writer) error {
	set := flag.NewFlagSet("status", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	runDir := set.String("run", "", "path to the run directory")
	readyFile := set.String("ready-file", "", "the live step ready file to report")
	storageRoot := set.String("storage-root", "", "the fleet storage root (absolute; the fleet uses ~/eland)")
	klipspringerBinary := set.String("klipspringer", "", "the Klipspringer binary for --ready-file status")
	asJSON := set.Bool("json", false, "print the status document as JSON")
	if err := set.Parse(args); err != nil {
		return errUsage
	}
	if set.NArg() > 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, set.Arg(0))
	}
	if (strings.TrimSpace(*runDir) == "") == (strings.TrimSpace(*readyFile) == "") {
		return fmt.Errorf("%w: status takes exactly one of --run or --ready-file", errUsage)
	}
	if strings.TrimSpace(*readyFile) != "" {
		if !filepath.IsAbs(*readyFile) || filepath.Clean(*readyFile) != *readyFile {
			return fmt.Errorf("%w: --ready-file must be a clean absolute path", errUsage)
		}
		derived, err := runDirForReadyFile(*readyFile)
		if err != nil {
			return err
		}
		provided := map[string]bool{}
		set.Visit(func(parsed *flag.Flag) { provided[parsed.Name] = true })
		policy, policyErr := runtimePolicy(stderr)
		if policyErr != nil {
			return policyErr
		}
		report, err := execution.InstanceStatus(context.Background(), execution.InstanceStatusOptions{
			RunDir: derived, ReadyFile: *readyFile, StepID: stepForReadyFile(*readyFile),
			Klipspringer: resolveKlipspringer(*klipspringerBinary, provided["klipspringer"], policy.Binaries),
		})
		if err != nil {
			return err
		}
		if *asJSON {
			return json.NewEncoder(stdout).Encode(report)
		}
		fmt.Fprintf(stdout, "instance %s step %s\n", report.ReadyFile, report.StepID)
		if report.State != "" {
			fmt.Fprintf(stdout, "route %s agent=%s outcome=%s\n", report.State, report.Agent, report.Outcome)
		}
		if report.Klipspringer != nil {
			status := report.Klipspringer
			fmt.Fprintf(stdout, "klipspringer pid %d alive=%t paused=%t\n", status.PID, status.Alive, status.Paused)
			for _, name := range sortedKeys(status.Processes) {
				process := status.Processes[name]
				fmt.Fprintf(stdout, "process %s pid=%d alive=%t\n", name, process.PID, process.Alive)
			}
			if len(status.Agent) > 0 {
				fmt.Fprintf(stdout, "agent %s\n", string(status.Agent))
			}
			if status.AgentError != "" {
				fmt.Fprintf(stdout, "agent error: %s\n", status.AgentError)
			}
		} else if report.KlipspringerError != "" {
			fmt.Fprintf(stdout, "klipspringer error: %s\n", report.KlipspringerError)
		}
		return nil
	}
	if strings.TrimSpace(*storageRoot) != "" && !filepath.IsAbs(*storageRoot) {
		return fmt.Errorf("%w: --storage-root must be an absolute path", errUsage)
	}
	report, err := execution.Status(*runDir, *storageRoot)
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(stdout).Encode(report)
	}
	fmt.Fprintf(stdout, "run %s states %d entry %s\n", report.RunID, len(report.Route.Steps), report.Route.Entry)
	if report.IssueDir != "" {
		fmt.Fprintf(stdout, "storage %s\n", report.IssueDir)
	}
	seen := map[string]int{}
	for _, entry := range report.Entries {
		if entry.Outcome != "routed" {
			seen[entry.State]++
		}
		switch entry.Outcome {
		case "completed":
			fmt.Fprintf(stdout, "  %s [%s] %s completed evidence=%d\n", entry.StepID, entry.State, entry.Agent, len(entry.Evidence))
		case "routed":
			fmt.Fprintf(stdout, "  %s -> %s (%s)\n", entry.FromState, entry.ToState, entry.Reason)
		default:
			fmt.Fprintf(stdout, "  %s [%s] %s %s %s\n", entry.StepID, entry.State, entry.Agent, entry.Outcome, entry.Reason)
		}
	}
	for _, name := range report.Route.States() {
		if seen[name] == 0 {
			fmt.Fprintf(stdout, "  [%s] %s pending\n", name, report.Route.Steps[name].Agent)
		}
	}
	if report.State != nil {
		fmt.Fprintf(stdout, "state %d %s -> %s %s terminal=%t\n",
			report.State.Seq, report.State.From, report.State.To, report.State.Outcome, report.State.Terminal)
	}
	switch {
	case report.LeaseError != "":
		fmt.Fprintf(stdout, "lease unreadable: %s\n", report.LeaseError)
	case report.Lease == nil:
		fmt.Fprintf(stdout, "lease not recorded\n")
	default:
		record := report.Lease
		fmt.Fprintf(stdout, "lease %s", record.State)
		if record.LeaseID != "" {
			fmt.Fprintf(stdout, " id=%s", record.LeaseID)
		}
		if len(record.Keys) > 0 {
			fmt.Fprintf(stdout, " keys=%s", strings.Join(record.Keys, ","))
		}
		if record.ExpiresAt != "" {
			fmt.Fprintf(stdout, " expires=%s", record.ExpiresAt)
		}
		if record.Pending != nil {
			fmt.Fprintf(stdout, " attempt=%d", record.Pending.Attempt)
			if record.Pending.Deadline != "" {
				fmt.Fprintf(stdout, " deadline=%s", record.Pending.Deadline)
			}
		}
		fmt.Fprintln(stdout)
	}
	return nil
}

// printRoute renders the graph a route describes: its states, and the edges
// among them. Which edge fires is decided at run time, not here.
func printRoute(stdout io.Writer, r *route.Route) {
	fmt.Fprintf(stdout, "states %d entry %s terminal %s\n", len(r.Steps), r.Entry, strings.Join(r.Terminal, ","))
	for _, name := range r.States() {
		step := r.Steps[name]
		fmt.Fprintf(stdout, "  %s %s\n", name, step.Agent)
		for _, edge := range r.Edges {
			if strings.HasPrefix(edge, name+"->") {
				fmt.Fprintf(stdout, "    -> %s\n", strings.TrimPrefix(edge, name+"->"))
			}
		}
	}
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// forgiveCommand stops charging a state for a stop the harness caused.
//
// The budget counts completions and work stops. When a stop turns out to have been
// the harness's own defect — a router reading a field the prompt never named, a
// parser refusing a well-formed reply — the run should not abandon good work for
// it. The stop stays in the journal and the exoneration is appended, so the
// history is corrected by addition rather than rewritten.
func forgiveCommand(args []string, stdout, stderr io.Writer) error {
	set := flag.NewFlagSet("forgive", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	runDir := set.String("run", "", "the run to correct")
	step := set.String("step", "", "the stopped step to exonerate")
	reason := set.String("reason", "", "why the stop was the harness's fault")
	if err := set.Parse(args); err != nil {
		return errUsage
	}
	if set.NArg() > 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, set.Arg(0))
	}
	state, err := execution.Forgive(context.Background(), execution.ForgiveOptions{
		RunDir: *runDir, StepID: *step, Reason: *reason,
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "exonerated %s in state %s\n", *step, state)
	return nil
}

// repinCommand re-records a run's frozen inputs after an authorised change.
//
// A run refuses to resume against an input that moved since it was planned, which is
// right. An operator changing a machine's bounds deliberately is the other case, and
// without this the run could only be abandoned for having been judged.
func repinCommand(args []string, stdout, stderr io.Writer) error {
	set := flag.NewFlagSet("repin", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	runDir := set.String("run", "", "the run to re-record")
	reason := set.String("reason", "", "why the input changed")
	if err := set.Parse(args); err != nil {
		return errUsage
	}
	if set.NArg() > 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, set.Arg(0))
	}
	changed, err := execution.Repin(context.Background(), execution.RepinOptions{RunDir: *runDir, Reason: *reason})
	if err != nil {
		return err
	}
	if len(changed) == 0 {
		fmt.Fprintln(stdout, "nothing has changed")
		return nil
	}
	for _, line := range changed {
		fmt.Fprintf(stdout, "re-recorded %s\n", line)
	}
	return nil
}

// resolutionError carries the resolver's contract exit code, so a caller can
// branch on "no edge" (3) and "ambiguous" (4) without reading prose.
type resolutionError struct {
	code int
	text string
}

func (e resolutionError) Error() string { return e.text }
func (e resolutionError) ExitCode() int { return e.code }

// evidenceFlags collects repeated NAME=PATH evidence items.
type evidenceFlags []router.Evidence

func (f *evidenceFlags) String() string {
	parts := make([]string, 0, len(*f))
	for _, item := range *f {
		parts = append(parts, item.Name+"="+item.Path)
	}
	return strings.Join(parts, ",")
}

func (f *evidenceFlags) Set(value string) error {
	name, path, found := strings.Cut(value, "=")
	if !found || strings.TrimSpace(name) == "" || strings.TrimSpace(path) == "" {
		return fmt.Errorf("evidence %q is not NAME=PATH", value)
	}
	*f = append(*f, router.Evidence{Name: strings.TrimSpace(name), Path: strings.TrimSpace(path)})
	return nil
}

// machineResolveCommand decides a state's edge for one evidence set through the
// router the runner uses, so a machine can be asserted outside a live route.
func machineResolveCommand(args []string, stdout, stderr io.Writer) error {
	set := flag.NewFlagSet("machine resolve", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprint(stderr, usage) }
	path := set.String("machine", "", "path to the machine document")
	state := set.String("state", "", "the state whose edges are resolved")
	explain := set.Bool("explain", false, "print every edge with the reason it did or did not match")
	var evidence evidenceFlags
	set.Var(&evidence, "evidence", "NAME=PATH of one evidence document (repeatable)")
	dir := set.String("evidence-dir", "", "directory of <name>.json evidence documents")
	if err := set.Parse(args); err != nil {
		return errUsage
	}
	if strings.TrimSpace(*path) == "" || strings.TrimSpace(*state) == "" {
		return fmt.Errorf("%w: machine resolve needs --machine and --state", errUsage)
	}
	m, err := machine.Load(*path)
	if err != nil {
		return err
	}
	if strings.TrimSpace(*dir) != "" {
		entries, err := os.ReadDir(*dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			name := strings.TrimSuffix(entry.Name(), ".json")
			evidence = append(evidence, router.Evidence{Name: name, Path: filepath.Join(*dir, entry.Name())})
		}
	}
	results, err := router.Evaluate(router.Input{Machine: m, From: strings.TrimSpace(*state), History: evidence})
	if err != nil {
		return err
	}
	satisfied := make([]string, 0, len(results))
	for _, result := range results {
		if result.Satisfied {
			satisfied = append(satisfied, result.To)
		}
		if *explain || result.Satisfied {
			mark := "unmet"
			if result.Satisfied {
				mark = "satisfied"
			}
			fmt.Fprintf(stdout, "%s -> %s: %s\n", mark, result.To, result.Reason)
		}
	}
	switch len(satisfied) {
	case 1:
		return nil
	case 0:
		return resolutionError{code: 3, text: fmt.Sprintf("no edge out of %q is satisfied for %d evidence item(s)", *state, len(evidence))}
	default:
		return resolutionError{code: 4, text: fmt.Sprintf("%d edges out of %q are satisfied at once (%s); the machine is ambiguous", len(satisfied), *state, strings.Join(satisfied, ", "))}
	}
}
