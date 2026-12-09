// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package runtimeconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ayode-institute/hartebeest/internal/configref"
)

// LocalConfig is Hartebeest's operator configuration: values shared with the
// rest of the family through references rather than copies.
type LocalConfig struct {
	Version           int    `json:"version"`
	RegistryDirectory string `json:"registryDirectory"`
}

// DefaultLocalPath is the operator's Hartebeest configuration file.
func DefaultLocalPath() string {
	if base := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); base != "" {
		return filepath.Join(base, "hartebeest.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "hartebeest.json")
}

// LoadLocal reads the operator configuration. A missing file is empty; a
// malformed one is refused. registryDirectory may be a ${file:key} reference.
func LoadLocal(path string) (LocalConfig, error) {
	if strings.TrimSpace(path) == "" {
		return LocalConfig{}, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return LocalConfig{}, nil
		}
		return LocalConfig{}, fmt.Errorf("%w: %v", ErrRuntimeConfig, err)
	}
	var config LocalConfig
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return LocalConfig{}, fmt.Errorf("%w: %s: %v", ErrRuntimeConfig, path, err)
	}
	if config.Version != 1 {
		return LocalConfig{}, fmt.Errorf("%w: %s: version must be 1", ErrRuntimeConfig, path)
	}
	if config.RegistryDirectory != "" {
		resolved, err := configref.Resolve(config.RegistryDirectory)
		if err != nil {
			return LocalConfig{}, fmt.Errorf("%w: %s: %v", ErrRuntimeConfig, path, err)
		}
		if !filepath.IsAbs(resolved) {
			return LocalConfig{}, fmt.Errorf("%w: %s: registryDirectory must be an absolute path", ErrRuntimeConfig, path)
		}
		config.RegistryDirectory = resolved
	}
	return config, nil
}
