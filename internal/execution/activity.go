// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"time"

	"github.com/ayode-institute/hartebeest/internal/stepwatch"
)

func gatewayActivity(traceDir string) func(context.Context) time.Time {
	return stepwatch.Activity(traceDir)
}

func newestRecordTime(path string) time.Time { return stepwatch.NewestRecordTime(path) }
