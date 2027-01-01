// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package registry

import "time"

// This file is the CONSUMER contract for the records an instance publishes.
//
// The fleet has three hops, and until now only two of them were channels: the
// launcher's envelope goes down, the collector's records come up, and the harness
// read the gateway's journal files straight off disk for everything else. A field
// renamed by the writer broke the reader silently, because nothing declared that the
// reader depended on it.
//
// So the fields the harness reads are declared here, beside the address function that
// the writers are addressed with, and a test in the consuming package proves its
// decoder covers exactly this set. A writer that renames a field now breaks a
// contract rather than a conversation.

// Publication cadence and the readiness allowance. A record older than three missed
// publications is stale: its verdict and counters are no longer fresh enough to act
// on, and a reader falls back to other liveness evidence instead of declaring the
// agent dead from a publication gap alone.
const (
	// LivenessEvery is how often an instance publishes @liveness.
	LivenessEvery = 10 * time.Second
	// LivenessStale is the readiness allowance: four publications, with margin.
	LivenessStale = 4 * LivenessEvery
)

// HeaderFields is the identity EVERY published row carries, whatever collection
// it belongs to: version and instant, the canonical issue, the writer's run and
// host, and the instance's step, instance and agent. `run` and `host` name the
// writer (the Blesbok gateway run for @liveness, the Klipspringer run for
// @supervision), not a second copy of the instance.
var HeaderFields = []string{
	"v", "ts", "issue", "run", "host", "step", "instance", "agent",
}

// LivenessFields is the set @liveness must carry for the harness to judge a step.
// `sinceStart` is a nested object whose components are its own contract below.
var LivenessFields = append(append([]string{}, HeaderFields...),
	"state", "progressSeq", "lastProgressAt", "lastProgressKind", "lastProgressDetail",
	"lastActivityAt", "streamSeq", "openTool", "openToolStartedAt", "idleMs",
	"semanticIdleMs", "verdict", "sinceStart")

// SinceStartFields are the counters a refusal cites, because they are the five
// components of the progress rule: a step that is producing reasons, content or tool
// arguments is working, and one that is not is idle however busy its socket looks.
var SinceStartFields = []string{
	"reasoningChars", "contentChars", "toolArgChars", "endedToolCalls", "turns",
}

// SupervisionFields is the set @supervision must carry for the harness to trust it
// over an instance's own account of itself. `alive` is the one that decides: an
// instance that says it is working while the supervisor says its process is gone is
// dead, and the supervisor is the one that can see the process.
var SupervisionFields = append(append([]string{}, HeaderFields...),
	"pid", "alive", "rssBytes", "cpuTicks", "lastJournalSeq", "lastJournalAgeMs", "openFiles")

// StateFields is the set @state carries. Hartebeest is its only writer and Oribi
// its reader; the row is a route-state transition, so it names `from` and `to`
// rather than Oribi's liveness vocabulary (`state`, `verdict`).
var StateFields = []string{
	"v", "seq", "ts", "issue", "run", "host", "step", "agent", "instance",
	"agentRun", "from", "to", "outcome", "decision", "reason", "durationMs",
	"evidence", "terminal",
}

// StateOutcomes are the values an @state row's `outcome` may take.
var StateOutcomes = []string{"completed", "stopped", "abandoned", "failed"}

// Collection names one record and the rule for reading it.
type Collection struct {
	// Path is the collection's name inside a leaf.
	Path string
	// Writer names the component that must produce it, so a missing record names
	// who did not write it rather than only what is absent.
	Writer string
	// Every is the publication cadence; zero means "written on an event".
	Every time.Duration
	// StaleAfter is when a reader may stop believing it.
	StaleAfter time.Duration
	// Fields is the set the harness reads.
	Fields []string
}

// Consumed is every record the harness reads, in one place. A new consumer of a
// published record belongs here; a writer that changes a field it names here owes a
// change to the reader in the same breath.
var Consumed = []Collection{
	{
		Path: "@liveness", Writer: "blesbok", Every: LivenessEvery, StaleAfter: LivenessStale,
		Fields: LivenessFields,
	},
	{
		Path: "@supervision", Writer: "klipspringer", Every: LivenessEvery, StaleAfter: LivenessStale,
		Fields: SupervisionFields,
	},
}
