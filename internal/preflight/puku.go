// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package preflight

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/ayode-institute/hartebeest/internal/lifecycle"
)

type pukuIndexStatus struct {
	IndexPath     string `json:"index_path"`
	Exists        bool   `json:"exists"`
	CurrentCommit string `json:"current_commit"`
}

// indexStatus reads puku's machine-readable status. The response is retained
// only in this bounded, process-local result; the preparation record keeps its
// digest and selected fields, never its text.
func indexStatus(ctx context.Context, pukuBin, root string, env []string, options Options) (pukuIndexStatus, capturedResult, error) {
	argv := []string{pukuBin, "index", "status", "--json"}
	result := runCaptured(ctx, argv, root, env, options.Timeouts.Prepare, options.Timeouts.Grace)
	var status pukuIndexStatus
	if result.Err != nil || result.Record.Status != 0 {
		return status, result, refuse("P4", "puku index status failed (status %d, timedOut=%t, canceled=%t): %v", result.Record.Status, result.Record.TimedOut, result.Record.Canceled, result.Err)
	}
	decoder := json.NewDecoder(bytes.NewReader(result.Stdout))
	decoder.DisallowUnknownFields()
	// puku adds informational fields over time. Decode the stable contract
	// without rejecting those fields, but require exactly one JSON value.
	var raw map[string]json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		return status, result, refuse("P4", "decode puku index status: %v", err)
	}
	if err := json.Unmarshal(result.Stdout, &status); err != nil {
		return status, result, refuse("P4", "decode puku index status: %v", err)
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		return status, result, refuse("P4", "puku index status contains more than one JSON value")
	}
	return status, result, nil
}

func preparePuku(ctx context.Context, root, preparationRoot string, options Options, delta *lifecycle.Delta) (IndexRecord, ProviderRecord, []CommandRecord, error) {
	record := IndexRecord{}
	provider := ProviderRecord{Status: "unavailable", Detail: "puku provider status has not been read"}
	commands := []CommandRecord{}

	pukuBin, err := resolvePukuBin(options)
	if err != nil {
		return record, provider, commands, err
	}
	home, homeSource, err := pinnedPukuHome(options, preparationRoot)
	if err != nil {
		return record, provider, commands, err
	}
	record.Home, record.HomeSource = home, homeSource
	if err := os.MkdirAll(home, 0o700); err != nil {
		return record, provider, commands, refuse("P4", "create PUKU_HOME: %v", err)
	}
	env := commandEnvironment(options, delta, home)
	env = mergeEnvironment(env, "PUKU_BIN="+pukuBin)

	status, statusResult, statusErr := indexStatus(ctx, pukuBin, root, env, options)
	commands = append(commands, captured("index status", statusResult))
	if statusErr != nil {
		return record, provider, commands, statusErr
	}

	if !status.Exists || status.CurrentCommit != optionsHead(ctx, root, options) {
		prepareScript := filepath.Join(root, "prepare-worktree.sh")
		info, statErr := os.Lstat(prepareScript)
		switch {
		case statErr == nil:
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || !pathWithin(root, prepareScript) {
				return record, provider, commands, refuse("P4", "prepare-worktree.sh must be a contained regular, non-symlink file")
			}
			argv := []string{"./prepare-worktree.sh"}
			result := lifecycle.Exec(ctx, argv, root, env, options.Timeouts.Prepare, options.Timeouts.Grace)
			commands = append(commands, commandRecord("prepare worktree", argv, result))
			if result.Err != nil {
				return record, provider, commands, refuse("P4", "prepare-worktree.sh failed (status %d, timedOut=%t, canceled=%t): %v", result.Status, result.TimedOut, result.Canceled, result.Err)
			}
		case os.IsNotExist(statErr):
			action := "refresh"
			if !status.Exists {
				action = "build"
			}
			argv := []string{pukuBin, "index", action}
			result := lifecycle.Exec(ctx, argv, root, env, options.Timeouts.Prepare, options.Timeouts.Grace)
			commands = append(commands, commandRecord("index "+action, argv, result))
			if result.Err != nil {
				return record, provider, commands, refuse("P4", "puku index %s failed (status %d, timedOut=%t, canceled=%t): %v", action, result.Status, result.TimedOut, result.Canceled, result.Err)
			}
			record.Built = action == "build"
			record.Refreshed = action == "refresh"
		default:
			return record, provider, commands, refuse("P4", "inspect prepare-worktree.sh: %v", statErr)
		}
	}

	head := optionsHead(ctx, root, options)
	status, statusResult, statusErr = indexStatus(ctx, pukuBin, root, env, options)
	commands = append(commands, captured("index status", statusResult))
	if statusErr != nil {
		return record, provider, commands, statusErr
	}
	if head == "" {
		return record, provider, commands, refuse("P4", "worktree HEAD is unavailable while verifying the puku index")
	}
	if !status.Exists || status.CurrentCommit != head {
		return record, provider, commands, refuse("P4", "puku index is absent or still at commit %q after preparation; want HEAD %s", status.CurrentCommit, head)
	}
	if strings.TrimSpace(status.IndexPath) == "" {
		return record, provider, commands, refuse("P4", "puku index status returned no index_path")
	}
	indexPath := status.IndexPath
	if !filepath.IsAbs(indexPath) {
		indexPath = filepath.Join(root, indexPath)
	}
	indexPath = filepath.Clean(indexPath)
	digest, digestErr := pathDigest(indexPath)
	if digestErr != nil {
		return record, provider, commands, refuse("P4", "read prepared puku index: %v", digestErr)
	}
	record.IndexPath, record.IndexSHA256, record.IndexCommit = indexPath, digest, status.CurrentCommit

	stackDetail, stackCommands, stackErr := prepareStackGraph(ctx, root, env, options)
	commands = append(commands, stackCommands...)
	if stackErr != nil {
		return record, provider, commands, stackErr
	}
	provider, providerCommand := readProviderStatus(ctx, pukuBin, root, env, options, stackDetail)
	commands = append(commands, providerCommand)
	return record, provider, commands, nil
}

