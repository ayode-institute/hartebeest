// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package preflight

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestEventsLogRefusals(t *testing.T) {
	t.Run("absent log is seeded and appended", func(t *testing.T) {
		fixture := newPreflightTestFixture(t)
		first := prepareTestFixture(t, fixture)
		if first.Record.Events.Action != "seeded" {
			t.Fatalf("events action = %q", first.Record.Events.Action)
		}
		fixture.options.RunID = "run-2"
		second := prepareTestFixture(t, fixture)
		if second.Record.Events.Action != "existing" {
			t.Fatalf("second events action = %q", second.Record.Events.Action)
		}
		data, err := os.ReadFile(first.Record.Events.Path)
		if err != nil {
			t.Fatal(err)
		}
		header := []byte(eventsHeader(fixture.options.IssueRef))
		if !bytes.HasPrefix(data, header) || bytes.Count(data, []byte(" PREPARED ")) != 2 {
			t.Fatalf("event log was not preserved and appended:\n%s", data)
		}
	})
	t.Run("header mismatch", func(t *testing.T) {
		fixture := newPreflightTestFixture(t)
		layout, err := resolveLayout(fixture.options)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, layout.eventsPath, []byte("# wrong issue\n"), 0o600)
		_, err = Prepare(context.Background(), fixture.options)
		requirePreflightRule(t, err, "P7")
	})
	t.Run("symlink", func(t *testing.T) {
		fixture := newPreflightTestFixture(t)
		layout, err := resolveLayout(fixture.options)
		if err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "events.log")
		writeTestFile(t, target, []byte(eventsHeader(fixture.options.IssueRef)), 0o600)
		if err := os.MkdirAll(filepath.Dir(layout.eventsPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, layout.eventsPath); err != nil {
			t.Fatal(err)
		}
		_, err = Prepare(context.Background(), fixture.options)
		requirePreflightRule(t, err, "P7")
	})
}
