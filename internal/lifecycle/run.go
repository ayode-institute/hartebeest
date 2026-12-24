// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package lifecycle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os/exec"
	"syscall"
	"time"
)

type streamDigest struct {
	hash  hash.Hash
	bytes int64
}

func newStreamDigest() *streamDigest { return &streamDigest{hash: sha256.New()} }

func (s *streamDigest) Write(data []byte) (int, error) {
	n, err := s.hash.Write(data)
	s.bytes += int64(n)
	return n, err
}

func (s *streamDigest) record() Output {
	return Output{SHA256: hex.EncodeToString(s.hash.Sum(nil)), Bytes: s.bytes}
}

// Run executes init.sh or de-init.sh through Bash with a bounded lifetime.
func Run(ctx context.Context, script Script, workDir string, env []string, timeout, grace time.Duration) Result {
	if timeout <= 0 {
		timeout = DefaultTimeouts.Init
		if script.Name == DeinitScript {
			timeout = DefaultTimeouts.Deinit
		}
	}
	if grace <= 0 {
		grace = DefaultTimeouts.Grace
	}
	if syntax := ValidateSyntax(ctx, script, timeout); syntax.Err != nil || syntax.TimedOut || syntax.Canceled {
		return syntax
	}
	result := Exec(ctx, []string{"bash", script.Path}, workDir, env, timeout, grace)
	result.Script = script
	return result
}

// Exec executes argv in its own process group with a bounded lifetime. Output
// is reduced to digests and lengths as it streams; no output text is retained.
func Exec(ctx context.Context, argv []string, workDir string, env []string, timeout, grace time.Duration) Result {
	started := time.Now()
	result := Result{Status: -1, Stdout: newStreamDigest().record(), Stderr: newStreamDigest().record()}
	defer func() { result.Duration = time.Since(started) }()
	if err := ctx.Err(); err != nil {
		result.Canceled = true
		result.Err = err
		result.Duration = time.Since(started)
		return result
	}
	if len(argv) == 0 || argv[0] == "" {
		result.Err = errors.New("lifecycle command is empty")
		return result
	}
	command := exec.Command(argv[0], argv[1:]...)
	command.Dir = workDir
	command.Env = env
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout := newStreamDigest()
	stderr := newStreamDigest()
	command.Stdout = io.Writer(stdout)
	command.Stderr = io.Writer(stderr)
	if err := command.Start(); err != nil {
		result.Err = err
		result.Duration = time.Since(started)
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
		result.TimedOut = true
		waitErr = stopGroup(command, done, grace)
	case <-ctx.Done():
		result.Canceled = true
		waitErr = stopGroup(command, done, grace)
	}
	if command.ProcessState != nil {
		result.Status = command.ProcessState.ExitCode()
	}
	result.Stdout = stdout.record()
	result.Stderr = stderr.record()
	result.Duration = time.Since(started)
	switch {
	case result.TimedOut:
		result.Err = fmt.Errorf("lifecycle timed out after %s", timeout)
	case result.Canceled:
		result.Err = context.Canceled
		if ctx.Err() != nil {
			result.Err = ctx.Err()
		}
	case waitErr != nil:
		result.Err = waitErr
	}
	return result
}

func stopGroup(command *exec.Cmd, done <-chan error, grace time.Duration) error {
	if command.Process == nil {
		return errors.New("process did not start")
	}
	_ = syscall.Kill(-command.Process.Pid, syscall.SIGTERM)
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case err := <-done:
		// The leader's exit does not prove that its process group is empty.
		// Honour the grace period, then kill any descendant that ignored TERM.
		<-timer.C
		_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		return err
	case <-timer.C:
		_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		return <-done
	}
}
