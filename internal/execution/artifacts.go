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
	"io/fs"

	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Artifact is one file a step wrote into its own instance directory. The step
// prompt already requires this: "Write every artifact you produce in your
// instance directory." Watching that directory is therefore the one checkpoint
// signal that needs no new convention from the agent and no path declared by a
// machine: whatever it produced is there, and its digest says so.
type Artifact struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// harnessFiles are the runner's own files in the instance directory. They are
// never an agent's product, so they never count as a checkpoint.
var harnessFiles = map[string]bool{
	"prompt.txt":  true,
	"launch.json": true,
	"launch.log":  true,
	"ready.json":  true,
}

// harnessDirs are the runner's own subtrees inside the instance directory:
// the Klipspringer instance, which writes journals and payload segments there.
var harnessDirs = map[string]bool{
	"klipspringer": true,
}

// observeArtifacts lists the files an agent wrote into its instance directory,
// sorted by path, and digests the set. An empty set has a stable digest so a
// step that has written nothing is distinguishable from one that has written
// and then removed its work.
func observeArtifacts(instanceDir string) ([]Artifact, string, error) {
	var artifacts []Artifact
	err := filepath.WalkDir(instanceDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(instanceDir, path)
		if err != nil {
			return err
		}
		if relative == "." {
			return nil
		}
		first := strings.SplitN(filepath.ToSlash(relative), "/", 2)[0]
		if entry.IsDir() {
			if harnessDirs[first] {
				return filepath.SkipDir
			}
			return nil
		}
		if harnessFiles[relative] || !entry.Type().IsRegular() {
			return nil
		}
		digest, size, err := fileDigest(path)
		if err != nil {
			return err
		}
		artifacts = append(artifacts, Artifact{Path: filepath.ToSlash(relative), Bytes: size, SHA256: digest})
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	sort.Slice(artifacts, func(i, j int) bool { return artifacts[i].Path < artifacts[j].Path })
	return artifacts, artifactsDigest(artifacts), nil
}

// artifactsDigest is the digest of the set: a step whose files changed has a
// different digest, and a rewrite of the same bytes does not.
func artifactsDigest(artifacts []Artifact) string {
	builder := strings.Builder{}
	for _, artifact := range artifacts {
		fmt.Fprintf(&builder, "%s\x00%d\x00%s\n", artifact.Path, artifact.Bytes, artifact.SHA256)
	}
	sum := sha256.Sum256([]byte(builder.String()))
	return hex.EncodeToString(sum[:])
}

// checkpointInterval is how often a running step's artifacts are observed. It is
// a variable so a test can make the wait short; production keeps ten seconds,
// which is an order of magnitude below any useful budget and costs one directory
// walk of a small tree.
var checkpointInterval = 10 * time.Second

// watchArtifacts journals every change of a running step's artifacts until the
// returned function is called. A stopped visit therefore leaves a record of what
// it had already produced, which is what a later visit resumes from.
//
// A failure to observe is not reported as a journal entry: a checkpoint is a
// progress record, and inventing one for a directory it could not read would be
// worse than the silence it replaces.
func watchArtifacts(ctx context.Context, journal *Journal, entry Entry) func() {
	return watchArtifactsWithProgress(ctx, journal, entry, nil)
}

// watchArtifactsWithProgress additionally reports each changed artifact set to
// the semantic progress tracker. The callback runs only when the digest set
// actually changed (a rewrite of the same bytes is not progress).
func watchArtifactsWithProgress(ctx context.Context, journal *Journal, entry Entry, onChange func([]Artifact)) func() {
	// The baseline is taken before the goroutine starts, so a change written by
	// the caller immediately after this call is a change, not a baseline.
	_, previous, err := observeArtifacts(entry.InstanceRunDir)
	if err != nil {
		return func() {}
	}
	done := make(chan struct{})
	stop := make(chan struct{})
	var once sync.Once
	go func() {
		defer close(done)
		timer := time.NewTicker(checkpointInterval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case <-timer.C:
				artifacts, digest, err := observeArtifacts(entry.InstanceRunDir)
				if err != nil || digest == previous || len(artifacts) == 0 {
					continue
				}
				record := entry
				record.Outcome = "progress"
				record.Artifacts = artifacts
				record.Evidence = nil
				record.Handoff = nil
				record.At = time.Now().UTC().Format(time.RFC3339Nano)
				if err := journal.Append(record); err != nil {
					continue
				}
				if onChange != nil {
					onChange(artifacts)
				}
				previous = digest
			}
		}
	}()
	return func() {
		once.Do(func() { close(stop) })
		<-done
	}
}

// previousArtifacts returns the artifacts of the attempt before this one and the
// directory they live in, so a re-entered state can tell its agent what already
// exists instead of letting it discover the work by re-reading the repository
// from scratch.
func previousArtifacts(runDir, state string, attempt int) ([]Artifact, string) {
	if attempt <= 1 {
		return nil, ""
	}
	directory := filepath.Join(runDir, "steps", visitID(state, attempt-1))
	artifacts, _, err := observeArtifacts(directory)
	if err != nil || len(artifacts) == 0 {
		return nil, ""
	}
	return artifacts, directory
}

// resumeSection is the prompt block that names the previous attempt's work. It
// states the digests AND the paths rather than trusting the agent to find the
// files: the step is told to write in its own instance directory, so a basename
// alone sends it looking in a directory that cannot hold the previous attempt's
// work. An agent that cannot find a named artifact stops and asks what happened to
// it (the #8363 shape: "the supplied instance directory does not contain the
// listed previous-attempt files"), and the route stalls on a file that was there
// all along, in the sibling attempt.
func resumeSection(state string, artifacts []Artifact, directory string) string {
	if len(artifacts) == 0 {
		return ""
	}
	builder := strings.Builder{}
	fmt.Fprintf(&builder, "## Work a previous attempt left\n\n")
	fmt.Fprintf(&builder, "A previous attempt at state %q stopped before finishing, and left these artifacts in %s:\n\n", state, directory)
	for _, artifact := range artifacts {
		fmt.Fprintf(&builder, "- %s (sha256 %s, %d bytes)\n", filepath.Join(directory, artifact.Path), artifact.SHA256, artifact.Bytes)
	}
	builder.WriteString("\nRead them first and continue from them. Do not restart the investigation. A draft you find there is the artifact to refine, not to replace with a fresh start; keep it marked `stage: draft` until it is finished.\n\n")
	return builder.String()
}

// refuseDraft stops a route whose reply says it is a draft. The roles mark a
// draft with `stage: draft`; evidence that carries the same marker is progress,
// not a result, and accepting it would report unfinished work as delivered.
func refuseDraft(object []byte) error {
	var probe struct {
		Stage string `json:"stage"`
	}
	if err := json.Unmarshal(object, &probe); err != nil {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(probe.Stage), "draft") {
		return fmt.Errorf("the answer declares stage=draft, which is progress rather than this step's evidence; finish the artifact and answer again")
	}
	return nil
}
