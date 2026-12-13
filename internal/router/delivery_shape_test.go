// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package router

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The evidence document may be the checkpoint itself or the step packet that
// carries it. Both declare the same delivery, and the guard must read it where
// it is; #4117's implemented-3 wrote the packet shape and was refused.
func TestDeliveryValueReadsBothCheckpointShapes(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{
		"checkpoint-object": `{"delivery":"code","checkpoint":"abc"}`,
		"step-packet":       `{"stage":"implemented","step":"implemented-3","change.checkpointed":{"delivery":"code","checkpoint":"abc"}}`,
	}
	for name, body := range cases {
		path := filepath.Join(dir, name+".json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		env := Env{History: []Evidence{{Name: "change.checkpointed", Path: path}}}
		if err := probeDeliveryCode(context.Background(), env); err != nil {
			t.Fatalf("%s: code was refused: %v", name, err)
		}
		if err := probeDeliveryNone(context.Background(), env); err == nil {
			t.Fatalf("%s: none accepted a code declaration", name)
		}
	}
}

func TestDeliveryValueNamesTheAbsentField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cp.json")
	if err := os.WriteFile(path, []byte(`{"stage":"implemented","change.checkpointed":{"branch":"b"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env := Env{History: []Evidence{{Name: "change.checkpointed", Path: path}}}
	err := probeDeliveryCode(context.Background(), env)
	if err == nil || !strings.Contains(err.Error(), "delivery") {
		t.Fatalf("absent delivery = %v, want the field named", err)
	}
}
