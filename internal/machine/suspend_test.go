// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package machine

import "testing"

func suspendMachine(edge string) string {
	return `{"version":2,"id":"park","start":"work",
	  "states":{
	    "work":{"agents":["a"],"exit":["e"],"next":[{"to":"done","when":[{"evidence":"e","field":"outcome","equals":"done"}]},` + edge + `]},
	    "done":{"agents":["a"],"exit":["f"],"next":[]}},
	  "terminalStates":["done"],"maxVisits":2}`
}

func TestSuspendEdgeMustStayInPlaceAndBeGuarded(t *testing.T) {
	valid := `{"to":"work","when":[{"evidence":"e","field":"outcome","equals":"parked"}],"suspend":{"reason":"dependency","evidence":"e","dependsOn":"dependsOn","wakeWhen":"wakeWhen","finding":"reason"}}`
	if _, err := Parse([]byte(suspendMachine(valid))); err != nil {
		t.Fatalf("valid suspending edge refused: %v", err)
	}
	for name, edge := range map[string]string{
		"moves elsewhere": `{"to":"done","when":[{"evidence":"e","field":"outcome","equals":"parked"}],"suspend":{"reason":"dependency","evidence":"e","dependsOn":"dependsOn","wakeWhen":"wakeWhen"}}`,
		"unguarded":       `{"to":"work","suspend":{"reason":"dependency","evidence":"e","dependsOn":"dependsOn","wakeWhen":"wakeWhen"}}`,
		"unknown reason":  `{"to":"work","when":[{"evidence":"e","field":"outcome","equals":"parked"}],"suspend":{"reason":"sleep","evidence":"e","dependsOn":"dependsOn","wakeWhen":"wakeWhen"}}`,
		"missing map":     `{"to":"work","when":[{"evidence":"e","field":"outcome","equals":"parked"}],"suspend":{"reason":"dependency","evidence":"e","wakeWhen":"wakeWhen"}}`,
		"has requires":    `{"to":"work","when":[{"evidence":"e","field":"outcome","equals":"parked"}],"requires":[{"condition":"a:P1","check":"judgement"}],"suspend":{"reason":"dependency","evidence":"e","dependsOn":"dependsOn","wakeWhen":"wakeWhen"}}`,
	} {
		if _, err := Parse([]byte(suspendMachine(edge))); err == nil {
			t.Errorf("%s suspending edge was accepted", name)
		}
	}
}
