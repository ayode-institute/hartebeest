// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package registry addresses an issue's record leaf.
//
// The address is a pure function of the project name and the issue number, and
// this package is its only implementation in the fleet. A writer receives the leaf
// it must write into; it never computes one. Three implementations of one pure
// function are three chances to disagree, and the disagreement would be silent:
// two components writing two leaves for one issue, each internally consistent, and
// the per-issue view showing half the work.
//
// The geometry is a constant. Always four shard levels of two digits, always eight
// digits of padding, no version level. If the geometry ever changes, the leaf name
// is unchanged and the depth identifies the writer, so old leaves stay
// interpretable. An issue number above 99,999,999 is a schema event, and this
// refuses it rather than inventing a path.
package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrAddress reports a leaf that cannot be addressed.
var ErrAddress = errors.New("registry address refused")

// maxIssue is the largest issue number the eight-digit geometry can name.
const maxIssue = 99_999_999

// leafMode is the only mode a leaf may have: owner only.
const leafMode = 0o700

// Project names a repository in the address: its name, dots replaced by hyphens,
// and nothing else. A name carrying a separator, a parent reference or a character
// that would not survive a path is refused, because an address that can escape its
// root is not an address.
func project(raw string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "" {
		return "", fmt.Errorf("%w: the project name is empty", ErrAddress)
	}
	name = strings.ReplaceAll(name, ".", "-")
	for _, r := range name {
		allowed := r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-'
		if !allowed {
			return "", fmt.Errorf("%w: the project name %q carries %q, which is not an address character", ErrAddress, raw, r)
		}
	}
	if strings.HasPrefix(name, "-") || strings.HasSuffix(name, "-") {
		return "", fmt.Errorf("%w: the project name %q begins or ends with a hyphen", ErrAddress, raw)
	}
	return name, nil
}

// Address returns the leaf relative to a registry root:
//
//	<project>/<dd>/<dd>/<dd>/<dd>/<project>-<8 digits>
func Address(projectName string, number int) (string, error) {
	name, err := project(projectName)
	if err != nil {
		return "", err
	}
	if number < 1 || number > maxIssue {
		return "", fmt.Errorf("%w: issue %d is outside 1..%d, which the eight-digit geometry names; a number beyond it is a schema event, not a path", ErrAddress, number, maxIssue)
	}
	digits := fmt.Sprintf("%08d", number)
	parts := []string{name}
	for index := 0; index < 8; index += 2 {
		parts = append(parts, digits[index:index+2])
	}
	parts = append(parts, name+"-"+digits)
	return filepath.Join(parts...), nil
}

// DefaultRoot is where the fleet keeps its registry when nothing else is said:
// $XDG_STATE_HOME/registry, or ~/.local/state/registry. It is a state directory,
// not a configuration directory, because a leaf is the run's own record and not a
// setting somebody shares.
func DefaultRoot() (string, error) {
	if root := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); root != "" {
		if !filepath.IsAbs(root) {
			return "", fmt.Errorf("%w: XDG_STATE_HOME must be absolute: %q", ErrAddress, root)
		}
		return filepath.Join(root, "registry"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("%w: no home directory to place the registry in: %v", ErrAddress, err)
	}
	return filepath.Join(home, ".local", "state", "registry"), nil
}

// Leaf returns the absolute leaf a run writes into.
func Leaf(root, projectName string, number int) (string, error) {
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("%w: the registry root must be absolute: %q", ErrAddress, root)
	}
	relative, err := Address(projectName, number)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, relative), nil
}

// Ensure creates the leaf at mode 0700 and is idempotent: two launchers for one
// issue both succeed and neither truncates the other. A leaf that already exists
// with wider access is refused, not repaired — narrowing it would silently change
// the permissions of records somebody else may already be writing, and a repair
// that runs unattended on a shared host is a worse failure than a refusal that
// names the path.
func Ensure(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("%w: a leaf path must be absolute: %q", ErrAddress, path)
	}
	if err := os.MkdirAll(path, leafMode); err != nil {
		return fmt.Errorf("%w: the leaf %s cannot be created: %v", ErrAddress, path, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%w: the leaf %s cannot be read back: %v", ErrAddress, path, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: the leaf %s is not a directory", ErrAddress, path)
	}
	if mode := info.Mode().Perm(); mode&0o077 != 0 {
		return fmt.Errorf("%w: the leaf %s exists with mode %04o; a leaf is %04o", ErrAddress, path, mode, leafMode)
	}
	return nil
}

// Selection is the part of an issue-selection artifact this package reads. The
// plan declares its issue set, and the launcher — not a writer — turns it into one
// leaf.
type Selection struct {
	Repository string `json:"repository"`
	Issues     []struct {
		Number   int  `json:"number"`
		Selected bool `json:"selected"`
	} `json:"issues"`
}

// ReadSelection parses an issue-selection artifact and returns the project and the
// one issue it selects. Zero issues and more than one are both refusals: work that
// spans issues is a single instance serving a single umbrella issue, and the
// remedy is named so the caller can say it.
func ReadSelection(path string) (string, int, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", 0, fmt.Errorf("%w: the issue selection %s cannot be read: %v", ErrAddress, path, err)
	}
	var selection Selection
	if err := json.Unmarshal(raw, &selection); err != nil {
		return "", 0, fmt.Errorf("%w: the issue selection %s is not readable JSON: %v", ErrAddress, path, err)
	}
	repository := strings.TrimSpace(selection.Repository)
	if repository == "" {
		return "", 0, fmt.Errorf("%w: the issue selection %s names no repository", ErrAddress, path)
	}
	name := repository
	if index := strings.LastIndex(repository, "/"); index >= 0 {
		name = repository[index+1:]
	}
	selected := []int{}
	for _, issue := range selection.Issues {
		if issue.Selected {
			selected = append(selected, issue.Number)
		}
	}
	switch len(selected) {
	case 1:
		if _, err := Address(name, selected[0]); err != nil {
			return "", 0, err
		}
		return name, selected[0], nil
	case 0:
		return "", 0, fmt.Errorf("%w: the issue selection %s selects no issue; nothing launches without an issue", ErrAddress, path)
	default:
		numbers := make([]string, 0, len(selected))
		for _, number := range selected {
			numbers = append(numbers, fmt.Sprintf("#%d", number))
		}
		return "", 0, fmt.Errorf("%w: the issue selection %s selects %s; one instance serves one issue, so work spanning issues needs a single umbrella issue that covers them", ErrAddress, path, strings.Join(numbers, ", "))
	}
}
