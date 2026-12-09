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
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// activityTailBytes bounds the tail read. A journal line is a few kilobytes; the
// newest few are enough to find the last record's time.
const activityTailBytes = 32 << 10

// gatewayActivity reports the newest moment the gateway recorded a provider
// frame, read from the tail of the newest journal segment.
//
// This is the signal the reply reader cannot get from the session API. The
// message snapshot serves a stub while a turn is in flight — flat for four
// minutes measured, and eight minutes in another case — so a working turn and a
// dead session are indistinguishable there. A gateway frame is written as each
// token arrives, including the tool-argument deltas that took a review past its
// twenty-minute window.
//
// A frame is transport liveness, not progress: keep-alives count too. That is
// the right reading — the connection is alive — and a step that is alive but not
// progressing is the nudge's business, not the reader's.
func gatewayActivity(traceDir string) func(context.Context) time.Time {
	if strings.TrimSpace(traceDir) == "" {
		return nil
	}
	journalDir := filepath.Join(traceDir, "journal")
	return func(context.Context) time.Time {
		names, err := os.ReadDir(journalDir)
		if err != nil {
			return time.Time{}
		}
		segments := make([]string, 0, len(names))
		for _, entry := range names {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".jsonl") {
				segments = append(segments, entry.Name())
			}
		}
		if len(segments) == 0 {
			return time.Time{}
		}
		sort.Strings(segments)
		for index := len(segments) - 1; index >= 0; index-- {
			if at := newestRecordTime(filepath.Join(journalDir, segments[index])); !at.IsZero() {
				return at
			}
		}
		return time.Time{}
	}
}

// newestRecordTime reads the last complete line of one segment and returns its
// `time`. A partially written final line is skipped, because a reader that
// mistook a half line for the newest record would report the wrong moment in
// either direction.
func newestRecordTime(path string) time.Time {
	file, err := os.Open(path)
	if err != nil {
		return time.Time{}
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() == 0 {
		return time.Time{}
	}
	size := info.Size()
	length := int64(activityTailBytes)
	if size < length {
		length = size
	}
	buffer := make([]byte, length)
	if _, err := file.ReadAt(buffer, size-length); err != nil {
		return time.Time{}
	}
	lines := bytes.Split(buffer, []byte{'\n'})
	for index := len(lines) - 1; index >= 0; index-- {
		line := bytes.TrimSpace(lines[index])
		if len(line) == 0 || line[0] != '{' || line[len(line)-1] != '}' {
			continue
		}
		var record struct {
			Time string `json:"time"`
		}
		if json.Unmarshal(line, &record) != nil || record.Time == "" {
			continue
		}
		if at, err := time.Parse(time.RFC3339Nano, record.Time); err == nil {
			return at
		}
	}
	return time.Time{}
}
