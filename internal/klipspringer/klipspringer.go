// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package klipspringer is the Klipspringer CLI contract: the versioned launch
// envelope, the argv Hartebeest supplies, and the ready file it reads back.
//
// Klipspringer is consumed as a program, never as an imported library (D6): its
// internal packages are not importable, and a versioned CLI boundary keeps
// Hartebeest usable against a released binary.
package klipspringer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ErrLaunch classifies every launch refusal.
var ErrLaunch = errors.New("klipspringer launch refused")

// processIdentity is a Linux process identity (PID, start ticks, boot id) that
// survives PID reuse. Signals are sent only while the live process still matches
// the identity this session recorded.
type processIdentity struct {
	PID   int
	Ticks uint64
	Boot  string
}

func readProcessIdentity(pid int) (processIdentity, error) {
	if pid <= 0 {
		return processIdentity{}, fmt.Errorf("%w: pid %d is not a process", ErrLaunch, pid)
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return processIdentity{}, fmt.Errorf("%w: read process %d: %v", ErrLaunch, pid, err)
	}
	text := string(data)
	end := strings.LastIndexByte(text, ')')
	if end < 0 {
		return processIdentity{}, fmt.Errorf("%w: malformed stat for %d", ErrLaunch, pid)
	}
	fields := strings.Fields(text[end+1:])
	if len(fields) < 20 {
		return processIdentity{}, fmt.Errorf("%w: short stat for %d", ErrLaunch, pid)
	}
	ticks, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return processIdentity{}, fmt.Errorf("%w: non-numeric start ticks for %d", ErrLaunch, pid)
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil || strings.TrimSpace(string(boot)) == "" {
		return processIdentity{}, fmt.Errorf("%w: read boot id: %v", ErrLaunch, err)
	}
	return processIdentity{PID: pid, Ticks: ticks, Boot: strings.TrimSpace(string(boot))}, nil
}

