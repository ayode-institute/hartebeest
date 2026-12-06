// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"os"
	"path/filepath"
	"testing"
)

// The plan records the programs it was validated against. A resume reads them
// back rather than trusting the PATH: on this host two `opencode` installs
// answer to that name, and the one PATH resolves is not the one klipspringer
// supports.
func TestRecordedLaunchReadsThePlan(t *testing.T) {
	runDir := t.TempDir()
	document := `{"version":1,"options":{"opencode":"/usr/local/bin/opencode","blesbok":"/opt/blesbok","provider-id":"blesbok","report":"/state/report.json"},"parameters":{}}`
	if err := os.WriteFile(filepath.Join(runDir, "launch.json"), []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	record, err := RecordedLaunch(runDir)
	if err != nil {
		t.Fatalf("recorded launch: %v", err)
	}
	if record.OpenCode != "/usr/local/bin/opencode" || record.Blesbok != "/opt/blesbok" ||
		record.ProviderID != "blesbok" || record.Report != "/state/report.json" {
		t.Fatalf("recorded launch = %+v", record)
	}
}

// A run directory with no launch record is not an error: the caller keeps its own
// defaults. Refusing here would make a plan written before this record existed
// unresumable.
func TestRecordedLaunchWithoutARecordIsEmpty(t *testing.T) {
	record, err := RecordedLaunch(t.TempDir())
	if err != nil {
		t.Fatalf("a missing record refused: %v", err)
	}
	if record != (LaunchRecord{}) {
		t.Fatalf("a missing record produced %+v", record)
	}
}

// A record that exists and cannot be read is refused: guessing what a corrupt
// plan meant is worse than saying it cannot be read.
func TestRecordedLaunchRefusesAnUnreadableRecord(t *testing.T) {
	runDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(runDir, "launch.json"), []byte(`{"version":1,`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordedLaunch(runDir); err == nil {
		t.Fatal("an unreadable launch record was accepted")
	}
}
