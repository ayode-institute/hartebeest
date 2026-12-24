// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package preflight

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ayode-institute/hartebeest/internal/lifecycle"
)

const MaxPreparationRecordBytes = 1 << 20

type ScriptRecord struct {
	Name    string `json:"name"`
	Present bool   `json:"present"`
	Path    string `json:"path"`
	Mode    string `json:"mode,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
	Bytes   int64  `json:"bytes,omitempty"`
}

type EnvironmentValue struct {
	Name         string `json:"name"`
	SHA256       string `json:"sha256,omitempty"`
	BeforeSHA256 string `json:"beforeSha256,omitempty"`
	Bytes        int64  `json:"bytes"`
}

type EnvironmentRecord struct {
	BeforeSHA256 string             `json:"beforeSha256"`
	HarnessNames []string           `json:"harnessNames,omitempty"`
	Added        []EnvironmentValue `json:"added,omitempty"`
	Changed      []EnvironmentValue `json:"changed,omitempty"`
	Unset        []EnvironmentValue `json:"unset,omitempty"`
	Refused      []string           `json:"refused,omitempty"`
	DeltaSHA256  string             `json:"deltaSha256"`
}

type SourceRecord struct {
	Path    string `json:"path"`
	SHA256  string `json:"sha256"`
	Tracked bool   `json:"tracked"`
	Clean   bool   `json:"clean"`
}

type ConfigRecord struct {
	Path           string         `json:"path"`
	SHA256         string         `json:"sha256"`
	Bytes          int64          `json:"bytes"`
	Source         string         `json:"source"`
	Tracked        bool           `json:"tracked"`
	Clean          bool           `json:"clean"`
	ManifestPath   string         `json:"manifestPath,omitempty"`
	ManifestSHA256 string         `json:"manifestSha256,omitempty"`
	Sources        []SourceRecord `json:"sources,omitempty"`
	SourcesSHA256  string         `json:"sourcesSha256,omitempty"`
}

type IndexRecord struct {
	Home        string `json:"home"`
	HomeSource  string `json:"homeSource"`
	IndexPath   string `json:"indexPath"`
	IndexSHA256 string `json:"indexSha256"`
	IndexCommit string `json:"indexCommit"`
	Built       bool   `json:"built,omitempty"`
	Refreshed   bool   `json:"refreshed,omitempty"`
}

type ProviderRecord struct {
	Status string   `json:"status"`
	Detail string   `json:"detail"`
	Digest string   `json:"digest"`
	Tools  []string `json:"tools,omitempty"`
}

type MCPRecord struct {
	Servers []MCPServerRecord `json:"servers"`
}

type MCPServerRecord struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Version    string `json:"version,omitempty"`
	Address    string `json:"address"`
	DurationMS int64  `json:"durationMs"`
	Digest     string `json:"digest"`
}

type EventsRecord struct {
	Path         string `json:"path"`
	Action       string `json:"action"`
	HeaderSHA256 string `json:"headerSha256"`
	PrefixBytes  int64  `json:"prefixBytes"`
}

type CommandRecord struct {
	Name       string           `json:"name"`
	Argv       []string         `json:"argv"`
	Status     int              `json:"status"`
	TimedOut   bool             `json:"timedOut,omitempty"`
	Canceled   bool             `json:"canceled,omitempty"`
	DurationMS int64            `json:"durationMs"`
	Stdout     lifecycle.Output `json:"stdout"`
	Stderr     lifecycle.Output `json:"stderr"`
}

type DeinitRecord struct {
	ScriptSHA256 string           `json:"scriptSha256,omitempty"`
	Status       string           `json:"status,omitempty"`
	Rule         string           `json:"rule,omitempty"`
	Reason       string           `json:"reason,omitempty"`
	DurationMS   int64            `json:"durationMs,omitempty"`
	Stdout       lifecycle.Output `json:"stdout,omitempty"`
	Stderr       lifecycle.Output `json:"stderr,omitempty"`
}

type FailureRecord struct {
	Kind    string `json:"kind"`
	Rule    string `json:"rule"`
	Message string `json:"message"`
}

type PreparationLayout struct {
	Root     string `json:"root"`
	LockPath string `json:"lockPath"`
}

type Record struct {
	Version     int               `json:"version"`
	Kind        string            `json:"kind"`
	RunID       string            `json:"runId"`
	IssueRef    string            `json:"issueRef"`
	Worktree    string            `json:"worktree"`
	Head        string            `json:"head"`
	StartedAt   string            `json:"startedAt"`
	ElapsedMS   int64             `json:"elapsedMs"`
	Attempt     int               `json:"attempt"`
	Preparation PreparationLayout `json:"preparation"`
	Scripts     []ScriptRecord    `json:"scripts"`
	Environment EnvironmentRecord `json:"environment"`
	Config      ConfigRecord      `json:"config"`
	Puku        IndexRecord       `json:"puku"`
	Provider    ProviderRecord    `json:"provider"`
	MCP         MCPRecord         `json:"mcp"`
	Events      EventsRecord      `json:"events"`
	Commands    []CommandRecord   `json:"commands,omitempty"`
	Deinit      DeinitRecord      `json:"deinit"`
	Failure     *FailureRecord    `json:"failure,omitempty"`
	Notes       []string          `json:"notes,omitempty"`
}

type Summary struct {
	Version                 int    `json:"version"`
	RecordPath              string `json:"recordPath"`
	RecordSHA256            string `json:"recordSha256"`
	RecordBytes             int64  `json:"recordBytes"`
	Worktree                string `json:"worktree"`
	Head                    string `json:"head"`
	ConfigPath              string `json:"configPath"`
	ConfigSHA256            string `json:"configSha256"`
	EnvironmentScriptSHA256 string `json:"environmentScriptSha256,omitempty"`
	InitScriptSHA256        string `json:"initScriptSha256,omitempty"`
	DeinitScriptSHA256      string `json:"deinitScriptSha256,omitempty"`
	DeltaSHA256             string `json:"deltaSha256"`
	PukuHome                string `json:"pukuHome"`
	PukuHomeSource          string `json:"pukuHomeSource"`
	IndexPath               string `json:"indexPath"`
	IndexSHA256             string `json:"indexSha256"`
	IndexCommit             string `json:"indexCommit"`
	EventsPath              string `json:"eventsPath"`
	StartedAt               string `json:"startedAt"`
}

type Preparation struct {
	Summary Summary
	Record  Record
	Bytes   []byte
	Delta   *lifecycle.Delta
}

func summaryFor(record Record) Summary {
	summary := Summary{
		Version: 1, Worktree: record.Worktree, Head: record.Head,
		ConfigPath: record.Config.Path, ConfigSHA256: record.Config.SHA256,
		DeltaSHA256: record.Environment.DeltaSHA256,
		PukuHome:    record.Puku.Home, PukuHomeSource: record.Puku.HomeSource,
		IndexPath: record.Puku.IndexPath, IndexSHA256: record.Puku.IndexSHA256,
		IndexCommit: record.Puku.IndexCommit, EventsPath: record.Events.Path,
		StartedAt: record.StartedAt,
	}
	for _, script := range record.Scripts {
		switch script.Name {
		case lifecycle.EnvironmentScript:
			summary.EnvironmentScriptSHA256 = script.SHA256
		case lifecycle.InitScript:
			summary.InitScriptSHA256 = script.SHA256
		case lifecycle.DeinitScript:
			summary.DeinitScriptSHA256 = script.SHA256
		}
	}
	return summary
}

func marshalRecord(record *Record) ([]byte, error) {
	encoded, err := json.Marshal(record)
	if err != nil {
		return nil, refuse("P10", "encode preparation record: %v", err)
	}
	encoded = append(encoded, '\n')
	if len(encoded) > MaxPreparationRecordBytes {
		return nil, refuse("P10", "preparation record is %d bytes; the limit is %d", len(encoded), MaxPreparationRecordBytes)
	}
	return encoded, nil
}

func writeRecord(root string, encoded []byte) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return refuse("P10", "create preparation record directory: %v", err)
	}
	temporary, err := os.CreateTemp(root, ".preparation-*")
	if err != nil {
		return refuse("P10", "create preparation record: %v", err)
	}
	name := temporary.Name()
	defer os.Remove(name)
	if err := temporary.Chmod(0o600); err == nil {
		_, err = temporary.Write(encoded)
	}
	if syncErr := temporary.Sync(); err == nil {
		err = syncErr
	}
	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return refuse("P10", "write preparation record: %v", err)
	}
	if err := os.Rename(name, filepath.Join(root, "preparation.json")); err != nil {
		return refuse("P10", "replace preparation record: %v", err)
	}
	return appendRecord(root, encoded)
}

func appendRecord(root string, encoded []byte) error {
	journal, err := os.OpenFile(filepath.Join(root, "preparations.jsonl"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return refuse("P10", "open preparation attempt log: %v", err)
	}
	_, writeErr := journal.Write(encoded)
	syncErr := journal.Sync()
	closeErr := journal.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return refuse("P10", "append preparation attempt log: %v", err)
	}
	return nil
}

func digestBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func digestJSON(value any) string {
	encoded, _ := json.Marshal(value)
	return digestBytes(encoded)
}

func commandRecord(name string, argv []string, result lifecycle.Result) CommandRecord {
	return CommandRecord{
		Name: name, Argv: append([]string(nil), argv...), Status: result.Status,
		TimedOut: result.TimedOut, Canceled: result.Canceled,
		DurationMS: result.Duration.Milliseconds(), Stdout: result.Stdout, Stderr: result.Stderr,
	}
}

func resultError(kind string, result lifecycle.Result) error {
	if result.Err == nil {
		return nil
	}
	return fmt.Errorf("%s exited with status %d: %w", kind, result.Status, result.Err)
}

func utcNow(options Options) time.Time {
	if options.Now != nil {
		return options.Now().UTC()
	}
	return time.Now().UTC()
}
