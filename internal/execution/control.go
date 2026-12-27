// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// ControlOptions is one pause/resume invocation.
type ControlOptions struct {
	RunDir       string
	ReadyFile    string
	StepID       string
	Klipspringer string
}

// ControlResult is what pause/resume reports after Klipspringer answers.
type ControlResult struct {
	StepID    string
	Instance  string
	SessionID string
	Paused    bool
}

// Pause holds the live step instance whose ready file the run names at its next
// response/tool boundary. The process is not frozen.
func Pause(ctx context.Context, options ControlOptions) (*ControlResult, error) {
	return setPaused(ctx, options, false, true)
}

// Resume releases a pause on the live step instance the run names.
func Resume(ctx context.Context, options ControlOptions) (*ControlResult, error) {
	return setPaused(ctx, options, false, false)
}

// PauseReadyFile pauses the instance named by a ready file, which may be a
// route step (<run>/steps/<step>/ready.json) or a plan's launch (<run>/ready.json).
func PauseReadyFile(ctx context.Context, options ControlOptions) (*ControlResult, error) {
	return setPaused(ctx, options, true, true)
}

// ResumeReadyFile resumes the instance named by a ready file.
func ResumeReadyFile(ctx context.Context, options ControlOptions) (*ControlResult, error) {
	return setPaused(ctx, options, true, false)
}

func setPaused(ctx context.Context, options ControlOptions, readyFile, paused bool) (*ControlResult, error) {
	live, err := controlTarget(options, readyFile)
	if err != nil {
		return nil, err
	}
	action := "resume"
	expected := false
	if paused {
		action = "pause"
		expected = true
	}
	binary := defaultName(options.Klipspringer, "klipspringer")
	command := exec.CommandContext(ctx, binary, action, "--ready-file", live.ReadyFile)
	var out, errOut bytes.Buffer
	command.Stdout = &out
	command.Stderr = &errOut
	if err := command.Run(); err != nil {
		detail := strings.TrimSpace(errOut.String())
		if detail == "" {
			detail = err.Error()
		}
		return nil, fmt.Errorf("%w: klipspringer %s refused: %s", ErrExecution, action, detail)
	}
	var response struct {
		Paused *bool `json:"paused"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &response); err != nil || response.Paused == nil {
		return nil, fmt.Errorf("%w: klipspringer %s answered with %q", ErrExecution, action, strings.TrimSpace(out.String()))
	}
	if *response.Paused != expected {
		return nil, fmt.Errorf("%w: klipspringer %s answered paused=%t", ErrExecution, action, *response.Paused)
	}
	return &ControlResult{
		StepID: live.StepID, Instance: filepath.Base(filepath.Dir(live.ReadyFile)),
		SessionID: live.SessionID, Paused: *response.Paused,
	}, nil
}

func controlTarget(options ControlOptions, readyFile bool) (instance, error) {
	if readyFile {
		if strings.TrimSpace(options.ReadyFile) == "" {
			return instance{}, fmt.Errorf("%w: pause/resume needs a ready file", ErrExecution)
		}
		if !filepath.IsAbs(options.ReadyFile) || filepath.Clean(options.ReadyFile) != options.ReadyFile {
			return instance{}, fmt.Errorf("%w: ready file %q must be a clean absolute path", ErrExecution, options.ReadyFile)
		}
		return readyInstance(options.ReadyFile, options.StepID)
	}
	if strings.TrimSpace(options.RunDir) == "" {
		return instance{}, fmt.Errorf("%w: pause/resume needs a run directory", ErrExecution)
	}
	directory, err := filepath.Abs(options.RunDir)
	if err != nil {
		return instance{}, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	return liveInstance(directory)
}
