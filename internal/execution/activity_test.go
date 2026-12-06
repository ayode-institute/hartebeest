// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeSegment(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	body := ""
	for _, line := range lines {
		body += line + "\n"
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A partial final line is a line the writer has not finished. Reporting its time
// would be reporting a moment that has not happened yet.
func TestNewestRecordTimeSkipsAPartialLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s0001.jsonl")
	writeSegment(t, path,
		`{"time":"2026-12-05T01:00:00Z","collection":"attempts"}`,
		`{"time":"2026-12-05T01:02:00.5Z","collection":"streams"}`,
		`{"time":"2026-12-05T01:0`)
	at := newestRecordTime(path)
	want, _ := time.Parse(time.RFC3339Nano, "2026-12-05T01:02:00.5Z")
	if !at.Equal(want) {
		t.Fatalf("newest record: %v, want %v", at, want)
	}
}

// The newest segment is the last one written; an empty newest segment must fall
// back to the one before it rather than reporting nothing.
func TestGatewayActivityReadsTheNewestSegment(t *testing.T) {
	traceDir := t.TempDir()
	writeSegment(t, filepath.Join(traceDir, "journal", "sa.jsonl"),
		`{"time":"2026-12-05T02:00:00Z"}`)
	writeSegment(t, filepath.Join(traceDir, "journal", "sb.jsonl"))
	activity := gatewayActivity(traceDir)
	if activity == nil {
		t.Fatal("no activity reader for a trace directory")
	}
	at := activity(context.Background())
	want, _ := time.Parse(time.RFC3339Nano, "2026-12-05T02:00:00Z")
	if !at.Equal(want) {
		t.Fatalf("activity: %v, want %v", at, want)
	}
}

func TestGatewayActivityIsAbsentWithoutATraceDirectory(t *testing.T) {
	if gatewayActivity("") != nil {
		t.Fatal("an empty trace directory produced a reader")
	}
	if at := gatewayActivity(filepath.Join(t.TempDir(), "missing"))(context.Background()); !at.IsZero() {
		t.Fatalf("a missing journal reported a time: %v", at)
	}
}
