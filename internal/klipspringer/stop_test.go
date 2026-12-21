// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package klipspringer

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// A ready file outlives its process, so identity is the command line, not the
// pid's existence. These tests run a real shell whose argv names it as a
// Klipspringer run.
func TestIsSupervisorAndStop(t *testing.T) {
	script := `trap 'exit 0' INT; while :; do sleep 0.1; done`
	envelope := filepath.Join(t.TempDir(), "launch.json")
	command := exec.Command("/bin/sh", "-c", script)
	command.Args = []string{"klipspringer", "-c", script, "run", "--run-config", envelope}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { finished <- command.Wait() }()
	time.Sleep(200 * time.Millisecond)

	if !SupervisorFor(command.Process.Pid, envelope, "klipspringer") {
		raw, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", command.Process.Pid))
		t.Fatalf("pid %d was not recognised as the run for %s: %q", command.Process.Pid, envelope, raw)
	}
	if SupervisorFor(command.Process.Pid, envelope+".other", "klipspringer") {
		t.Fatal("a different run-config was accepted")
	}
	outcome, message := Stop(command.Process.Pid, 3*time.Second, false)
	if outcome != "stopped" {
		t.Fatalf("stop = %s %s", outcome, message)
	}
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("the supervisor did not exit after SIGINT")
	}
}

func TestIsSupervisorRejectsAnOrdinaryProcess(t *testing.T) {
	command := exec.Command("/bin/sleep", "30")
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = command.Process.Kill()
		_, _ = command.Process.Wait()
	}()
	if SupervisorFor(command.Process.Pid, "/run/launch.json", "klipspringer") {
		t.Fatalf("pid %d was mistaken for a Klipspringer", command.Process.Pid)
	}
}
