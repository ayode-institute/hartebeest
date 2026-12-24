// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"path/filepath"

	"github.com/ayode-institute/hartebeest/internal/lease"
	"github.com/ayode-institute/kudu"
)

// openLeaseStore opens the fleet's Kudu store. It is a variable so a test can
// observe the path the holder opens; production opens the mount with kudu.
var openLeaseStore = func(root string) (lease.Client, error) {
	return kudu.OpenSassaby(root, kudu.Options{Service: "hartebeest", HistoryDir: kuduHistoryDir(root)})
}

// leaseStoreRoot is the Kudu store inside a Sassaby mount. The mount's top
// level holds only projects, and `fleet` is the reserved container the fleet's
// `_leases` lives under. The ops-console joins the same segment
// (leaseStoreRoot in tools/ops-console/mcp_http.go), so the holder and the
// lease gate read one store (#8353).
func leaseStoreRoot(sassabyRoot string) string {
	return filepath.Join(sassabyRoot, "fleet")
}
