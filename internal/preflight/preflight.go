// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package preflight validates and prepares a route worktree before planning.
// Records contain names, paths, digests and lengths, never environment values or
// captured command output.
package preflight

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/ayode-institute/hartebeest/internal/lifecycle"
	"github.com/ayode-institute/hartebeest/internal/registry"
	"github.com/ayode-institute/hartebeest/internal/storage"
)

// ErrPreflight classifies every preparation and verification refusal.
var ErrPreflight = errors.New("preflight refused")

// Refusal is a rule-labelled preparation refusal.
type Refusal struct {
	Rule   string
	Detail string
}

func (r *Refusal) Error() string { return fmt.Sprintf("%s: %s: %s", ErrPreflight, r.Rule, r.Detail) }
func (r *Refusal) Unwrap() error { return ErrPreflight }

// RefusalRule returns the P rule carried by err, or an empty string.
func RefusalRule(err error) string {
	var refusal *Refusal
	if errors.As(err, &refusal) {
		return refusal.Rule
	}
	return ""
}

func refuse(rule, format string, args ...any) error {
	return &Refusal{Rule: rule, Detail: fmt.Sprintf(format, args...)}
}

// Timeouts bounds preparation and its individual operations.
type Timeouts struct {
	Environment time.Duration
	Init        time.Duration
	Deinit      time.Duration
	Prepare     time.Duration
	MCP         time.Duration
	Lock        time.Duration
	Grace       time.Duration
}

// DefaultTimeouts are the approved preparation bounds.
var DefaultTimeouts = Timeouts{
	Environment: 2 * time.Minute,
	Init:        10 * time.Minute,
	Deinit:      2 * time.Minute,
	Prepare:     15 * time.Minute,
	MCP:         30 * time.Second,
	Lock:        60 * time.Second,
	Grace:       5 * time.Second,
}

// MCPServer is the config-independent part of a declared MCP server used by
// preparation. Preparation checks Path; Klipspringer remains responsible for
// building and launching it.
type MCPServer struct {
	Path string `json:"path"`
}

// Options describes one worktree preparation. Paths are absolute, except
// ConfigPath and PukuBin, which may be resolved against Worktree and PATH.
type Options struct {
	Worktree         string
	ConfigPath       string
	StateRoot        string
	StorageRoot      string
	IssueRef         string
	RunID            string
	RunDir           string
	Env              []string
	ChildEnvironment []string
	MCPNames         []string
	MCPServers       map[string]MCPServer
	Timeouts         Timeouts
	Now              func() time.Time
	PukuBin          string
}

// Verification is the run-start result. Refresh is set only when a missing
// frozen index had to be rebuilt or refreshed once.
type Verification struct {
	Delta       *lifecycle.Delta
	DeltaSHA256 string
	Refreshed   bool
	Command     *CommandRecord
}

type layout struct {
	root       string
	lockPath   string
	eventsPath string
}

func normalizeTimeouts(value Timeouts) Timeouts {
	defaults := DefaultTimeouts
	if value.Environment <= 0 {
		value.Environment = defaults.Environment
	}
	if value.Init <= 0 {
		value.Init = defaults.Init
	}
	if value.Deinit <= 0 {
		value.Deinit = defaults.Deinit
	}
	if value.Prepare <= 0 {
		value.Prepare = defaults.Prepare
	}
	if value.MCP <= 0 {
		value.MCP = defaults.MCP
	}
	if value.Lock <= 0 {
		value.Lock = defaults.Lock
	}
	if value.Grace <= 0 {
		value.Grace = defaults.Grace
	}
	return value
}

func resolveLayout(options Options) (layout, error) {
	stateRoot, err := absoluteClean(options.StateRoot)
	if err != nil {
		return layout{}, refuse("P10", "state root must be an absolute path: %v", err)
	}
	worktree, err := filepath.Abs(options.Worktree)
	if err != nil {
		return layout{}, refuse("P10", "resolve worktree: %v", err)
	}
	digest := sha256.Sum256([]byte(filepath.Clean(worktree)))
	prefix := hex.EncodeToString(digest[:])[:16]
	if options.StorageRoot != "" {
		repository, number, parseErr := registry.ParseRef(options.IssueRef)
		if parseErr != nil {
			return layout{}, refuse("P10", "resolve issue storage: %v", parseErr)
		}
		issueLayout, deriveErr := storage.Derive(options.StorageRoot, repository, number)
		if deriveErr != nil {
			return layout{}, refuse("P10", "resolve issue storage: %v", deriveErr)
		}
		root := filepath.Join(issueLayout.IssueDir, "state", "preflight", prefix)
		return layout{root: root, lockPath: filepath.Join(root, "preflight.lock"), eventsPath: filepath.Join(issueLayout.IssueDir, "events.log")}, nil
	}
	root := filepath.Join(stateRoot, "preflight", prefix)
	return layout{root: root, lockPath: filepath.Join(root, "preflight.lock"), eventsPath: filepath.Join(stateRoot, "events.log")}, nil
}