func (p processIdentity) alive() bool {
	if p.PID <= 0 || p.Ticks == 0 || p.Boot == "" {
		return false
	}
	current, err := readProcessIdentity(p.PID)
	if err != nil || current.Ticks != p.Ticks || current.Boot != p.Boot {
		return false
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", p.PID))
	if err != nil {
		return false
	}
	text := string(data)
	end := strings.LastIndexByte(text, ')')
	if end < 0 || end+2 >= len(text) {
		return false
	}
	switch text[end+2] {
	case 'Z', 'X', 'x':
		return false
	}
	return true
}

func identityFromTicks(pid int, raw, boot string) processIdentity {
	ticks, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
	if err != nil || ticks == 0 || pid <= 0 {
		return processIdentity{}
	}
	if strings.TrimSpace(boot) == "" {
		if data, err := os.ReadFile("/proc/sys/kernel/random/boot_id"); err == nil {
			boot = strings.TrimSpace(string(data))
		}
	}
	return processIdentity{PID: pid, Ticks: ticks, Boot: strings.TrimSpace(boot)}
}

func (r Ready) supervisorIdentity() processIdentity {
	if len(r.Supervisor) > 0 {
		var block struct {
			PID            int    `json:"pid"`
			TicksSinceBoot string `json:"ticksSinceBoot"`
			BootID         string `json:"bootId"`
		}
		if json.Unmarshal(r.Supervisor, &block) == nil {
			if id := identityFromTicks(block.PID, block.TicksSinceBoot, block.BootID); id.PID > 0 {
				return id
			}
		}
	}
	return processIdentity{}
}

func (r Ready) gatewayIdentity() processIdentity {
	boot := r.supervisorIdentity().Boot
	return identityFromTicks(r.Gateway.PID, r.Gateway.StartTicks, boot)
}

func (r Ready) openCodeIdentity() processIdentity {
	boot := r.OpenCode.BootID
	if strings.TrimSpace(boot) == "" {
		boot = r.supervisorIdentity().Boot
	}
	return identityFromTicks(r.OpenCode.PID, r.OpenCode.TicksSinceBoot, boot)
}

// EnvelopeVersion is the only run-configuration version Hartebeest writes.
const EnvelopeVersion = 1

// DefaultReadyTimeout bounds startup; Klipspringer writes the ready file after
// its gateway, collector and session exist.
// A step's startup is the gateway, the runtime, the base catalog and the
// session; under load that is a minute or more, and a bound shorter than the
// work it measures turns a slow start into a launch failure.
const DefaultReadyTimeout = 120 * time.Second

// Options is one launch. Every path is absolute: the envelope is read from the
// run directory, so a relative path would resolve against the wrong directory.
type Options struct {
	Binary           string
	ConfigPath       string
	InstructionsPath string
	StateRoot        string
	SassabyRoot      string
	ProjectDirectory string
	ReadyFile        string
	PromptFile       string
	Report           string
	OpenCode         string
	Blesbok          string
	ProviderID       string
	RegistryLeaf     string
	// StorageRoot is the storage-v2 root. When it is set, the envelope also
	// carries state-dir and log-dir: Klipspringer writes supervision.json to
	// state-dir and its tool telemetry to log-dir. When it is empty the envelope
	// keeps the legacy shape, so an old Klipspringer can still consume it.
	StorageRoot string
	// StateDir is the issue's durable state directory.
	StateDir string
	// LogDir is the run's telemetry directory.
	LogDir string
	// IssueRef is the canonical issue every per-agent row names, in
	// `owner/repository#number` form. The owner exists only in the selection, so
	// the leaf alone cannot supply it.
	IssueRef string
	// Step is the route step this instance serves, in the same `<state>-<visit>`
	// form the execution journal records. It is part of the agent-log identity,
	// so a registry leaf without it is refused.
	Step string
	// AgentObserver marks an instance that observes a step rather than executing
	// it. It claims an observer slot on the same leaf, so it can log beside the
	// live worker instead of replacing or being refused by it.
	AgentObserver bool
	LogPath       string
	Env           []string
	// Unset removes inherited names before Env and ChildEnvironment are applied.
	Unset        []string
	ReadyTimeout time.Duration
	// TmpRoot is the filesystem the child's per-run scratch directory is
	// created on. Empty keeps Klipspringer's /dev/shm default.
	TmpRoot string
	// ChildEnvironment is the ordered NAME=mode:value set the child receives
	// after Klipspringer's own environment is built.
	ChildEnvironment []string
	// MCPWorktreePath is the declaration of the MCP servers this step requires:
	// the servers the route named, with the build and launch specification from
	// the configuration. Klipspringer builds each at the worktree's head and
	// starts it for the session. Empty starts none.
	MCPWorktreePath string
	// MCPAllowlistPath is the selected role's per-step MCP allowlist document.
	// It is derived from the frozen authored configuration (never from the
	// gateway-safe projection) so Klipspringer grants only the tools the role
	// may call on the servers this step declares.
	MCPAllowlistPath string
}

// Envelope is the closed versioned document `klipspringer run --run-config`
// accepts: version, options and opaque parameters.
type Envelope struct {
	Version    int            `json:"version"`
	Options    map[string]any `json:"options"`
	Parameters map[string]any `json:"parameters"`
}

// Encode validates one launch and returns the envelope bytes.
func Encode(options Options) ([]byte, error) {
	for name, path := range map[string]string{
		"config":           options.ConfigPath,
		"instructions":     options.InstructionsPath,
		"state-root":       options.StateRoot,
		"sassaby-root":     options.SassabyRoot,
		"projectDirectory": options.ProjectDirectory,
		"ready-file":       options.ReadyFile,
	} {
		if !filepath.IsAbs(path) {
			return nil, fmt.Errorf("%w: %s must be an absolute path: %q", ErrLaunch, name, path)
		}
	}
	for name, path := range map[string]string{
		"storage-root": options.StorageRoot,
		"state-dir":    options.StateDir,
		"log-dir":      options.LogDir,
	} {
		if path != "" && !filepath.IsAbs(path) {
			return nil, fmt.Errorf("%w: %s must be an absolute path: %q", ErrLaunch, name, path)
		}
	}
	if options.StorageRoot != "" && options.StateDir == "" {
		return nil, fmt.Errorf("%w: a storage root needs the issue state directory", ErrLaunch)
	}
	if strings.TrimSpace(options.Binary) == "" {
		return nil, fmt.Errorf("%w: a Klipspringer binary is required", ErrLaunch)
	}
	provider := options.ProviderID
	if provider == "" {
		provider = "blesbok"
	}
	if provider != "blesbok" && provider != "modelrouter" {
		return nil, fmt.Errorf("%w: provider-id must be blesbok or modelrouter", ErrLaunch)
	}
	values := map[string]any{
		"config":           options.ConfigPath,
		"instructions":     options.InstructionsPath,
		"state-root":       options.StateRoot,
		"sassaby-root":     options.SassabyRoot,
		"projectDirectory": options.ProjectDirectory,
		"ready-file":       options.ReadyFile,
		"opencode":         defaultName(options.OpenCode, "opencode"),
		"blesbok":          defaultName(options.Blesbok, "blesbok"),
		"provider-id":      provider,
		// A run whose launcher exits must tear down its owned tree and release
		// its gateway claim instead of surviving as an orphan that keeps
		// renewing the issue-scoped lock.
		"parent-pid": os.Getpid(),
	}
	if options.StorageRoot != "" {
		values["storage-root"] = options.StorageRoot
		values["state-dir"] = options.StateDir
		if options.LogDir != "" {
			values["log-dir"] = options.LogDir
		}
	}
	if options.PromptFile != "" {
		if !filepath.IsAbs(options.PromptFile) {
			return nil, fmt.Errorf("%w: prompt-file must be an absolute path", ErrLaunch)
		}
		values["prompt-file"] = options.PromptFile
	}
	if options.AgentObserver && options.RegistryLeaf == "" {
		return nil, fmt.Errorf("%w: an observer needs a registry leaf to publish into", ErrLaunch)
	}
	if options.RegistryLeaf != "" {
		if !filepath.IsAbs(options.RegistryLeaf) {
			return nil, fmt.Errorf("%w: registry-leaf must be an absolute path", ErrLaunch)
		}
		// The leaf is the agent log's address; the canonical issue and the step are
		// its identity. A leaf without either is refused by Klipspringer at
		// initialization, so it is refused here before any process exists.
		if strings.TrimSpace(options.IssueRef) == "" {
			return nil, fmt.Errorf("%w: a registry leaf needs the canonical issue every row names", ErrLaunch)
		}
		if strings.TrimSpace(options.Step) == "" {
			return nil, fmt.Errorf("%w: a registry leaf needs the step the instance serves", ErrLaunch)
		}
		values["registry-leaf"] = options.RegistryLeaf
		values["issue-ref"] = options.IssueRef
		values["step"] = options.Step
		if options.AgentObserver {
			values["agent-observer"] = true
		}
	}
	if options.Report != "" {
		if !filepath.IsAbs(options.Report) {
			return nil, fmt.Errorf("%w: report must be an absolute path", ErrLaunch)
		}
		values["report"] = options.Report
	}
	if options.MCPWorktreePath != "" {
		if !filepath.IsAbs(options.MCPWorktreePath) {
			return nil, fmt.Errorf("%w: mcp-worktree must be an absolute path", ErrLaunch)
		}
		values["mcp-worktree"] = options.MCPWorktreePath
	}
	if options.MCPAllowlistPath != "" {
		if !filepath.IsAbs(options.MCPAllowlistPath) {
			return nil, fmt.Errorf("%w: mcp-allowlist must be an absolute path", ErrLaunch)
		}
		values["mcp-allowlist"] = options.MCPAllowlistPath
	}
	if options.TmpRoot != "" {
		if !filepath.IsAbs(options.TmpRoot) {
			return nil, fmt.Errorf("%w: tmpdir-root must be an absolute path", ErrLaunch)
		}
		values["tmpdir-root"] = options.TmpRoot
	}
	if len(options.ChildEnvironment) > 0 {
		values["child-environment"] = append([]string(nil), options.ChildEnvironment...)
	}
	encoded, err := json.Marshal(Envelope{Version: EnvelopeVersion, Options: values, Parameters: map[string]any{}})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrLaunch, err)
	}
	// The last moment before the child is told what to do: check the document
	// against the contract the child enforces, rather than relying on the child
	// to refuse it after a process has started.
	if err := validateEnvelope(encoded); err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}

