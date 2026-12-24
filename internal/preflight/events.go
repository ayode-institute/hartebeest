// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package preflight

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const eventsFormatLine = "# Append-only. Format: <UTC RFC3339> <KIND> <source>: <event> | evidence=<pointer>"
const eventsAppendOnlyLine = "# Do not rewrite prior entries; append a new line for later facts."

func eventsHeader(issueRef string) string {
	return fmt.Sprintf("# Issue event log — %s\n%s\n%s\n\n", issueRef, eventsFormatLine, eventsAppendOnlyLine)
}

// prepareEvents seeds an absent log once, or validates the exact existing
// prefix without moving, rewriting or reformatting any existing bytes.
func prepareEvents(path, issueRef string) (EventsRecord, error) {
	record := EventsRecord{Path: path}
	if strings.TrimSpace(path) == "" || strings.ContainsAny(issueRef, "\r\n") {
		return record, refuse("P7", "events.log path and issue reference must be non-empty single-line values")
	}
	header := eventsHeader(issueRef)
	record.HeaderSHA256 = digestBytes([]byte(header))
	record.PrefixBytes = int64(len(header))

	info, err := os.Lstat(path)
	switch {
	case err == nil:
		record.Action = "existing"
		if err := validateEventsFile(path, info, header); err != nil {
			return record, err
		}
		return record, nil
	case !os.IsNotExist(err):
		return record, refuse("P7", "inspect events.log: %v", err)
	}

	parent := filepath.Dir(path)
	if parentInfo, statErr := os.Stat(parent); statErr == nil && (!parentInfo.IsDir() || parentInfo.Mode().Perm()&0o222 == 0) {
		return record, refuse("P10", "events.log parent is not a writable directory: %s", parent)
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return record, refuse("P10", "create events.log parent: %v", err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if os.IsExist(err) {
		record.Action = "existing"
		info, statErr := os.Lstat(path)
		if statErr != nil {
			return record, refuse("P7", "inspect concurrently created events.log: %v", statErr)
		}
		if err := validateEventsFile(path, info, header); err != nil {
			return record, err
		}
		return record, nil
	}
	if err != nil {
		return record, refuse("P10", "create events.log: %v", err)
	}
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		return record, refuse("P10", "set events.log mode: %v", err)
	}
	writeErr := writeAll(file, []byte(header))
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return record, refuse("P10", "seed events.log: %v", err)
	}
	record.Action = "seeded"
	return record, nil
}

func validateEventsFile(path string, info os.FileInfo, header string) error {
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return refuse("P7", "events.log must be a regular, non-symlink file: %s", path)
	}
	if info.Mode().Perm()&0o444 == 0 {
		return refuse("P7", "events.log is not readable: %s", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return refuse("P7", "open events.log for reading: %v", err)
	}
	prefix := make([]byte, len(header))
	read, readErr := io.ReadFull(file, prefix)
	closeErr := file.Close()
	if readErr != nil || closeErr != nil {
		return refuse("P7", "%s", eventsHeaderRefusal(path, header, string(prefix[:read])))
	}
	if string(prefix) != header {
		return refuse("P7", "%s", eventsHeaderRefusal(path, header, string(prefix)))
	}
	if info.Mode().Perm()&0o222 == 0 {
		return refuse("P7", "events.log is not writable: %s", path)
	}
	appendFile, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return refuse("P7", "open events.log for appending: %v", err)
	}
	if err := appendFile.Close(); err != nil {
		return refuse("P7", "close events.log writability check: %v", err)
	}
	return nil
}

func eventsHeaderRefusal(path, expected, actual string) string {
	return fmt.Sprintf("events.log header mismatch at %s: expected first line %q, actual first line %q", path, firstLine(expected), firstLine(actual))
}

func firstLine(value string) string {
	line, _, _ := strings.Cut(value, "\n")
	return line
}

// appendEvent appends exactly one plain-text row. Event descriptions and
// evidence are supplied by preflight itself, never from environment values or
// captured command output.
func appendEvent(path, kind, event, evidence string, options Options) error {
	if _, err := prepareEvents(path, options.IssueRef); err != nil {
		return err
	}
	if strings.ContainsAny(kind, "\r\n") || strings.ContainsAny(event, "\r\n") || strings.ContainsAny(evidence, "\r\n") {
		return refuse("P7", "event kind, description and evidence must be single-line values")
	}
	switch kind {
	case "PREPARED", "FAILURE", "DEINIT":
	default:
		return refuse("P7", "unsupported preflight event kind %q", kind)
	}
	if evidence == "" {
		return refuse("P7", "event evidence is empty")
	}
	absoluteEvidence, err := filepath.Abs(evidence)
	if err != nil {
		return refuse("P10", "resolve event evidence: %v", err)
	}
	row := fmt.Sprintf("%s %s preflight: %s | evidence=%s\n", utcNow(options).Format(time.RFC3339), kind, event, filepath.Clean(absoluteEvidence))
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return refuse("P7", "open events.log for event append: %v", err)
	}
	writeErr := writeAll(file, []byte(row))
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return refuse("P10", "append events.log row: %v", err)
	}
	return nil
}

func writeAll(writer io.Writer, data []byte) error {
	for len(data) > 0 {
		written, err := writer.Write(data)
		if err != nil {
			return err
		}
		if written <= 0 {
			return io.ErrShortWrite
		}
		data = data[written:]
	}
	return nil
}