func absoluteClean(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("path is empty")
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%q is not absolute", path)
	}
	return filepath.Clean(path), nil
}

func resolveWorktree(path string) (string, error) {
	root, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("worktree is not a directory")
	}
	return filepath.Clean(resolved), nil
}

// Prepare validates scripts, serialises preparation, captures the top-level
// environment, verifies config provenance, runs init, prepares puku, probes MCP
// and seeds the issue event log. On failure it returns both a Refusal and, when
// the record can be encoded, a Preparation carrying the failure record bytes.
func Prepare(parent context.Context, options Options) (preparation *Preparation, returnErr error) {
	options.Timeouts = normalizeTimeouts(options.Timeouts)
	ctx, cancel := context.WithTimeout(parent, options.Timeouts.Prepare)
	defer cancel()

	started := time.Now()
	record := Record{Version: 1, Kind: "hartebeest.preflight", RunID: options.RunID, IssueRef: options.IssueRef, StartedAt: utcNow(options).Format(time.RFC3339), Attempt: 1,
		Notes: []string{"MCP servers are built and started by Klipspringer at step launch, not by preflight."}}
	var delta *lifecycle.Delta
	var eventsReady bool
	var wroteRecord bool

	defer func() {
		record.ElapsedMS = time.Since(started).Milliseconds()
		if returnErr != nil {
			record.Failure = &FailureRecord{Kind: "preparation", Rule: RefusalRule(returnErr), Message: returnErr.Error()}
		}
		encoded, encodeErr := marshalRecord(&record)
		summary := summaryFor(record)
		if encoded != nil {
			summary.RecordSHA256 = digestBytes(encoded)
			summary.RecordBytes = int64(len(encoded))
		}
		preparation = &Preparation{Record: record, Bytes: encoded, Summary: summary, Delta: delta}
		if encodeErr != nil {
			if returnErr == nil {
				returnErr = encodeErr
			}
			return
		}
		if record.Preparation.Root != "" {
			if writeErr := writeRecord(record.Preparation.Root, encoded); writeErr != nil {
				if returnErr == nil {
					returnErr = writeErr
				}
			} else {
				wroteRecord = true
			}
		}
		if eventsReady && wroteRecord {
			kind, event := "PREPARED", "preparation verified"
			if returnErr != nil {
				kind, event = "FAILURE", "preparation refused "+RefusalRule(returnErr)
			}
			evidence := filepath.Join(record.Preparation.Root, "preparation.json")
			if eventErr := appendEvent(record.Events.Path, kind, event, evidence, options); eventErr != nil && returnErr == nil {
				returnErr = refuse("P7", "append preparation event: %v", eventErr)
			}
		}
	}()

	root, err := resolveWorktree(options.Worktree)
	if err != nil {
		return nil, refuse("P3", "resolve worktree: %v", err)
	}
	record.Worktree = root
	options.Worktree = root
	prepLayout, err := resolveLayout(options)
	if err != nil {
		return nil, err
	}
	record.Preparation = PreparationLayout{Root: prepLayout.root, LockPath: prepLayout.lockPath}
	if err := os.MkdirAll(prepLayout.root, 0o700); err != nil {
		return nil, refuse("P6", "create preparation root: %v", err)
	}
	record.Head, err = gitHead(ctx, root, options)
	if err != nil {
		return nil, refuse("P3", "worktree HEAD is unavailable; use a git worktree: %v", err)
	}

	scripts, scriptRecords, err := resolveScripts(ctx, root, options.Timeouts)
	record.Scripts = scriptRecords
	if err != nil {
		return nil, err
	}

	lock, err := acquireLock(ctx, prepLayout.lockPath, options.Timeouts.Lock)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	record.Attempt = nextAttempt(prepLayout.root)

	harnessNames := operatorNames(options)
	environment, environmentDelta, err := captureEnvironment(ctx, scripts[lifecycle.EnvironmentScript], root, options.RunDir, harnessNames, options)
	record.Environment = environment
	delta = environmentDelta
	if err != nil {
		return nil, err
	}
	configuration, err := resolveConfig(ctx, root, options.ConfigPath, record.Head, options)
	record.Config = configuration
	if err != nil {
		return nil, err
	}

	if script, present := scripts[lifecycle.InitScript]; present {
		env := commandEnvironment(options, delta, "")
		env = mergeEnvironment(env, "HARTEBEEST_PREFLIGHT_LOCK="+prepLayout.lockPath)
		result := lifecycle.Run(ctx, script, root, env, options.Timeouts.Init, options.Timeouts.Grace)
		record.Commands = append(record.Commands, commandRecord("init", []string{"bash", script.Path}, result))
		if result.Err != nil {
			return nil, refuse("P9", "init.sh failed (status %d, timedOut=%t, canceled=%t): %v", result.Status, result.TimedOut, result.Canceled, result.Err)
		}
	}

	puku, provider, commands, err := preparePuku(ctx, root, prepLayout.root, options, delta)
	record.Commands = append(record.Commands, commands...)
	record.Puku = puku
	record.Provider = provider
	if err != nil {
		return nil, err
	}

	mcp, commands, err := probeMCP(ctx, root, options, delta)
	record.Commands = append(record.Commands, commands...)
	record.MCP = mcp
	if err != nil {
		return nil, err
	}

	events, err := prepareEvents(prepLayout.eventsPath, options.IssueRef)
	record.Events = events
	eventsReady = err == nil
	if err != nil {
		return nil, err
	}
	return preparation, nil
}

