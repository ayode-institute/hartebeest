// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package configref resolves one configuration value from another component's
// configuration file. It exists so the operator states the registry directory
// once, in Eland's configuration, and every sibling reads that same value:
//
//	{"registryDirectory": "${~/.config/eland/registry.json:registryDirectory}"}
//
// Only files under the operator's configuration directories are readable, so a
// configuration cannot be used to read arbitrary files. A reference to a
// missing file, a missing key, or a non-string value is refused by name.
package configref

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ErrReference classifies every reference this package refuses.
var ErrReference = errors.New("configuration reference refused")

const maxDepth = 8

var referencePattern = regexp.MustCompile(`^\$\{([^:}]+):([^}]+)\}$`)

// Resolve expands a value that is exactly one ${path:key} reference. A value
// that is not a reference is returned unchanged.
func Resolve(value string) (string, error) {
	return resolve(value, 0)
}

func resolve(value string, depth int) (string, error) {
	match := referencePattern.FindStringSubmatch(strings.TrimSpace(value))
	if match == nil {
		return value, nil
	}
	if depth >= maxDepth {
		return "", fmt.Errorf("%w: reference chain exceeds %d hops at %q", ErrReference, maxDepth, value)
	}
	path, key := match[1], match[2]
	path, err := expandHome(path)
	if err != nil {
		return "", err
	}
	if !withinConfigDirs(path) {
		return "", fmt.Errorf("%w: %s is outside the operator configuration directories", ErrReference, path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("%w: %s: %v", ErrReference, path, err)
	}
	var document any
	if err := json.Unmarshal(raw, &document); err != nil {
		return "", fmt.Errorf("%w: %s: %v", ErrReference, path, err)
	}
	selected, ok := lookup(document, key)
	if !ok {
		return "", fmt.Errorf("%w: %s has no %q", ErrReference, path, key)
	}
	text, ok := selected.(string)
	if !ok {
		return "", fmt.Errorf("%w: %s:%s is not a string", ErrReference, path, key)
	}
	return resolve(text, depth+1)
}

func lookup(document any, key string) (any, bool) {
	current := document
	for _, part := range strings.Split(key, ".") {
		mapping, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		current, ok = mapping[part]
		if !ok {
			return nil, false
		}
	}
	return current, true
}

func expandHome(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "~" || strings.HasPrefix(value, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("%w: cannot resolve home: %v", ErrReference, err)
		}
		if value == "~" {
			return home, nil
		}
		return filepath.Join(home, value[2:]), nil
	}
	return value, nil
}

// withinConfigDirs bounds reads to the operator's configuration directories:
// $XDG_CONFIG_HOME and ~/.config.
func withinConfigDirs(path string) bool {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	roots := []string{filepath.Join(mustHome(), ".config")}
	if base := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); base != "" {
		roots = append(roots, base)
	}
	for _, root := range roots {
		rootAbsolute, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		relative, err := filepath.Rel(rootAbsolute, absolute)
		if err != nil {
			continue
		}
		if relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func mustHome() string {
	home, _ := os.UserHomeDir()
	return home
}
