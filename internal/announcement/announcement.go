// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package announcement resolves the per-issue transition announcement a plan
// freezes: the tracker provider and locator, plus the hook program and its
// digest. It is deliberately independent of GitHub: the locator is opaque and
// the provider only selects the adapter behind the hook.
package announcement

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// DefaultProvider is used only when the repository map omits the provider.
	DefaultProvider = "github"
	// DefaultHook is the per-project hook the repository board feature owns.
	DefaultHook = ".agents/board/enqueue-transition.sh"
	// DefaultTimeoutSeconds bounds one hook invocation.
	DefaultTimeoutSeconds = 30

	boardMapPath = ".agents/board/transition-map.json"
)

// ErrAnnouncement classifies every announcement this package refuses.
var ErrAnnouncement = errors.New("announcement refused")

// Announcement is the per-issue side effect a route freezes at plan time.
type Announcement struct {
	Provider       string `json:"provider"`
	Locator        string `json:"locator"`
	Program        string `json:"program"`
	ProgramSHA256  string `json:"programSha256"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
}

// Load reads a repository's optional board map. A missing map or an enabled
// flag of false means the project has no announcement. An enabled map must name
// a provider, a locator supplied by the operator and an executable hook inside
// the repository.
func Load(repositoryRoot, locator string) (*Announcement, error) {
	root, err := filepath.Abs(strings.TrimSpace(repositoryRoot))
	if err != nil {
		return nil, fmt.Errorf("%w: repository root: %v", ErrAnnouncement, err)
	}
	mapPath := filepath.Join(root, filepath.FromSlash(boardMapPath))
	raw, err := os.ReadFile(mapPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrAnnouncement, mapPath, err)
	}
	var document struct {
		Enabled  bool   `json:"enabled"`
		Provider string `json:"provider"`
		Hook     struct {
			Program        string `json:"program"`
			TimeoutSeconds int    `json:"timeoutSeconds"`
		} `json:"hook"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil, fmt.Errorf("%w: %s: invalid JSON: %v", ErrAnnouncement, mapPath, err)
	}
	if !document.Enabled {
		return nil, nil
	}
	provider := strings.TrimSpace(document.Provider)
	if provider == "" {
		provider = DefaultProvider
	}
	locator = strings.TrimSpace(locator)
	if locator == "" {
		return nil, fmt.Errorf("%w: %s: enabled board needs an issue locator", ErrAnnouncement, mapPath)
	}
	program := strings.TrimSpace(document.Hook.Program)
	if program == "" {
		program = DefaultHook
	}
	if !filepath.IsAbs(program) {
		program = filepath.Join(root, program)
	}
	program, err = filepath.Abs(program)
	if err != nil {
		return nil, fmt.Errorf("%w: hook %q: %v", ErrAnnouncement, document.Hook.Program, err)
	}
	if rel, relErr := filepath.Rel(root, program); relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("%w: hook %s is outside the repository %s", ErrAnnouncement, program, root)
	}
	info, err := os.Stat(program)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: hook %s is not a regular file", ErrAnnouncement, program)
	}
	if info.Mode().Perm()&0o111 == 0 {
		return nil, fmt.Errorf("%w: hook %s is not executable", ErrAnnouncement, program)
	}
	body, err := os.ReadFile(program)
	if err != nil {
		return nil, fmt.Errorf("%w: hook %s: %v", ErrAnnouncement, program, err)
	}
	sum := sha256.Sum256(body)
	timeout := document.Hook.TimeoutSeconds
	if timeout <= 0 {
		timeout = DefaultTimeoutSeconds
	}
	return &Announcement{
		Provider:       provider,
		Locator:        locator,
		Program:        program,
		ProgramSHA256:  hex.EncodeToString(sum[:]),
		TimeoutSeconds: timeout,
	}, nil
}

// Verify re-reads the hook and compares it with the digest the plan froze. A
// mismatch is a refusal, not a warning: the plan does not run bytes it did not
// approve.
func (a *Announcement) Verify() error {
	if a == nil {
		return fmt.Errorf("%w: no announcement", ErrAnnouncement)
	}
	if strings.TrimSpace(a.Program) == "" || strings.TrimSpace(a.ProgramSHA256) == "" {
		return fmt.Errorf("%w: announcement has no hook digest", ErrAnnouncement)
	}
	body, err := os.ReadFile(a.Program)
	if err != nil {
		return fmt.Errorf("%w: hook %s: %v", ErrAnnouncement, a.Program, err)
	}
	sum := sha256.Sum256(body)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), a.ProgramSHA256) {
		return fmt.Errorf("%w: hook %s no longer matches the planned digest", ErrAnnouncement, a.Program)
	}
	return nil
}
