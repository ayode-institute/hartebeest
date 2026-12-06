// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// LaunchRecord is the program selection the plan recorded when it was made. A
// resume relaunches the plan's steps, and the steps must run against the
// programs the plan was validated with — not against whatever the operator's
// PATH resolves on the day of the resume.
//
// This is not a preference. Klipspringer refuses an OpenCode version it does not
// support, and on this host two installs answer to the same name: `opencode`
// resolved through PATH answered v2.2.6 while the plan had recorded
// `/usr/local/bin/opencode` at v2.4.2, so a resume with the documented flags
// failed the launch with "unsupported OpenCode version" and spent the operator's
// attention on a defect in the resume rather than in the work.
type LaunchRecord struct {
	OpenCode   string
	Blesbok    string
	ProviderID string
	Report     string
}

// RecordedLaunch reads the launch options the plan wrote beside its journal. A
// plan that recorded none is not an error: the caller keeps its own defaults, so
// a run directory assembled by hand still resumes.
func RecordedLaunch(runDir string) (LaunchRecord, error) {
	var record LaunchRecord
	data, err := os.ReadFile(filepath.Join(runDir, "launch.json"))
	if errors.Is(err, os.ErrNotExist) {
		return record, nil
	}
	if err != nil {
		return record, fmt.Errorf("%w: the plan's launch record cannot be read: %v", ErrExecution, err)
	}
	var envelope struct {
		Options map[string]any `json:"options"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return record, fmt.Errorf("%w: the plan's launch record is not readable: %v", ErrExecution, err)
	}
	record.OpenCode, _ = envelope.Options["opencode"].(string)
	record.Blesbok, _ = envelope.Options["blesbok"].(string)
	record.ProviderID, _ = envelope.Options["provider-id"].(string)
	record.Report, _ = envelope.Options["report"].(string)
	return record, nil
}
