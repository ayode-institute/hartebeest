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
	"os"
	"path/filepath"
	"testing"
)

func TestDeinitFailureRecordedNotFatal(t *testing.T) {
	fixture := newPreflightTestFixture(t)
	const secret = "de-init-output-must-not-be-recorded"
	writeTestScript(t, fixture.root, "de-init.sh", "printf '%s\n' '"+secret+"'; exit 9\n")
	preparation := prepareTestFixture(t, fixture)

	record, err := Teardown(context.Background(), frozenSummaryForTest(preparation), preparation.Bytes, fixture.options.RunDir, fixture.options)
	requirePreflightRule(t, err, "P9")
	if record.Status != "failed" || record.Rule != "P9" || record.ScriptSHA256 == "" {
		t.Fatalf("de-init result = %+v", record)
	}
	markerPath := filepath.Join(fixture.options.RunDir, deinitMarkerName)
	markerBytes, readErr := os.ReadFile(markerPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	var marker DeinitRecord
	if json.Unmarshal(markerBytes, &marker) != nil || marker.Status != "failed" || marker.Rule != "P9" {
		t.Fatalf("de-init marker = %s", markerBytes)
	}
	if attemptCount(t, preparation.Record.Preparation.Root) != 2 {
		t.Fatalf("de-init did not append its attempt: %d", attemptCount(t, preparation.Record.Preparation.Root))
	}
	events, readErr := os.ReadFile(preparation.Record.Events.Path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !bytes.Contains(events, []byte(" DEINIT ")) || !bytes.Contains(events, []byte(deinitMarkerName)) {
		t.Fatalf("de-init event is missing:\n%s", events)
	}
	for name, data := range map[string][]byte{"marker": markerBytes, "events": events, "attempt": preparation.Bytes} {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatalf("%s retained de-init output text", name)
		}
	}
	// Execution deliberately journals this error without changing its already
	// terminal outcome; the durable failed marker makes that best-effort visible.
}

func TestDeinitRunsOnceAtTerminal(t *testing.T) {
	t.Run("present script", func(t *testing.T) {
		fixture := newPreflightTestFixture(t)
		writeTestScript(t, fixture.root, "de-init.sh", "printf 'ran\\n' >> \"$PWD/deinit-count\"\n")
		preparation := prepareTestFixture(t, fixture)
		countPath := filepath.Join(fixture.root, "deinit-count")
		if _, err := os.Stat(countPath); !os.IsNotExist(err) {
			t.Fatalf("planning ran de-init: %v", err)
		}

		// Verification is the resume boundary. It is not terminal and must not
		// run de-init even when the caller's run context is later canceled.
		if _, err := Verify(context.Background(), frozenSummaryForTest(preparation), preparation.Bytes, fixture.options); err != nil {
			t.Fatalf("Verify: %v", err)
		}
		if _, err := os.Stat(countPath); !os.IsNotExist(err) {
			t.Fatalf("resume verification ran de-init: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		first, err := Teardown(ctx, frozenSummaryForTest(preparation), preparation.Bytes, fixture.options.RunDir, fixture.options)
		if err != nil || first.Status != "completed" {
			t.Fatalf("first terminal de-init = %+v, %v", first, err)
		}
		second, err := Teardown(context.Background(), frozenSummaryForTest(preparation), preparation.Bytes, fixture.options.RunDir, fixture.options)
		if err != nil || second.Status != "skipped" {
			t.Fatalf("repeated terminal de-init = %+v, %v", second, err)
		}
		data, err := os.ReadFile(countPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != "ran\n" {
			t.Fatalf("de-init ran more than once: %q", data)
		}
	})

	t.Run("absent script", func(t *testing.T) {
		fixture := newPreflightTestFixture(t)
		preparation := prepareTestFixture(t, fixture)
		record, err := Teardown(context.Background(), frozenSummaryForTest(preparation), preparation.Bytes, fixture.options.RunDir, fixture.options)
		if err != nil || record.Status != "absent" {
			t.Fatalf("absent de-init = %+v, %v", record, err)
		}
		if _, err := os.Stat(filepath.Join(fixture.options.RunDir, deinitMarkerName)); err != nil {
			t.Fatalf("absent de-init wrote no marker: %v", err)
		}
	})
}
