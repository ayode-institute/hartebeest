// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package request holds the data a run is supplied with, split by how often a
// phase needs it.
//
// Background is the material a phase reads once — an issue body and its comment
// thread. Request facts are the compact particulars every phase needs: the head,
// the worktree, the impacted stack, the fleet state. Shipping both to every step
// costs a live run ~13 KB of the same text on every prompt, and the brief already
// carries what earlier phases settled.
package request

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Data is the run's supplied context, split by read frequency.
type Data struct {
	Background string `json:"background,omitempty"`
	Facts      string `json:"facts,omitempty"`
}

// Parse decodes the context file. A JSON object with `background` and `facts` is
// read as written; any other content is treated as facts, so a plain-text
// request keeps working.
func Parse(raw []byte) (Data, error) {
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return Data{}, nil
	}
	if !strings.HasPrefix(text, "{") {
		return Data{Facts: string(raw)}, nil
	}
	var data Data
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&data); err != nil {
		return Data{}, fmt.Errorf("request data: %v", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return Data{}, fmt.Errorf("request data has trailing content")
	}
	return data, nil
}

// Empty reports whether the run was supplied anything at all.
func (d Data) Empty() bool {
	return strings.TrimSpace(d.Background) == "" && strings.TrimSpace(d.Facts) == ""
}