// optionsHead gets HEAD without introducing another command record into the
// preparation shape. Prepare has already established HEAD; this helper is only
// for the index comparison and treats a failure as an empty commit.
func optionsHead(ctx context.Context, root string, options Options) string {
	head, err := gitHead(ctx, root, options)
	if err != nil {
		return ""
	}
	return head
}

func prepareStackGraph(ctx context.Context, root string, env []string, options Options) (string, []CommandRecord, error) {
	tool := filepath.Join(root, "tools", "stack-graph", "make.sh")
	localBinary := filepath.Join(root, "tools", "stack-graph", ".build", "stack-graph")
	rootBinary := filepath.Join(root, ".build", "stack-graph")
	if _, err := os.Lstat(tool); os.IsNotExist(err) {
		return "stack-graph unavailable: tools/stack-graph/make.sh is absent", nil, nil
	} else if err != nil {
		return "", nil, refuse("P5", "inspect stack-graph tooling: %v", err)
	}
	argv := []string{"./make.sh"}
	result := lifecycle.Exec(ctx, argv, filepath.Dir(tool), env, options.Timeouts.Prepare, options.Timeouts.Grace)
	commands := []CommandRecord{commandRecord("stack-graph build", argv, result)}
	if result.Err != nil {
		return "", commands, refuse("P5", "stack-graph build failed (status %d, timedOut=%t, canceled=%t): %v", result.Status, result.TimedOut, result.Canceled, result.Err)
	}
	for _, binary := range []string{localBinary, rootBinary} {
		info, err := os.Stat(binary)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return "stack-graph ready: " + binary, commands, nil
		}
	}
	return "", commands, refuse("P5", "stack-graph build produced no executable at %s or %s", localBinary, rootBinary)
}

type providerStatus struct {
	Providers []json.RawMessage `json:"providers"`
	Tools     []json.RawMessage `json:"tools"`
}

func readProviderStatus(ctx context.Context, pukuBin, root string, env []string, options Options, stackDetail string) (ProviderRecord, CommandRecord) {
	argv := []string{pukuBin, "provider", "status", "--json"}
	result := runCaptured(ctx, argv, root, env, options.Timeouts.Prepare, options.Timeouts.Grace)
	record := ProviderRecord{Status: "unavailable", Detail: stackDetail, Digest: result.Record.Stdout.SHA256, Tools: []string{}}
	if result.Err != nil || result.Record.Status != 0 {
		record.Detail = "puku provider status unavailable; " + stackDetail
		return record, captured("provider status", result)
	}
	var status providerStatus
	if err := json.Unmarshal(result.Stdout, &status); err != nil {
		record.Detail = "puku provider status response was malformed; " + stackDetail
		return record, captured("provider status", result)
	}
	for _, raw := range status.Tools {
		var name string
		if err := json.Unmarshal(raw, &name); err == nil {
			record.Tools = append(record.Tools, name)
			continue
		}
		var tool struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &tool); err == nil && tool.Name != "" {
			record.Tools = append(record.Tools, tool.Name)
		}
	}
	sort.Strings(record.Tools)
	if len(status.Providers) > 0 {
		record.Status = "ready"
		record.Detail = "puku providers ready; " + stackDetail
	} else {
		record.Detail = "puku provider status returned no providers; " + stackDetail
	}
	return record, captured("provider status", result)
}

