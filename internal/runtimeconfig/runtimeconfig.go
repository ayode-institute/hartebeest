// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package runtimeconfig loads the operator's local runtime policy: the values
// that belong to THIS host and must never be committed to a repository.
//
// It is deliberately separate from the authored configuration document. The
// configuration describes the fleet; this file describes the machine, so a
// disk-backed scratch root or a shared build cache is an operator decision, not
// a repository default. The file is optional: an absent file is an empty
// policy, not an error.
package runtimeconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ErrRuntimeConfig classifies every local policy this package refuses.
var ErrRuntimeConfig = errors.New("runtime configuration refused")

var namePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// Entry is one declared child-environment value. Mode is one of replace,
// prepend, append, unset, pass.
type Entry struct {
	Name  string `json:"name"`
	Mode  string `json:"mode"`
	Value string `json:"value,omitempty"`
}

// Binaries names the programs a launch hands to Klipspringer, and the
// Klipspringer that performs a step operation. Each value is an absolute path:
// this is host policy, and a bare name would defer the choice to the child's
// PATH, which is not the host the policy describes. An absent value leaves
// Hartebeest's built-in name in place.
type Binaries struct {
	Klipspringer string `json:"klipspringer,omitempty"`
	Blesbok      string `json:"blesbok,omitempty"`
	Opencode     string `json:"opencode,omitempty"`
}

// Config is the local runtime policy.
type Config struct {
	Version          int      `json:"version"`
	TmpRoot          string   `json:"tmpRoot,omitempty"`
	Binaries         Binaries `json:"binaries,omitempty"`
	ChildEnvironment []Entry  `json:"childEnvironment,omitempty"`
}

func userConfigDir() string {
	directory, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return directory
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil || !errors.Is(err, os.ErrNotExist)
}

// resolveExisting prefers the standardized path and falls back to the
// deprecated path only when the standardized one is absent.
func resolveExisting(canonical, legacy string) (string, bool) {
	if canonical != "" && pathExists(canonical) {
		return canonical, false
	}
	if legacy != "" && pathExists(legacy) {
		return legacy, true
	}
	return canonical, false
}

// DefaultPath is Hartebeest's standardized operator runtime policy path:
// $XDG_CONFIG_HOME/hartebeest/runtime.json (default ~/.config/hartebeest/runtime.json).
func DefaultPath() string {
	directory := userConfigDir()
	if directory == "" {
		return ""
	}
	return filepath.Join(directory, "hartebeest", "runtime.json")
}

// LegacyPath is the deprecated runtime policy path from before the
// standardized ~/.config/hartebeest/ layout.
func LegacyPath() string {
	directory := userConfigDir()
	if directory == "" {
		return ""
	}
	return filepath.Join(directory, "eland", "runtime.json")
}

// ResolvePath selects the runtime policy path: an explicit override wins,
// then the standardized path, then the deprecated path if only that exists.
func ResolvePath(override string) (string, bool) {
	if value := strings.TrimSpace(override); value != "" {
		return value, false
	}
	return resolveExisting(DefaultPath(), LegacyPath())
}

// Load reads one policy. A missing file is an empty policy; a malformed file
// is refused so a typo never silently changes the environment.
func Load(path string) (Config, error) {
	if strings.TrimSpace(path) == "" {
		return Config{}, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{}, nil
		}
		return Config{}, fmt.Errorf("%w: %v", ErrRuntimeConfig, err)
	}
	var config Config
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return Config{}, fmt.Errorf("%w: %s: %v", ErrRuntimeConfig, path, err)
	}
	if config.Version != 1 {
		return Config{}, fmt.Errorf("%w: %s: version must be 1", ErrRuntimeConfig, path)
	}
	if config.TmpRoot != "" && !filepath.IsAbs(config.TmpRoot) {
		return Config{}, fmt.Errorf("%w: %s: tmpRoot must be an absolute path", ErrRuntimeConfig, path)
	}
	for _, binary := range []struct {
		name string
		path string
	}{
		{"binaries.klipspringer", config.Binaries.Klipspringer},
		{"binaries.blesbok", config.Binaries.Blesbok},
		{"binaries.opencode", config.Binaries.Opencode},
	} {
		if binary.path == "" {
			continue
		}
		if !filepath.IsAbs(binary.path) {
			return Config{}, fmt.Errorf("%w: %s: %s must be an absolute path: %q", ErrRuntimeConfig, path, binary.name, binary.path)
		}
		info, err := os.Stat(binary.path)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
			return Config{}, fmt.Errorf("%w: %s: %s %q is not an executable file", ErrRuntimeConfig, path, binary.name, binary.path)
		}
	}
	for _, entry := range config.ChildEnvironment {
		if !namePattern.MatchString(entry.Name) {
			return Config{}, fmt.Errorf("%w: %s: %q is not an environment name", ErrRuntimeConfig, path, entry.Name)
		}
		switch entry.Mode {
		case "replace", "prepend", "append":
			if entry.Value == "" {
				return Config{}, fmt.Errorf("%w: %s: %s=%s needs a value", ErrRuntimeConfig, path, entry.Name, entry.Mode)
			}
		case "unset", "pass":
			if entry.Value != "" {
				return Config{}, fmt.Errorf("%w: %s: %s=%s takes no value", ErrRuntimeConfig, path, entry.Name, entry.Mode)
			}
		default:
			return Config{}, fmt.Errorf("%w: %s: %s has unknown mode %q", ErrRuntimeConfig, path, entry.Name, entry.Mode)
		}
	}
	return config, nil
}

// Encoded renders the entries in the NAME=mode:value form the launch envelope
// carries. Klipspringer remains the authority on which names are refused.
func (c Config) Encoded() []string {
	out := make([]string, 0, len(c.ChildEnvironment))
	for _, entry := range c.ChildEnvironment {
		switch entry.Mode {
		case "unset", "pass":
			out = append(out, entry.Name+"="+entry.Mode)
		default:
			out = append(out, entry.Name+"="+entry.Mode+":"+entry.Value)
		}
	}
	return out
}
