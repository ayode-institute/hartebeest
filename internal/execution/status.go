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

// ProcessStatus is one process the Klipspringer instance records.
type ProcessStatus struct {
	PID      int   `json:"pid"`
	Alive    bool  `json:"alive"`
	RSSBytes int64 `json:"rssBytes,omitempty"`
	CPUTicks int64 `json:"cpuTicks,omitempty"`
}

// ActiveToolCallStatus is one unclosed tool lifecycle call Klipspringer reports.
type ActiveToolCallStatus struct {
	CallID string `json:"callId"`
	Tool   string `json:"tool,omitempty"`
	Phase  string `json:"phase"`
	TS     string `json:"ts,omitempty"`
}

// KlipspringerStatus is the status contract klipspringer status prints. Agent
// is kept as raw JSON so additive fields from the Blesbok gateway status pass
// through without a second decoder in Hartebeest.
type KlipspringerStatus struct {
	ReadyFile        string                   `json:"readyFile"`
	PID              int                      `json:"pid"`
	SessionID        string                   `json:"sessionID"`
	RunDir           string                   `json:"runDir,omitempty"`
	Model            string                   `json:"model,omitempty"`
	Alive            bool                     `json:"alive"`
	Paused           bool                     `json:"paused"`
	PauseState       string                   `json:"pauseState,omitempty"`
	PausePendingOn   []string                 `json:"pausePendingOn,omitempty"`
	ControlState     string                   `json:"controlState,omitempty"`
	ControlPendingOn []string                 `json:"controlPendingOn,omitempty"`
	ControlAuditPath string                   `json:"controlAuditPath,omitempty"`
	Processes        map[string]ProcessStatus `json:"processes,omitempty"`
	ToolsPath        string                   `json:"toolsPath,omitempty"`
	ToolsError       string                   `json:"toolsError,omitempty"`
	ActiveToolCalls  []ActiveToolCallStatus   `json:"activeToolCalls,omitempty"`
	Agent            json.RawMessage          `json:"agent,omitempty"`
	AgentError       string                   `json:"agentError,omitempty"`
}

// InstanceStatusOptions names one live instance by ready file or run.
type InstanceStatusOptions struct {
	RunDir       string
	ReadyFile    string
	StepID       string
	Klipspringer string
}

// InstanceStatusReport combines the route journal position of a live step with
// the Klipspringer status of the process and its Blesbok gateway.
type InstanceStatusReport struct {
	ReadyFile         string              `json:"readyFile"`
	StepID            string              `json:"stepId"`
	RunDir            string              `json:"runDir"`
	State             string              `json:"state,omitempty"`
	Agent             string              `json:"agent,omitempty"`
	Outcome           string              `json:"outcome,omitempty"`
	Reason            string              `json:"reason,omitempty"`
	Klipspringer      *KlipspringerStatus `json:"klipspringer,omitempty"`
	KlipspringerError string              `json:"klipspringerError,omitempty"`
}

// InstanceStatus reports one live instance's route position and its
// Klipspringer/Blesbok status. It is read-only. A Klipspringer refusal is
// carried in the report's KlipspringerError field so a status collector can
// still show what Hartebeest knows.
func InstanceStatus(ctx context.Context, options InstanceStatusOptions) (*InstanceStatusReport, error) {
	if strings.TrimSpace(options.ReadyFile) == "" {
		return nil, fmt.Errorf("%w: status needs a ready file", ErrExecution)
	}
	if !filepath.IsAbs(options.ReadyFile) || filepath.Clean(options.ReadyFile) != options.ReadyFile {
		return nil, fmt.Errorf("%w: ready file %q must be a clean absolute path", ErrExecution, options.ReadyFile)
	}
	live, err := readyInstance(options.ReadyFile, options.StepID)
	if err != nil {
		return nil, err
	}
	runDir := strings.TrimSpace(options.RunDir)
	if runDir == "" {
		dir := filepath.Dir(live.ReadyFile)
		if filepath.Base(filepath.Dir(dir)) == "steps" {
			dir = filepath.Dir(filepath.Dir(dir))
		}
		runDir = dir
	}
	runDir, err = filepath.Abs(runDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrExecution, err)
	}
	report := &InstanceStatusReport{ReadyFile: live.ReadyFile, StepID: live.StepID, RunDir: runDir}
	if journal, readErr := OpenJournalRead(filepath.Join(runDir, "journal.jsonl")); readErr == nil {
		for index := len(journal.Entries()) - 1; index >= 0; index-- {
			entry := journal.Entries()[index]
			if entry.State == "" && entry.StepID == "" {
				continue
			}
			if entry.StepID == live.StepID {
				report.State, report.Agent, report.Outcome, report.Reason = entry.State, entry.Agent, entry.Outcome, entry.Reason
				break
			}
			if report.State == "" && entry.State != "" {
				report.State, report.Agent, report.Outcome, report.Reason = entry.State, entry.Agent, entry.Outcome, entry.Reason
			}
		}
	}
	binary := defaultName(options.Klipspringer, "klipspringer")
	command := exec.CommandContext(ctx, binary, "status", "--ready-file", live.ReadyFile)
	var out, errOut bytes.Buffer
	command.Stdout = &out
	command.Stderr = &errOut
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		detail := strings.TrimSpace(errOut.String())
		if detail == "" {
			detail = err.Error()
		}
		report.KlipspringerError = detail
		return report, nil
	}
	var status KlipspringerStatus
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &status); err != nil {
		report.KlipspringerError = fmt.Sprintf("klipspringer status answered with %q", strings.TrimSpace(out.String()))
		return report, nil
	}
	report.Klipspringer = &status
	return report, nil
}