func probeMCP(ctx context.Context, root string, options Options, delta *lifecycle.Delta) (MCPRecord, []CommandRecord, error) {
	record := MCPRecord{Servers: []MCPServerRecord{}}
	commands := []CommandRecord{}
	if len(options.MCPNames) == 0 {
		return record, commands, nil
	}
	pukuBin, err := resolvePukuBin(options)
	if err != nil {
		return record, commands, refuse("P8", "resolve puku for MCP readiness: %v", err)
	}
	home, _, err := pinnedPukuHome(options, filepath.Join(options.StateRoot, "preflight"))
	if err != nil {
		return record, commands, refuse("P8", "resolve PUKU_HOME for MCP readiness: %v", err)
	}
	env := commandEnvironment(options, delta, home)
	env = mergeEnvironment(env, "PUKU_BIN="+pukuBin)
	names := append([]string(nil), options.MCPNames...)
	sort.Strings(names)
	for _, name := range names {
		server, ok := options.MCPServers[name]
		if !ok {
			return record, commands, refuse("P8", "planner-permitted MCP server %q has no declaration", name)
		}
		declared := server.Path
		if !filepath.IsAbs(declared) {
			declared = filepath.Join(root, declared)
		}
		declared = filepath.Clean(declared)
		resolved, resolveErr := filepath.EvalSymlinks(declared)
		if resolveErr != nil || !pathWithin(root, resolved) {
			return record, commands, refuse("P8", "MCP server %q declared path %q escapes or is unavailable inside the worktree", name, server.Path)
		}
		probe, command, probeErr := probeOneMCP(ctx, pukuBin, root, name, env, options)
		record.Servers = append(record.Servers, probe)
		commands = append(commands, command)
		if probeErr != nil {
			return record, commands, probeErr
		}
	}
	return record, commands, nil
}

func probeOneMCP(ctx context.Context, pukuBin, root, name string, env []string, options Options) (MCPServerRecord, CommandRecord, error) {
	started := time.Now()
	record := MCPServerRecord{Name: name, Status: "unavailable"}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return record, CommandRecord{}, refuse("P8", "reserve MCP probe address: %v", err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	record.Address = address
	argv := []string{pukuBin, "mcp", "-worktree", root, "-no-autostart", "-listen", address}
	commandRecord := CommandRecord{Name: "mcp " + name, Argv: append([]string(nil), argv...), Status: -1}
	command := exec.Command(argv[0], argv[1:]...)
	command.Dir, command.Env = root, env
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, stderr := newCaptureWriter(), newCaptureWriter()
	command.Stdout, command.Stderr = stdout, stderr
	if err := command.Start(); err != nil {
		return record, commandRecord, refuse("P8", "start puku MCP for %s: %v", name, err)
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	probeCtx, cancel := context.WithTimeout(ctx, options.Timeouts.MCP)
	body, probeErr := postMCPInitialize(probeCtx, address, done)
	cancel()
	stopErr := stopMCPGroup(command, done, options.Timeouts.Grace)
	commandRecord.DurationMS = time.Since(started).Milliseconds()
	commandRecord.Stdout, commandRecord.Stderr = stdout.output(), stderr.output()
	if command.ProcessState != nil {
		commandRecord.Status = command.ProcessState.ExitCode()
	}
	record.DurationMS = time.Since(started).Milliseconds()
	if probeErr == nil && stopErr != nil {
		probeErr = stopErr
	}
	if probeErr != nil {
		return record, commandRecord, refuse("P8", "puku MCP initialize for %s at %s failed: %v", name, address, probeErr)
	}
	var response struct {
		JSONRPC string          `json:"jsonrpc"`
		Result  json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return record, commandRecord, refuse("P8", "puku MCP initialize for %s returned malformed JSON: %v", name, err)
	}
	var result struct {
		ServerInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if response.JSONRPC != "2.0" || len(response.Result) == 0 || bytes.Equal(response.Result, []byte("null")) || json.Unmarshal(response.Result, &result) != nil || result.ServerInfo.Name == "" {
		return record, commandRecord, refuse("P8", "puku MCP initialize for %s returned no JSON-RPC result with serverInfo", name)
	}
	record.Status, record.Version, record.Digest = "ready", result.ServerInfo.Version, digestBytes(body)
	return record, commandRecord, nil
}

func postMCPInitialize(ctx context.Context, address string, done <-chan error) ([]byte, error) {
	requestBody := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"hartebeest-preflight","version":"1"}}}`)
	client := &http.Client{}
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+address+"/mcp", bytes.NewReader(requestBody))
		if err != nil {
			return nil, err
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		response, err := client.Do(request)
		if err == nil {
			body, readErr := io.ReadAll(io.LimitReader(response.Body, 1<<20))
			closeErr := response.Body.Close()
			if response.StatusCode != http.StatusOK {
				return nil, fmt.Errorf("HTTP status %s", response.Status)
			}
			if readErr != nil || closeErr != nil {
				return nil, errors.Join(readErr, closeErr)
			}
			if strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
				for _, line := range bytes.Split(body, []byte{'\n'}) {
					if bytes.HasPrefix(line, []byte("data:")) {
						body = bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
						break
					}
				}
			}
			return body, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		select {
		case processErr := <-done:
			return nil, fmt.Errorf("MCP process exited before initialize: %v", processErr)
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func stopMCPGroup(command *exec.Cmd, done <-chan error, grace time.Duration) error {
	if command.Process == nil {
		return errors.New("MCP process did not start")
	}
	select {
	case err := <-done:
		return err
	default:
	}
	_ = syscall.Kill(-command.Process.Pid, syscall.SIGTERM)
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-done:
		<-timer.C
		_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		return nil
	case <-timer.C:
		_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		<-done
		return nil
	}
}
