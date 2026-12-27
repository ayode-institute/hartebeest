// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"

	"github.com/ayode-institute/hartebeest/internal/reply"
	"github.com/ayode-institute/hartebeest/internal/stepwatch"
)

// The execution package keeps these names for its tests and contract checks;
// the reader itself is shared with the planner so both watch the same rows.
const (
	livenessEvery = stepwatch.Every
	livenessStale = stepwatch.StaleAfter
)

type (
	livenessRow    = stepwatch.Row
	supervisionRow = stepwatch.SupervisionRow
)

func livenessDeclaration(leaf, stateDir, toolsPath, instance string) func(context.Context) (reply.Declaration, bool) {
	return stepwatch.Declaration(leaf, stateDir, toolsPath, instance)
}

func toolTelemetryPath(logDir string) string { return stepwatch.ToolTelemetryPath(logDir) }

func openCall(path, instance string) (string, bool) { return stepwatch.OpenCall(path, instance) }
