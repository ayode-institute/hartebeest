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
)

func controlFixture(t *testing.T, response string) (string, string, string, string) {
	t.Helper()
	runDir := t.TempDir()
	stepDir := filepath.Join(runDir, "steps", "planned-1")
	if err := os.MkdirAll(stepDir, 0o700); err != nil {
		t.Fatal(err)
	}
	readyPath := filepath.Join(stepDir, "ready.json")
	ready, _ := json.Marshal(map[string]any{
		"url": "http://127.0.0.1:1", "sessionID": "ses_live", "pid": os.Getpid(),
	})
	if err := os.WriteFile(readyPath, ready, 0o600); err != nil {
		t.Fatal(err)
	}
	argsPath := filepath.Join(t.TempDir(), "args.txt")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsPath + "\n" + response + "\n"
	binary := filepath.Join(t.TempDir(), "klipspringer")
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return runDir, readyPath, binary, argsPath
}

func TestPauseAndResumeDriveTheLiveInstanceReadyFile(t *testing.T) {
	runDir, readyPath, binary, argsPath := controlFixture(t, `
case "$1" in
  pause) printf '{"paused":true}\n' ;;
  resume) printf '{"paused":false}\n' ;;
  *) exit 9 ;;
esac`)
	paused, err := Pause(context.Background(), ControlOptions{RunDir: runDir, Klipspringer: binary})
	if err != nil {
		t.Fatalf("pause: %v", err)
	}
	if paused.StepID != "planned-1" || paused.SessionID != "ses_live" || !paused.Paused {
		t.Fatalf("pause result = %+v", paused)
	}
	body, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(strings.Fields(string(body)), " "); got != "pause --ready-file "+readyPath {
		t.Fatalf("klipspringer pause args = %q", got)
	}

	resumed, err := ResumeReadyFile(context.Background(), ControlOptions{ReadyFile: readyPath, Klipspringer: binary})
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if resumed.StepID != "planned-1" || resumed.SessionID != "ses_live" || resumed.Paused {
		t.Fatalf("resume result = %+v", resumed)
	}
	body, err = os.ReadFile(argsPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(strings.Fields(string(body)), " "); got != "resume --ready-file "+readyPath {
		t.Fatalf("klipspringer resume args = %q", got)
	}
}

func TestPauseRefusesWithoutALiveInstance(t *testing.T) {
	runDir, readyPath, binary, _ := controlFixture(t, `printf '{"paused":true}\n'`)
	if err := os.Remove(readyPath); err != nil {
		t.Fatal(err)
	}
	if _, err := Pause(context.Background(), ControlOptions{RunDir: runDir, Klipspringer: binary}); err == nil || !strings.Contains(err.Error(), "no live step instance") {
		t.Fatalf("a stopped run accepted a pause: %v", err)
	}
}

func TestPauseReportsAKlipspringerRefusal(t *testing.T) {
	_, readyPath, _, _ := controlFixture(t, `exit 0`)
	binary := filepath.Join(t.TempDir(), "klipspringer")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\necho refused >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := PauseReadyFile(context.Background(), ControlOptions{ReadyFile: readyPath, Klipspringer: binary})
	if err == nil || !strings.Contains(err.Error(), "klipspringer pause refused: refused") {
		t.Fatalf("refusal = %v", err)
	}
}

func TestPauseRefusesAnAnswerThatDoesNotConfirmTheState(t *testing.T) {
	_, readyPath, binary, _ := controlFixture(t, `printf '{"paused":false}\n'`)
	_, err := PauseReadyFile(context.Background(), ControlOptions{ReadyFile: readyPath, Klipspringer: binary})
	if err == nil || !strings.Contains(err.Error(), "answered paused=false") {
		t.Fatalf("mismatched answer = %v", err)
	}
}