func defaultName(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

// Ready is the attested launch identity Klipspringer writes once the session
// exists. Only fields Hartebeest consumes are decoded; the contract may add
// more without breaking this reader.
type Ready struct {
	URL           string          `json:"url"`
	SessionID     string          `json:"sessionID"`
	RunDir        string          `json:"runDir"`
	Configuration json.RawMessage `json:"configuration"`
	PID           int             `json:"pid"`
	Supervisor    json.RawMessage `json:"supervisor"`
	// SupervisorIdentity is the parsed supervisor process identity from the
	// ready file's `supervisor` block; it survives PID reuse.
	SupervisorIdentity processIdentity `json:"-"`
	// Gateway and OpenCode are the child processes the instance owns. They are
	// recorded so a refusal can terminate them: the graceful path stops the
	// Klipspringer process, and these survive it.
	Gateway struct {
		PID int `json:"pid"`
		// StartTicks is the kernel start time reported by the gateway's own
		// ready file; it identifies the concrete process with PID.
		StartTicks string `json:"start_ticks"`
		// TraceDir is where the gateway records its own journal. The reply reader
		// reads its tail as transport liveness: the session snapshot cannot see a
		// turn in flight, and a frame can.
		TraceDir string `json:"trace_dir"`
	} `json:"gateway"`
	OpenCode struct {
		PID            int    `json:"pid"`
		TicksSinceBoot string `json:"ticksSinceBoot"`
		BootID         string `json:"bootId"`
	} `json:"opencode"`

	Raw []byte `json:"-"`
}

// ParseReady validates one ready file. A ready file that does not name a usable
// session is a launch failure, never an empty success.
func ParseReady(data []byte) (Ready, error) {
	if len(data) == 0 {
		return Ready{}, fmt.Errorf("%w: ready file is empty", ErrLaunch)
	}
	var ready Ready
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	if err := decoder.Decode(&ready); err != nil {
		return Ready{}, fmt.Errorf("%w: ready file: %v", ErrLaunch, err)
	}
	parsed, err := url.Parse(ready.URL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return Ready{}, fmt.Errorf("%w: ready file names no usable endpoint: %q", ErrLaunch, ready.URL)
	}
	if ready.SessionID == "" || len(ready.SessionID) > 512 || strings.ContainsAny(ready.SessionID, " \t\r\n/") {
		return Ready{}, fmt.Errorf("%w: ready file names no usable session", ErrLaunch)
	}
	if !filepath.IsAbs(ready.RunDir) || filepath.Clean(ready.RunDir) != ready.RunDir {
		return Ready{}, fmt.Errorf("%w: ready file names no absolute run directory: %q", ErrLaunch, ready.RunDir)
	}
	ready.SupervisorIdentity = ready.supervisorIdentity()
	ready.Raw = append([]byte(nil), data...)
	return ready, nil
}

// Session is one live Klipspringer run.
type Session struct {
	URL       string
	SessionID string
	Password  string
	Ready     Ready
	PID       int

	identity processIdentity
	command  *exec.Cmd
	done     chan error
	log      io.Closer
}

// Launch starts `klipspringer run --run-config <envelope>` and waits for the
// ready file. On any failure the child is stopped before the error returns.
func Launch(ctx context.Context, options Options, envelopePath string) (*Session, error) {
	if !filepath.IsAbs(envelopePath) {
		return nil, fmt.Errorf("%w: envelope path must be absolute", ErrLaunch)
	}
	binary := options.Binary
	if strings.ContainsRune(binary, filepath.Separator) {
		if info, err := os.Stat(binary); err != nil || info.Mode()&0111 == 0 {
			return nil, fmt.Errorf("%w: %s is not an executable file", ErrLaunch, binary)
		}
	} else if resolved, err := exec.LookPath(binary); err == nil {
		binary = resolved
	} else {
		return nil, fmt.Errorf("%w: %s is not on PATH", ErrLaunch, binary)
	}
	if err := os.Remove(options.ReadyFile); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("%w: clear stale ready file: %v", ErrLaunch, err)
	}
	command := exec.Command(binary, "run", "--run-config", envelopePath)
	base := os.Environ()
	if len(options.Unset) > 0 {
		unset := make(map[string]bool, len(options.Unset))
		for _, name := range options.Unset {
			unset[name] = true
		}
		filtered := base[:0]
		for _, entry := range base {
			name, _, _ := strings.Cut(entry, "=")
			if !unset[name] {
				filtered = append(filtered, entry)
			}
		}
		base = filtered
	}
	command.Env = mergeEnvironment(base, options.Env)
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var log io.WriteCloser
	// The child's stderr is kept in a bounded tail as well as written to the log,
	// so a refusal can say what the child said instead of only its exit status.
	// The operator's ruling on process.go is exactly this: a failure reports the
	// child's captured stderr and exit status before teardown. Without it a launch
	// refusal is one line — "exited before ready: exit status 1" — and the cause
	// takes strace and by-hand runs to find (it did, twice, on 2026-12-14).
	stderrTail := &tailBuffer{limit: 4096}
	if options.LogPath != "" {
		file, err := os.OpenFile(options.LogPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
		if err != nil {
			return nil, fmt.Errorf("%w: launch log: %v", ErrLaunch, err)
		}
		log = file
		command.Stdout = file
		command.Stderr = io.MultiWriter(file, stderrTail)
	} else {
		command.Stdout = io.Discard
		command.Stderr = stderrTail
	}
	if err := command.Start(); err != nil {
		if log != nil {
			log.Close()
		}
		return nil, fmt.Errorf("%w: %v", ErrLaunch, err)
	}
	identity, identityErr := readProcessIdentity(command.Process.Pid)
	if identityErr != nil {
		_ = command.Process.Kill()
		_, _ = command.Process.Wait()
		if log != nil {
			log.Close()
		}
		return nil, identityErr
	}
	session := &Session{Ready: Ready{}, PID: command.Process.Pid, identity: identity, command: command, done: make(chan error, 1), log: log}
	go func() { session.done <- command.Wait() }()
	stop := func(cause error) (*Session, error) {
		session.stop(5 * time.Second)
		return nil, cause
	}
	// whatRan names the command and the log for a refusal: #8437 AC2 asks the
	// report to say which child failed and where its full output went, so the next
	// reader does not have to reconstruct either.
	whatRan := func() string {
		named := fmt.Sprintf(": command: %s run --run-config %s", binary, envelopePath)
		if options.LogPath != "" {
			named += fmt.Sprintf(", log: %s", options.LogPath)
		}
		return named
	}
	timeout := options.ReadyTimeout
	if timeout <= 0 {
		timeout = DefaultReadyTimeout
	}
	deadline := time.Now().Add(timeout)
	for {
		if data, err := os.ReadFile(options.ReadyFile); err == nil && len(data) > 0 {
			ready, err := ParseReady(data)
			if err != nil {
				return stop(err)
			}
			session.URL, session.SessionID, session.Ready = ready.URL, ready.SessionID, ready
			return session, nil
		}
		select {
		case err := <-session.done:
			session.done <- err // keep the result observable to stop()
			session.stop(0)
			if err == nil {
				return nil, fmt.Errorf("%w: klipspringer exited before it wrote a ready file%s%s", ErrLaunch, whatRan(), stderrTail.suffix())
			}
			return nil, fmt.Errorf("%w: klipspringer exited before ready: %v%s%s", ErrLaunch, err, whatRan(), stderrTail.suffix())
		case <-ctx.Done():
			return stop(ctx.Err())
		default:
		}
		if time.Now().After(deadline) {
			return stop(fmt.Errorf("%w: no ready file within %s%s%s", ErrLaunch, timeout, whatRan(), stderrTail.suffix()))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Stop ends the session and every child it owns. A process that ignores TERM
// for the whole timeout is killed; the wait result is always reaped.
func (s *Session) Stop(ctx context.Context) error {
	return s.stopContext(ctx)
}

func (s *Session) stop(timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return s.stopContext(ctx)
}

func (s *Session) stopContext(ctx context.Context) error {
	if s.command == nil || s.command.Process == nil {
		return nil
	}
	if !s.identity.alive() {
		s.closeLog()
		return nil
	}
	if !s.signalGroup(syscall.SIGTERM) {
		s.closeLog()
		return nil
	}
	select {
	case err := <-s.done:
		s.done <- err
		s.closeLog()
		return nil
	case <-ctx.Done():
	}
	if s.identity.alive() {
		s.signalGroup(syscall.SIGKILL)
	}
	<-s.done
	s.closeLog()
	return nil
}

// signalGroup signals the session's process group only while its leader still
// matches the recorded process identity and owns that group. A recycled PID or
// a replacement process is never signalled.
func (s *Session) signalGroup(sig syscall.Signal) bool {
	if !s.identity.alive() {
		return false
	}
	pid := s.identity.PID
	group, err := syscall.Getpgid(pid)
	if err != nil || group != pid {
		return false
	}
	return syscall.Kill(-group, sig) == nil
}

// trackedProcess is one process identity ForceStop may signal.
type trackedProcess struct {
	identity processIdentity
}

// ForceStop terminates the instance even when the graceful path did not: a
// refused step must not leave its gateway and runtime running against a run
// nobody is reading. Every signal is scoped to a recorded process identity
// (PID + start ticks + boot id), so a recycled PID that now names a live
// replacement process is never touched.
func (s *Session) ForceStop(timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	entries := map[int]trackedProcess{}
	addIdentity := func(id processIdentity) {
		if id.PID <= 1 || id.PID == os.Getpid() || id.Ticks == 0 || id.Boot == "" {
			return
		}
		if _, exists := entries[id.PID]; exists {
			return
		}
		entries[id.PID] = trackedProcess{identity: id}
	}
	if s.identity.PID > 0 {
		addIdentity(s.identity)
	}
	if id := s.Ready.supervisorIdentity(); id.PID > 0 {
		addIdentity(id)
	}
	addIdentity(s.Ready.gatewayIdentity())
	addIdentity(s.Ready.openCodeIdentity())
	refreshDescendants := func() {
		seeds := make([]int, 0, len(entries))
		for pid, item := range entries {
			if item.identity.alive() {
				seeds = append(seeds, pid)
			}
		}
		for _, seed := range seeds {
			for _, child := range descendants(seed) {
				id, err := readProcessIdentity(child)
				if err == nil {
					addIdentity(id)
				}
			}
		}
	}
	refreshDescendants()
	alive := func() bool {
		for _, item := range entries {
			if item.identity.alive() {
				return true
			}
		}
		return false
	}
	signal := func(sig syscall.Signal) {
		refreshDescendants()
		for pid, item := range entries {
			if !item.identity.alive() {
				continue
			}
			_ = syscall.Kill(pid, sig)
			if group, err := syscall.Getpgid(pid); err == nil && group == pid {
				_ = syscall.Kill(-group, sig)
			}
		}
	}
	signal(syscall.SIGTERM)
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !alive() {
			s.closeLog()
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	signal(syscall.SIGKILL)
	killDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(killDeadline) {
		if !alive() {
			s.closeLog()
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	s.closeLog()
	remaining := make([]int, 0)
	for pid, item := range entries {
		if item.identity.alive() {
			remaining = append(remaining, pid)
		}
	}
	return fmt.Errorf("%w: instance processes still alive after %s: %v", ErrLaunch, timeout+2*time.Second, remaining)
}

// descendants lists every live descendant of one process, read from procfs. A
// child that called setsid leaves its parent's process group but not its parent.
func descendants(root int) []int {
	var out []int
	seen := map[int]bool{root: true}
	queue := []int{root}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		paths, err := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/children", pid))
		if err != nil {
			continue
		}
		for _, path := range paths {
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				continue
			}
			for _, field := range strings.Fields(string(data)) {
				child, convErr := strconv.Atoi(field)
				if convErr != nil || child <= 1 || seen[child] {
					continue
				}
				seen[child] = true
				out = append(out, child)
				queue = append(queue, child)
			}
		}
	}
	return out
}

// anyAlive reports whether any of the given processes is still running. A
// killed child that has not been reaped is a zombie: kill(pid, 0) still succeeds
// for it, so liveness is read from the process state instead.
func anyAlive(pids []int) bool {
	for _, pid := range pids {
		if pid <= 1 {
			continue
		}
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			continue
		}
		// The state is the field after the parenthesised command name, which may
		// itself contain spaces and parentheses.
		text := string(data)
		close := strings.LastIndexByte(text, ')')
		if close < 0 || close+2 >= len(text) {
			continue
		}
		switch text[close+2] {
		case 'Z', 'X', 'x':
			continue
		}
		return true
	}
	return false
}

func (s *Session) closeLog() {
	if s.log != nil {
		_ = s.log.Close()
		s.log = nil
	}
}

// SupervisorFor reports whether pid is the Klipspringer run whose envelope is
// runConfig. A ready file outlives its process and a pid can be reused, so the
// program and the exact run-config must both match the file being stopped; a
// live Klipspringer running a different step is not this ready file's instance.
func SupervisorFor(pid int, runConfig, binary string) bool {
	if pid <= 1 || strings.TrimSpace(runConfig) == "" {
		return false
	}
	expected := filepath.Clean(runConfig)
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return false
	}
	args := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
	if len(args) == 0 {
		return false
	}
	program := filepath.Base(defaultName(binary, "klipspringer"))
	if !strings.EqualFold(filepath.Base(args[0]), program) && filepath.Clean(args[0]) != filepath.Clean(binary) {
		return false
	}
	for index, arg := range args {
		if arg == "--run-config" && index+1 < len(args) {
			return filepath.Clean(args[index+1]) == expected
		}
	}
	return false
}

// SupervisorForReady adds the ready file's recorded supervisor identity to the
// command-line match, so a ready file cannot signal a replacement process that
// merely reused the PID and runs the same launch envelope.
func SupervisorForReady(ready Ready, runConfig, binary string) bool {
	if !SupervisorFor(ready.PID, runConfig, binary) {
		return false
	}
	id := ready.SupervisorIdentity
	if id.PID == 0 {
		id = ready.supervisorIdentity()
	}
	if id.PID > 0 {
		return id.alive()
	}
	// A ready document without a supervisor identity cannot prove the process
	// is the same instance; refuse rather than signal a possible replacement.
	return false
}

// Stop signals the Klipspringer supervisor a ready file names and waits for it
// to exit. The caller verifies the process is a Klipspringer first; this only
// performs the stop and reports one of stopped, forced, timeout or error.
func Stop(pid int, timeout time.Duration, force bool) (string, string) {
	if pid <= 1 {
		return "error", fmt.Sprintf("pid %d is not a process", pid)
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if err := syscall.Kill(pid, syscall.SIGINT); err != nil {
		return "error", err.Error()
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !anyAlive([]int{pid}) {
			return "stopped", ""
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !force {
		return "timeout", fmt.Sprintf("pid %d is still running after %s", pid, timeout)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		return "error", err.Error()
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !anyAlive([]int{pid}) {
			return "forced", ""
		}
		time.Sleep(100 * time.Millisecond)
	}
	return "timeout", fmt.Sprintf("pid %d survived SIGKILL", pid)
}

// RandomSecret returns a 256-bit hex secret for the child's environment.
func RandomSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}

// mergeEnvironment appends overrides, replacing a duplicate name rather than
// passing both. The child sees exactly one value per name.
func mergeEnvironment(base, overrides []string) []string {
	index := map[string]int{}
	merged := make([]string, 0, len(base)+len(overrides))
	for _, entry := range append(append([]string(nil), base...), overrides...) {
		name, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if position, exists := index[name]; exists {
			merged[position] = entry
			continue
		}
		index[name] = len(merged)
		merged = append(merged, entry)
	}
	return merged
}