func nextAttempt(root string) int {
	data, err := os.ReadFile(filepath.Join(root, "preparations.jsonl"))
	if err != nil {
		return 1
	}
	count := bytes.Count(data, []byte{'\n'})
	return count + 1
}

type lockFile struct{ file *os.File }

func (l *lockFile) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	unlockErr := syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	closeErr := l.file.Close()
	return errors.Join(unlockErr, closeErr)
}

func acquireLock(ctx context.Context, path string, timeout time.Duration) (*lockFile, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, refuse("P6", "create preparation lock directory: %v", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, refuse("P6", "create preparation lock: %v", err)
	}
	deadline := time.Now().Add(timeout)
	for {
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return &lockFile{file: file}, nil
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EAGAIN {
			file.Close()
			return nil, refuse("P6", "acquire preparation lock: %v", err)
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			file.Close()
			return nil, refuse("P6", "preparation lock was not acquired within %s", timeout)
		}
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			file.Close()
			return nil, refuse("P6", "acquire preparation lock: %v", ctx.Err())
		case <-timer.C:
		}
	}
}

func operatorNames(options Options) []string {
	set := map[string]bool{"PUKU_HOME": true}
	for _, entries := range [][]string{options.Env, options.ChildEnvironment} {
		for _, entry := range entries {
			name, _, ok := strings.Cut(entry, "=")
			if ok && name != "" {
				set[name] = true
			}
		}
	}
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func environmentValue(entries []string, name string) (string, bool) {
	value, found := "", false
	prefix := name + "="
	for _, entry := range entries {
		if strings.HasPrefix(entry, prefix) {
			value, found = strings.TrimPrefix(entry, prefix), true
		}
	}
	return value, found
}

func pinnedPukuHome(options Options, preparationRoot string) (string, string, error) {
	value, found := os.LookupEnv("PUKU_HOME")
	if optionValue, ok := environmentValue(options.Env, "PUKU_HOME"); ok {
		value, found = optionValue, true
	}
	if found {
		if !filepath.IsAbs(value) {
			return "", "", refuse("P4", "operator PUKU_HOME must be absolute")
		}
		return filepath.Clean(value), "operator", nil
	}
	return filepath.Join(preparationRoot, "puku-home"), "preparation", nil
}

func resolvePukuBin(options Options) (string, error) {
	name := options.PukuBin
	if name == "" {
		name = os.Getenv("PUKU_BIN")
	}
	if name == "" {
		name = "puku"
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", refuse("P4", "puku was not found on PATH; install the Eland-pinned puku or set PUKU_BIN: %v", err)
	}
	return path, nil
}

func mergeEnvironment(entries []string, assignments ...string) []string {
	all := append(append([]string(nil), entries...), assignments...)
	index := map[string]int{}
	out := make([]string, 0, len(all))
	for _, entry := range all {
		name, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if at, exists := index[name]; exists {
			out[at] = entry
		} else {
			index[name] = len(out)
			out = append(out, entry)
		}
	}
	return out
}

func commandEnvironment(options Options, delta *lifecycle.Delta, home string) []string {
	base := delta.ScriptEnvironment(os.Environ())
	if home != "" {
		base = mergeEnvironment(base, "PUKU_HOME="+home)
	}
	return mergeEnvironment(base, options.Env...)
}

// Head reads the worktree's current HEAD commit. Execution uses it to observe
// step-level head transitions and to reconcile a preparation record against a
// journaled, declared transition rather than trusting the checkout blindly.
func Head(ctx context.Context, worktree string) (string, error) {
	root, err := resolveWorktree(worktree)
	if err != nil {
		return "", refuse("P3", "resolve worktree: %v", err)
	}
	return gitHead(ctx, root, Options{Timeouts: DefaultTimeouts})
}

func gitHead(ctx context.Context, root string, options Options) (string, error) {
	result := runCaptured(ctx, []string{"git", "rev-parse", "HEAD"}, root, os.Environ(), options.Timeouts.Environment, options.Timeouts.Grace)
	if result.Record.Status != 0 || result.Err != nil {
		return "", errors.New("git rev-parse HEAD failed")
	}
	head := strings.TrimSpace(string(result.Stdout))
	if head == "" {
		return "", errors.New("git rev-parse HEAD returned no commit")
	}
	return head, nil
}

type capturedResult struct {
	Record CommandRecord
	Stdout []byte
	Stderr []byte
	Err    error
}

type captureWriter struct {
	hash    hash.Hash
	bytes   int64
	buffer  bytes.Buffer
	maxKeep int
}

func newCaptureWriter() *captureWriter {
	return &captureWriter{hash: sha256.New(), maxKeep: 1 << 20}
}

func (w *captureWriter) Write(data []byte) (int, error) {
	n, _ := w.hash.Write(data)
	w.bytes += int64(n)
	remaining := w.maxKeep - w.buffer.Len()
	if remaining > 0 {
		if len(data) > remaining {
			w.buffer.Write(data[:remaining])
		} else {
			w.buffer.Write(data)
		}
	}
	return n, nil
}

func (w *captureWriter) output() lifecycle.Output {
	return lifecycle.Output{SHA256: hex.EncodeToString(w.hash.Sum(nil)), Bytes: w.bytes}
}

// runCaptured is used only where a JSON response must be parsed. Output is
// bounded in memory, streamed through SHA-256, and never included in an error or
// record. All commands execute in their own process group like lifecycle.Exec.
func runCaptured(ctx context.Context, argv []string, workDir string, env []string, timeout, grace time.Duration) capturedResult {
	started := time.Now()
	stdout, stderr := newCaptureWriter(), newCaptureWriter()
	result := capturedResult{Record: CommandRecord{Name: argv[0], Argv: append([]string(nil), argv...), Status: -1}}
	defer func() { result.Record.DurationMS = time.Since(started).Milliseconds() }()
	if ctx.Err() != nil {
		result.Record.Canceled = true
		result.Err = ctx.Err()
		return result
	}
	command := exec.Command(argv[0], argv[1:]...)
	command.Dir, command.Env = workDir, env
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Stdout, command.Stderr = stdout, stderr
	if err := command.Start(); err != nil {
		result.Err = err
		return result
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var waitErr error
	select {
	case waitErr = <-done:
	case <-timer.C:
		result.Record.TimedOut = true
		waitErr = stopCapturedGroup(command, done, grace)
	case <-ctx.Done():
		result.Record.Canceled = true
		waitErr = stopCapturedGroup(command, done, grace)
	}
	if command.ProcessState != nil {
		result.Record.Status = command.ProcessState.ExitCode()
	}
	result.Record.Stdout, result.Record.Stderr = stdout.output(), stderr.output()
	result.Stdout = append([]byte(nil), stdout.buffer.Bytes()...)
	result.Stderr = append([]byte(nil), stderr.buffer.Bytes()...)
	switch {
	case result.Record.TimedOut:
		result.Err = fmt.Errorf("command timed out after %s", timeout)
	case result.Record.Canceled:
		result.Err = ctx.Err()
	case waitErr != nil:
		result.Err = waitErr
	}
	return result
}

func stopCapturedGroup(command *exec.Cmd, done <-chan error, grace time.Duration) error {
	if command.Process == nil {
		return errors.New("process did not start")
	}
	_ = syscall.Kill(-command.Process.Pid, syscall.SIGTERM)
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case err := <-done:
		<-timer.C
		_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		return err
	case <-timer.C:
		_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		return <-done
	}
}

func captured(name string, result capturedResult) CommandRecord {
	record := result.Record
	record.Name = name
	return record
}

// Verify authenticates and cross-checks the frozen record, re-sources only the
// environment, verifies names and frozen digests, and refreshes a missing index
// once at the frozen HEAD. Provider and MCP are deliberately not re-probed.
func Verify(ctx context.Context, summary Summary, recordBytes []byte, options Options) (*Verification, error) {
	options.Timeouts = normalizeTimeouts(options.Timeouts)
	if len(recordBytes) == 0 || len(recordBytes) > MaxPreparationRecordBytes {
		return nil, refuse("P10", "preparation record is empty or exceeds %d bytes", MaxPreparationRecordBytes)
	}
	if summary.RecordSHA256 != "" && digestBytes(recordBytes) != summary.RecordSHA256 {
		return nil, refuse("P10", "preparation record digest differs from the planning summary")
	}
	var record Record
	decoder := json.NewDecoder(bytes.NewReader(recordBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&record); err != nil {
		return nil, refuse("P10", "decode preparation record: %v", err)
	}
	if record.Version != 1 || record.Kind != "hartebeest.preflight" || record.Failure != nil {
		return nil, refuse("P10", "preparation record is not a successful version-1 preparation")
	}
	if err := crossCheck(summary, record); err != nil {
		return nil, err
	}
	root, err := resolveWorktree(summary.Worktree)
	if err != nil {
		return nil, refuse("P3", "resolve frozen worktree: %v", err)
	}
	options.Worktree = root
	head, err := gitHead(ctx, root, options)
	if err != nil || head != record.Head {
		return nil, refuse("P3", "worktree HEAD differs from the frozen preparation")
	}
	scripts, _, err := resolveScripts(ctx, root, options.Timeouts)
	if err != nil {
		return nil, err
	}
	for _, frozen := range record.Scripts {
		current := scripts[frozen.Name]
		if frozen.Present != (current.Path != "") || frozen.SHA256 != current.SHA256 {
			return nil, refuse("P2", "%s digest or presence differs from the frozen preparation", frozen.Name)
		}
	}
	configuration, err := currentConfigDigest(root, record.Config.Path)
	if err != nil || configuration != record.Config.SHA256 {
		return nil, refuse("P3", "route config digest differs from the frozen preparation")
	}
	environment, delta, err := captureEnvironment(ctx, scripts[lifecycle.EnvironmentScript], root, options.RunDir, operatorNames(options), options)
	if err != nil {
		return nil, err
	}
	if !sameEnvironmentNames(record.Environment, environment) {
		return nil, refuse("P2", "environment delta name set differs from frozen preparation: frozen=%s current=%s", strings.Join(environmentNames(record.Environment), ","), strings.Join(environmentNames(environment), ","))
	}
	verification := &Verification{Delta: delta, DeltaSHA256: environment.DeltaSHA256}

	indexDigest, digestErr := pathDigest(record.Puku.IndexPath)
	if digestErr == nil && indexDigest != record.Puku.IndexSHA256 {
		return nil, refuse("P4", "puku index digest differs from the frozen preparation")
	}
	if digestErr != nil {
		lock, lockErr := acquireLock(ctx, record.Preparation.LockPath, options.Timeouts.Lock)
		if lockErr != nil {
			return nil, lockErr
		}
		defer lock.Close()
		indexDigest, digestErr = pathDigest(record.Puku.IndexPath)
		if digestErr == nil {
			if indexDigest != record.Puku.IndexSHA256 {
				return nil, refuse("P4", "puku index changed while waiting for the preparation lock")
			}
		} else {
			pukuBin, binErr := resolvePukuBin(options)
			if binErr != nil {
				return nil, binErr
			}
			home := record.Puku.Home
			env := commandEnvironment(options, delta, home)
			env = mergeEnvironment(env, "PUKU_BIN="+pukuBin, "HARTEBEEST_PREFLIGHT_LOCK="+record.Preparation.LockPath)
			action := "build"
			if record.Puku.IndexPath != "" {
				action = "refresh"
			}
			result := lifecycle.Exec(ctx, []string{pukuBin, "index", action}, root, env, options.Timeouts.Prepare, options.Timeouts.Grace)
			command := commandRecord("index "+action, []string{pukuBin, "index", action}, result)
			verification.Refreshed = true
			verification.Command = &command
			if result.Err != nil {
				return nil, refuse("P4", "refresh frozen puku index: %v", result.Err)
			}
			status, statusResult, statusErr := indexStatus(ctx, pukuBin, root, env, options)
			_ = statusResult
			if statusErr != nil || !status.Exists || status.CurrentCommit != record.Head || filepath.Clean(status.IndexPath) != filepath.Clean(record.Puku.IndexPath) {
				return nil, refuse("P4", "refreshed puku index does not match the frozen path and HEAD")
			}
			indexDigest, digestErr = pathDigest(record.Puku.IndexPath)
			if digestErr != nil {
				return nil, refuse("P4", "read refreshed puku index: %v", digestErr)
			}
		}
	}
	if record.Events.Path != "" {
		if _, err := prepareEvents(record.Events.Path, record.IssueRef); err != nil {
			return nil, err
		}
		evidence := summary.RecordPath
		if !filepath.IsAbs(evidence) && options.RunDir != "" {
			evidence = filepath.Join(options.RunDir, evidence)
		}
		if err := appendEvent(record.Events.Path, "PREPARED", "verification verified", evidence, options); err != nil {
			return nil, refuse("P7", "append verification event: %v", err)
		}
	}
	return verification, nil
}

func crossCheck(summary Summary, record Record) error {
	mismatches := []string{}
	if summary.Worktree != record.Worktree {
		mismatches = append(mismatches, "worktree")
	}
	if summary.Head != record.Head {
		mismatches = append(mismatches, "head")
	}
	if summary.ConfigSHA256 != record.Config.SHA256 {
		mismatches = append(mismatches, "configSha256")
	}
	if summary.DeltaSHA256 != record.Environment.DeltaSHA256 {
		mismatches = append(mismatches, "deltaSha256")
	}
	if summary.PukuHome != record.Puku.Home || summary.PukuHomeSource != record.Puku.HomeSource || summary.IndexPath != record.Puku.IndexPath || summary.IndexSHA256 != record.Puku.IndexSHA256 || summary.IndexCommit != record.Puku.IndexCommit {
		mismatches = append(mismatches, "puku")
	}
	if summary.EventsPath != record.Events.Path {
		mismatches = append(mismatches, "eventsPath")
	}
	for _, script := range record.Scripts {
		want := ""
		switch script.Name {
		case lifecycle.EnvironmentScript:
			want = summary.EnvironmentScriptSHA256
		case lifecycle.InitScript:
			want = summary.InitScriptSHA256
		case lifecycle.DeinitScript:
			want = summary.DeinitScriptSHA256
		}
		if want != script.SHA256 {
			mismatches = append(mismatches, script.Name)
		}
	}
	if len(mismatches) > 0 {
		return refuse("P10", "preparation record and summary disagree: %s", strings.Join(mismatches, ", "))
	}
	return nil
}

// pathDigest hashes a regular file, or a directory as sorted relative paths,
// modes and file digests. Directory entries and output bytes are never emitted.
func pathDigest(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("index path is a symlink")
	}
	if info.Mode().IsRegular() {
		return lifecycle.FileDigest(path)
	}
	if !info.IsDir() {
		return "", errors.New("index path is neither a regular file nor a directory")
	}
	type entry struct {
		Path   string
		Mode   string
		SHA256 string
	}
	entries := []entry{}
	err = filepath.WalkDir(path, func(current string, item os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if current == path {
			return nil
		}
		info, err := item.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || (!info.IsDir() && !info.Mode().IsRegular()) {
			return fmt.Errorf("unsupported index entry %s", current)
		}
		rel, err := filepath.Rel(path, current)
		if err != nil {
			return err
		}
		row := entry{Path: filepath.ToSlash(rel), Mode: info.Mode().String()}
		if info.Mode().IsRegular() {
			row.SHA256, err = lifecycle.FileDigest(current)
			if err != nil {
				return err
			}
		}
		entries = append(entries, row)
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return digestJSON(entries), nil
}
