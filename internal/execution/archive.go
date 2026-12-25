// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ayode-institute/hartebeest/internal/config"
	"github.com/ayode-institute/hartebeest/internal/klipspringer"
	"github.com/ayode-institute/hartebeest/internal/machine"
	"github.com/ayode-institute/hartebeest/internal/preflight"
	"github.com/ayode-institute/hartebeest/internal/reply"
	"github.com/ayode-institute/hartebeest/internal/route"
	"github.com/ayode-institute/hartebeest/internal/router"
)

// ArchiveStop records a route that is about to be suspended. It launches the
// archivist against the stop facts before the run process exits, so a suspended
// leaf carries the same evidence a terminal archive does. The archive is written
// as steps/<stopped>-archive/work.suspended.md; PublishArchive copies it to the
// leaf's local archivist report.
func ArchiveStop(ctx context.Context, options Options, outcome *Outcome) error {
	if outcome == nil || strings.TrimSpace(outcome.RunDir) == "" || strings.TrimSpace(outcome.Stopped) == "" {
		return nil
	}
	planning, err := loadPlanning(outcome.RunDir)
	if err != nil {
		return err
	}
	if planning.Preflight != nil {
		frozen, readErr := readFrozenPreflight(outcome.RunDir, *planning.Preflight)
		if readErr != nil {
			return readErr
		}
		verification, verifyErr := preflight.Verify(ctx, *planning.Preflight, frozen, executionPreflightOptions(planning, options, outcome.RunDir))
		if verifyErr != nil {
			return fmt.Errorf("%w: archivist preparation verification: %v", ErrExecution, verifyErr)
		}
		planning.preflightDelta = verification.Delta
	}
	configuration, err := config.Load(planning.ConfigPath)
	if err != nil {
		return fmt.Errorf("%w: archivist configuration: %v", ErrExecution, err)
	}
	packet, ok := configuration.Packet("agent-archivist")
	if !ok {
		return fmt.Errorf("%w: the configuration declares no agent-archivist packet", ErrExecution)
	}
	leaf, issueRef, _ := resolveLeaf(planning, outcome.RunDir, "")
	id := archiveStepID(outcome.RunDir, outcome.Stopped)
	instanceDir := filepath.Join(outcome.RunDir, "steps", id)
	if err := os.MkdirAll(instanceDir, 0o700); err != nil {
		return fmt.Errorf("%w: archive directory: %v", ErrExecution, err)
	}
	state := machine.State{Agents: []string{"agent-archivist"}, Exit: []string{"work.suspended"}}
	step := route.Step{
		Agent: "agent-archivist",
		Objective: "Record what actually happened when this route stopped and is about to be suspended. " +
			"Collect the unresolved findings, the stop cause, the evidence pointers and the work completed. " +
			"Recommend nothing, grade nothing and assign no blame.",
	}
	facts := archiveFacts(outcome)
	prompt := stepPrompt(id, "archive", step, state, &machine.Machine{}, router.Env{}, instanceDir, facts, "", archiveUpstream(outcome), nil, nil, "")
	prompt = []byte(strings.Replace(string(prompt),
		"This is the route's terminal state: nothing follows it, so this step leaves no handoff.",
		"This is a side archive step for a parked route: it has no successor and leaves no handoff, and the route remains resumable.",
		1))
	promptPath := filepath.Join(instanceDir, "prompt.txt")
	if err := os.WriteFile(promptPath, prompt, 0600); err != nil {
		return fmt.Errorf("%w: archive prompt: %v", ErrExecution, err)
	}
	password := options.Password
	if password == "" {
		password = klipspringer.RandomSecret()
	}
	if password == "" {
		return fmt.Errorf("%w: could not generate a session secret for the archivist", ErrExecution)
	}
	report := options.Report
	if report == "" {
		report = planning.Report
	}
	launch := klipspringer.Options{
		Binary:           defaultName(options.Klipspringer, "klipspringer"),
		ConfigPath:       frozenPath(outcome.RunDir, "agents.projection.json"),
		InstructionsPath: packet.ManifestPath(),
		StateRoot:        filepath.Join(instanceDir, "klipspringer"),
		SassabyRoot:      planning.SassabyRoot,
		ProjectDirectory: planning.Cwd,
		ReadyFile:        filepath.Join(instanceDir, "ready.json"),
		PromptFile:       promptPath,
		Report:           report,
		OpenCode:         options.OpenCode,
		Blesbok:          options.Blesbok,
		ProviderID:       options.ProviderID,
		RegistryLeaf:     leaf,
		IssueRef:         issueRef,
		Step:             id,
		LogPath:          filepath.Join(instanceDir, "launch.log"),
		Env:              append([]string{"KLIP_OPENCODE_PASSWORD=" + password}, options.Env...),
		ReadyTimeout:     options.ReadyTimeout,
		TmpRoot:          options.TmpRoot,
		ChildEnvironment: options.ChildEnvironment,
	}
	applyLaunchEnvironments(&launch, launch.Env, planning.Preflight, planning.preflightDelta, nil)
	if strings.TrimSpace(planning.StorageRoot) != "" {
		stateDir := planning.StateDir
		if stateDir == "" && planning.IssueDir != "" {
			stateDir = filepath.Join(planning.IssueDir, "state")
		}
		launch.StorageRoot = planning.StorageRoot
		launch.StateDir = stateDir
		launch.LogDir = filepath.Join(outcome.RunDir, "telemetry")
	}
	envelope, err := klipspringer.Encode(launch)
	if err != nil {
		return fmt.Errorf("%w: archivist launch: %v", ErrExecution, err)
	}
	envelopePath := filepath.Join(instanceDir, "launch.json")
	if err := os.WriteFile(envelopePath, envelope, 0600); err != nil {
		return fmt.Errorf("%w: archivist launch record: %v", ErrExecution, err)
	}
	session, err := klipspringer.Launch(ctx, launch, envelopePath)
	if err != nil {
		return err
	}
	source := &reply.HTTP{
		URL: session.URL, SessionID: session.SessionID, Password: password,
		IdleTimeout: options.IdleTimeout, MaxDuration: options.MaxDuration,
	}
	raw, replyErr := source.LastAssistant(ctx)
	stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	stopErr := session.Stop(stopCtx)
	cancel()
	if replyErr != nil || stopErr != nil {
		_ = session.ForceStop(5 * time.Second)
	}
	if replyErr != nil {
		return fmt.Errorf("%w: archivist answered no completed turn: %v", ErrExecution, replyErr)
	}
	if stopErr != nil {
		return fmt.Errorf("%w: archivist stop: %v", ErrExecution, stopErr)
	}
	// The reply names the artifact it wrote. Keep the conventional .md copy so
	// the publisher finds it without parsing the reply again; a differently
	// named file is copied rather than lost.
	if path := suspendedArtifact(raw, instanceDir); path != "" {
		target := filepath.Join(instanceDir, "work.suspended.md")
		if path != target {
			if body, err := os.ReadFile(path); err == nil {
				_ = os.WriteFile(target, body, 0600)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(instanceDir, "work.suspended.md")); err != nil {
		return fmt.Errorf("%w: the archivist wrote no work.suspended artifact", ErrExecution)
	}
	return nil
}

// suspendedArtifact reads the archivist's reply envelope and returns the path it
// named for work.suspended, resolving a relative path against the instance dir.
func suspendedArtifact(raw []byte, instanceDir string) string {
	object, err := reply.ExtractObject(raw)
	if err != nil {
		return ""
	}
	var envelope struct {
		Evidence []struct {
			Name     string `json:"name"`
			Artifact string `json:"artifact"`
		} `json:"evidence"`
	}
	if json.Unmarshal(object, &envelope) != nil {
		return ""
	}
	for _, evidence := range envelope.Evidence {
		if evidence.Name != "work.suspended" || strings.TrimSpace(evidence.Artifact) == "" {
			continue
		}
		path := evidence.Artifact
		if !filepath.IsAbs(path) {
			path = filepath.Join(instanceDir, path)
		}
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}

// ArchiveStoppedRun reconstructs the stop facts from a run journal and launches
// the archivist. It is the backfill and repair path for a run that was stopped
// before the archive-on-stop rule existed, or whose archivist launch did not
// complete.
func ArchiveStoppedRun(ctx context.Context, options Options, runDir string) error {
	journal, err := OpenJournalRead(filepath.Join(runDir, "journal.jsonl"))
	if err != nil {
		return err
	}
	entries := journal.Entries()
	if len(entries) == 0 {
		return fmt.Errorf("%w: the run has no journal", ErrExecution)
	}
	var stopped *Entry
	steps := make([]StepResult, 0, len(entries))
	for index := range entries {
		entry := &entries[index]
		switch entry.Outcome {
		case "completed", "stopped":
			steps = append(steps, StepResult{
				StepID: entry.StepID, State: entry.State, Agent: entry.Agent,
				From: entry.FromState, To: entry.ToState, Status: entry.Outcome,
				Evidence: entry.Evidence, InstanceRunDir: entry.InstanceRunDir,
			})
			if entry.Outcome == "stopped" {
				stopped = entry
			}
		}
	}
	if stopped == nil || entries[len(entries)-1].Outcome != "stopped" {
		return fmt.Errorf("%w: the run is not stopped at its newest entry", ErrExecution)
	}
	outcome := &Outcome{
		RunDir: runDir, RoutePath: filepath.Join(runDir, "route.accepted.json"),
		JournalPath: filepath.Join(runDir, "journal.jsonl"),
		Stopped:     stopped.StepID, Steps: steps,
	}
	return ArchiveStop(ctx, options, outcome)
}

// archiveStepID names the side archive without colliding with a route step.
func archiveStepID(runDir, stopped string) string {
	base := stopped + "-archive"
	id := base
	for index := 2; ; index++ {
		if _, err := os.Stat(filepath.Join(runDir, "steps", id)); os.IsNotExist(err) {
			return id
		}
		id = fmt.Sprintf("%s-%d", base, index)
	}
}

// archiveFacts is the brief the archivist receives about the stop.
func archiveFacts(outcome *Outcome) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "run: %s\n", filepath.Base(outcome.RunDir))
	fmt.Fprintf(&builder, "route: %s\n", outcome.RoutePath)
	fmt.Fprintf(&builder, "stopped step: %s\n", outcome.Stopped)
	for _, step := range outcome.Steps {
		if step.StepID != outcome.Stopped {
			continue
		}
		fmt.Fprintf(&builder, "state: %s\nagent: %s\n", step.State, step.Agent)
		break
	}
	fmt.Fprintf(&builder, "journal: %s\n", outcome.JournalPath)
	fmt.Fprintf(&builder, "instance: %s\n", filepath.Join(outcome.RunDir, "steps", outcome.Stopped))
	builder.WriteString("The route has not reached a terminal state. It is parked until an operator resumes it; " +
		"the archive is the record of why.\n")
	return builder.String()
}

func archiveUpstream(outcome *Outcome) []EvidenceRecord {
	for _, step := range outcome.Steps {
		if step.StepID == outcome.Stopped {
			return step.Evidence
		}
	}
	return nil
}

// PublishArchive appends the newest archive artifact to the leaf's local
// archivist report. The report is a markdown file beside liveness.json and
// supervision.json, so Oribi lists it as local/archivist.md and draws it
// top-to-bottom. A repeated publish is a no-op: the artifact's sha256 is already
// in the header.
func PublishArchive(runDir string) error {
	planning, err := loadPlanning(runDir)
	if err != nil {
		return err
	}
	stateDir := planning.StateDir
	if stateDir == "" && planning.IssueDir != "" {
		stateDir = filepath.Join(planning.IssueDir, "state")
	}
	if stateDir == "" {
		return nil
	}
	artifact, err := newestArchive(runDir)
	if err != nil || artifact == "" {
		return err
	}
	body, err := os.ReadFile(artifact)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	logPath := filepath.Join(stateDir, "archivist.md")
	// A log written before the report rename is migrated in place rather than
	// left beside the new file, so the leaf has one archivist record.
	legacy := filepath.Join(stateDir, "archivist.log")
	if _, err := os.Stat(logPath); os.IsNotExist(err) {
		if _, legacyErr := os.Stat(legacy); legacyErr == nil {
			_ = os.Rename(legacy, logPath)
		}
	}
	if existing, err := os.ReadFile(logPath); err == nil && strings.Contains(string(existing), "sha256="+digest) {
		return nil
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	header := fmt.Sprintf("===== %s route=%s step=%s sha256=%s =====\n",
		time.Now().UTC().Format(time.RFC3339), planning.RunID, filepath.Base(filepath.Dir(artifact)), digest)
	if _, err := file.WriteString(header); err != nil {
		return err
	}
	if _, err := file.Write(body); err != nil {
		return err
	}
	if len(body) > 0 && body[len(body)-1] != '\n' {
		if _, err := file.WriteString("\n"); err != nil {
			return err
		}
	}
	_, err = file.WriteString("\n")
	return err
}

// newestArchive finds the newest work.suspended/work.abandoned/work.archived
// artifact in the run's step directories.
func newestArchive(runDir string) (string, error) {
	matches, err := filepath.Glob(filepath.Join(runDir, "steps", "*", "work.*"))
	if err != nil {
		return "", err
	}
	type archive struct {
		path string
		at   time.Time
	}
	found := make([]archive, 0, len(matches))
	for _, path := range matches {
		name := filepath.Base(path)
		if name != "work.suspended.md" && name != "work.abandoned.md" && name != "work.archived.md" &&
			name != "work.suspended" && name != "work.abandoned" && name != "work.archived" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		found = append(found, archive{path: path, at: info.ModTime()})
	}
	sort.Slice(found, func(left, right int) bool { return found[left].at.After(found[right].at) })
	if len(found) == 0 {
		return "", nil
	}
	return found[0].path, nil
}
