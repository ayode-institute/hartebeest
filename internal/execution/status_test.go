// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func statusRunFixture(t *testing.T, script string) (string, string, string, string) {
	t.Helper()
	runDir := t.TempDir()
	stepDir := filepath.Join(runDir, "steps", "planned-1")
	if err := os.MkdirAll(stepDir, 0o700); err != nil {
		t.Fatal(err)
	}
	readyPath := filepath.Join(stepDir, "ready.json")
	ready, _ := json.Marshal(map[string]any{
		"url": "http://127.0.0.1:1", "sessionID": "ses_status", "pid": os.Getpid(),
	})
	if err := os.WriteFile(readyPath, ready, 0o600); err != nil {
		t.Fatal(err)
	}
	journal, err := OpenJournal(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Append(Entry{
		RunID: "run-status", StepID: "planned-1", State: "planned", Agent: "agent-planning",
		Outcome: "completed", At: time.Now().UTC().Format(time.RFC3339Nano),
	}); err != nil {
		t.Fatal(err)
	}
	journal.Close()
	argsPath := filepath.Join(t.TempDir(), "args.txt")
	binary := filepath.Join(t.TempDir(), "klipspringer")
	body := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsPath + "\n" + script + "\n"
	if err := os.WriteFile(binary, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return runDir, readyPath, binary, argsPath
}

func TestInstanceStatusCombinesJournalKlipspringerAndAgent(t *testing.T) {
	runDir, ready, binary, argsPath := statusRunFixture(t, `printf '{"readyFile":"%s","pid":42,"sessionID":"ses_status","alive":true,"paused":true,"pauseState":"pending","pausePendingOn":["modelRequest"],"controlState":"pause-requested","controlPendingOn":["modelRequest"],"controlAuditPath":"/telemetry/control-events.jsonl","activeToolCalls":[{"callId":"c1","tool":"shell","phase":"start"}],"agent":{"state":"paused","verdict":"paused","paused":true,"activeRequests":1}}\n' "$3"`)
	report, err := InstanceStatus(context.Background(), InstanceStatusOptions{
		RunDir: runDir, ReadyFile: ready, Klipspringer: binary,
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.StepID != "planned-1" || report.State != "planned" || report.Agent != "agent-planning" || report.Outcome != "completed" {
		t.Fatalf("report = %+v", report)
	}
	if report.Klipspringer == nil || !report.Klipspringer.Alive || !report.Klipspringer.Paused || report.Klipspringer.SessionID != "ses_status" {
		t.Fatalf("klipspringer = %+v", report.Klipspringer)
	}
	if report.Klipspringer.PauseState != "pending" || len(report.Klipspringer.PausePendingOn) != 1 || report.Klipspringer.PausePendingOn[0] != "modelRequest" ||
		len(report.Klipspringer.ActiveToolCalls) != 1 || report.Klipspringer.ActiveToolCalls[0].CallID != "c1" {
		t.Fatalf("pause classification = %+v", report.Klipspringer)
	}
	if report.Klipspringer.ControlState != "pause-requested" || len(report.Klipspringer.ControlPendingOn) != 1 ||
		report.Klipspringer.ControlPendingOn[0] != "modelRequest" || report.Klipspringer.ControlAuditPath != "/telemetry/control-events.jsonl" {
		t.Fatalf("control state = %+v", report.Klipspringer)
	}
	var agent map[string]any
	if err := json.Unmarshal(report.Klipspringer.Agent, &agent); err != nil || agent["verdict"] != "paused" {
		t.Fatalf("agent = %s (%v)", report.Klipspringer.Agent, err)
	}
	args, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(strings.Fields(string(args)), " "); got != "status --ready-file "+ready {
		t.Fatalf("klipspringer args = %q", got)
	}
}

func TestInstanceStatusCarriesAKlipspringerRefusal(t *testing.T) {
	runDir, ready, _, _ := statusRunFixture(t, `exit 0`)
	binary := filepath.Join(t.TempDir(), "klipspringer")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\necho status refused >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	report, err := InstanceStatus(context.Background(), InstanceStatusOptions{
		RunDir: runDir, ReadyFile: ready, Klipspringer: binary,
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Klipspringer != nil || !strings.Contains(report.KlipspringerError, "status refused") {
		t.Fatalf("report = %+v", report)
	}
}

func TestInstanceStatusRefusesAnInvalidReadyFile(t *testing.T) {
	if _, err := InstanceStatus(context.Background(), InstanceStatusOptions{ReadyFile: "relative.json"}); err == nil {
		t.Fatal("a relative ready file was accepted")
	}
}
