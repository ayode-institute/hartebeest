// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package preflight

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ayode-institute/hartebeest/internal/lifecycle"
)

// resolveScripts deliberately validates only the three top-level files. It does
// not call lifecycle.Discover and therefore needs no packet manifest.
func resolveScripts(ctx context.Context, root string, timeouts Timeouts) (map[string]lifecycle.Script, []ScriptRecord, error) {
	scripts := make(map[string]lifecycle.Script, len(lifecycle.ScriptNames))
	records := make([]ScriptRecord, 0, len(lifecycle.ScriptNames))
	for _, name := range lifecycle.ScriptNames {
		path := filepath.Join(root, name)
		record := ScriptRecord{Name: name, Path: path}
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			records = append(records, record)
			continue
		}
		if err != nil {
			return nil, records, refuse("P1", "inspect %s: %v", name, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, records, refuse("P1", "%s must be a regular, non-symlink file at the worktree root", name)
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || !pathWithin(root, resolved) {
			return nil, records, refuse("P1", "%s escapes the worktree", name)
		}
		if err := lifecycle.SourceExecutableCheck(path); err != nil {
			return nil, records, refuse("P1", "%s: %v", name, err)
		}
		digest, err := lifecycle.FileDigest(path)
		if err != nil {
			return nil, records, refuse("P1", "read %s: %v", name, err)
		}
		script := lifecycle.Script{Name: name, Path: path, SHA256: digest}
		result := lifecycle.ValidateSyntax(ctx, script, timeouts.Environment)
		if result.Err != nil || result.TimedOut || result.Canceled {
			return nil, records, refuse("P1", "%s failed bash -n (status %d): %v", name, result.Status, result.Err)
		}
		stat, err := os.Stat(path)
		if err != nil {
			return nil, records, refuse("P1", "measure %s: %v", name, err)
		}
		record.Present = true
		record.Mode = fmt.Sprintf("%04o", stat.Mode().Perm())
		record.SHA256 = digest
		record.Bytes = stat.Size()
		scripts[name] = script
		records = append(records, record)
	}
	return scripts, records, nil
}

func pathWithin(root, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
