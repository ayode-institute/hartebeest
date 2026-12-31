// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package route

import (
	"encoding/json"
	"testing"

	"github.com/ayode-institute/hartebeest/internal/machine"
)

func TestRouteCopiesMachineWorkloadControls(t *testing.T) {
	m, err := machine.Parse([]byte(`{
      "version":2,"id":"workload","start":"build",
      "states":{
        "build":{"agents":["im"],"next":["done"],"exit":["built"],
          "workloadCGroup":"builder","concurrencyLimitGroup":"compute"},
        "done":{"agents":["im"],"next":[],"exit":["closed"],
          "workloadCGroup":"default","concurrencyLimitGroup":"standard"}
      },
      "terminalStates":["done"],"maxVisits":2
    }`))
	if err != nil {
		t.Fatal(err)
	}
	body := `{
      "version":2,"prompt":"p",
      "machine":{"id":"workload","version":2,"sha256":"` + m.Digest + `"},
      "entry":"build",
      "steps":{
        "build":{"agent":"im","objective":"build it"},
        "done":{"agent":"im","objective":"close it"}
      },
      "edges":["build->done"],"terminal":["done"],"rationale":"r"
    }`
	parsed, err := Parse([]byte(body), m, Options{Agents: []string{"im"}, Prompt: "p"})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := parsed.Steps["build"].WorkloadCGroup; got != "builder" {
		t.Fatalf("build workloadCGroup = %q, want builder", got)
	}
	if got := parsed.Steps["build"].ConcurrencyLimitGroup; got != "compute" {
		t.Fatalf("build concurrencyLimitGroup = %q, want compute", got)
	}
	if got := parsed.Steps["done"].WorkloadCGroup; got != "default" {
		t.Fatalf("done workloadCGroup = %q, want default", got)
	}
	encoded, err := json.Marshal(parsed)
	if err != nil {
		t.Fatal(err)
	}
	reparsed, err := Parse(encoded, m, Options{Agents: []string{"im"}, Prompt: "p"})
	if err != nil {
		t.Fatalf("reparse accepted route: %v", err)
	}
	if reparsed.Steps["build"].WorkloadCGroup != "builder" || reparsed.Steps["build"].ConcurrencyLimitGroup != "compute" {
		t.Fatalf("reparsed workload controls = %+v", reparsed.Steps["build"])
	}
}

func TestRouteOverwritesPlannerSuppliedWorkloadControls(t *testing.T) {
	m, err := machine.Parse([]byte(`{"version":2,"id":"workload","start":"a",
      "states":{"a":{"agents":["r"],"next":[],"exit":["x"],
        "workloadCGroup":"builder","concurrencyLimitGroup":"compute"}},
      "terminalStates":["a"],"maxVisits":1}`))
	if err != nil {
		t.Fatal(err)
	}
	body := `{"version":2,"prompt":"p",
      "machine":{"id":"workload","version":2,"sha256":"` + m.Digest + `"},
      "entry":"a",
      "steps":{"a":{"agent":"r","objective":"o","workloadCGroup":"default","concurrencyLimitGroup":"standard"}},
      "edges":[],"terminal":["a"],"rationale":"r"}`
	parsed, err := Parse([]byte(body), m, Options{Agents: []string{"r"}, Prompt: "p"})
	if err != nil {
		t.Fatal(err)
	}
	if got := parsed.Steps["a"].WorkloadCGroup; got != "builder" {
		t.Fatalf("workloadCGroup = %q, want machine value builder", got)
	}
	if got := parsed.Steps["a"].ConcurrencyLimitGroup; got != "compute" {
		t.Fatalf("concurrencyLimitGroup = %q, want machine value compute", got)
	}
}
