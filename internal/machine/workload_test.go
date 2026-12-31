// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package machine

import (
	"strings"
	"testing"
)

const workloadMachine = `{
  "version": 2,
  "id": "workload-fixture",
  "start": "run",
  "states": {
    "run": {
      "agents": ["worker"],
      "next": ["done"],
      "exit": ["work.done"],
      "workloadCGroup": "builder",
      "concurrencyLimitGroup": "compute"
    },
    "done": {
      "agents": ["worker"],
      "next": [],
      "exit": ["route.done"],
      "workloadCGroup": "default",
      "concurrencyLimitGroup": "standard"
    }
  },
  "terminalStates": ["done"],
  "maxVisits": 2
}`

func TestMachineReadsDeclaredWorkloadControls(t *testing.T) {
	m, err := Parse([]byte(workloadMachine))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !m.HasWorkloadDeclarations() {
		t.Fatal("HasWorkloadDeclarations = false")
	}
	if got := m.WorkloadCGroup("run"); got != "builder" {
		t.Fatalf("run workloadCGroup = %q, want builder", got)
	}
	if got := m.ConcurrencyLimitGroup("run"); got != "compute" {
		t.Fatalf("run concurrencyLimitGroup = %q, want compute", got)
	}
	if got := m.WorkloadCGroup("done"); got != "default" {
		t.Fatalf("done workloadCGroup = %q, want default", got)
	}
	if got := m.ConcurrencyLimitGroup("missing"); got != "" {
		t.Fatalf("missing concurrencyLimitGroup = %q, want empty", got)
	}
}

func TestMachineRefusesInvalidWorkloadControlNames(t *testing.T) {
	for name, body := range map[string]string{
		"uppercase workload cgroup": strings.Replace(workloadMachine, `"workloadCGroup": "builder"`, `"workloadCGroup": "Builder"`, 1),
		"bad concurrency group":     strings.Replace(workloadMachine, `"concurrencyLimitGroup": "compute"`, `"concurrencyLimitGroup": "compute group"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(body)); err == nil {
				t.Fatalf("invalid workload controls accepted: %s", body)
			} else if !strings.Contains(err.Error(), "workloadCGroup") && !strings.Contains(err.Error(), "concurrencyLimitGroup") {
				t.Fatalf("error = %v, want workload field named", err)
			}
		})
	}
}

func TestMachineWithoutWorkloadDeclarationsReportsEmpty(t *testing.T) {
	m, err := Parse([]byte(`{"version":2,"id":"plain","start":"a",
      "states":{"a":{"agents":["r"],"next":[],"exit":["x"]}},
      "terminalStates":["a"],"maxVisits":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if m.HasWorkloadDeclarations() {
		t.Fatal("plain machine reported workload declarations")
	}
	if m.WorkloadCGroup("a") != "" || m.ConcurrencyLimitGroup("a") != "" {
		t.Fatal("plain machine returned non-empty workload controls")
	}
}
