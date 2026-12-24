// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/ayode-institute/hartebeest/internal/config"
	"github.com/ayode-institute/hartebeest/internal/klipspringer"
	"github.com/ayode-institute/hartebeest/internal/lifecycle"
	"github.com/ayode-institute/hartebeest/internal/preflight"
)

// LifecycleRecord is deliberately textual-output-free: values and stream bytes
// are represented by names, digests and lengths only.
type LifecycleRecord struct {
	Script   string           `json:"script"`
	SHA256   string           `json:"sha256"`
	Status   int              `json:"status"`
	TimedOut bool             `json:"timedOut,omitempty"`
	Canceled bool             `json:"canceled,omitempty"`
	Duration int64            `json:"durationMilliseconds"`
	Stdout   lifecycle.Output `json:"stdout"`
	Stderr   lifecycle.Output `json:"stderr"`
	Delta    *lifecycle.Delta `json:"delta,omitempty"`
}

func lifecycleRecord(result lifecycle.Result, delta *lifecycle.Delta) *LifecycleRecord {
	return &LifecycleRecord{
		Script: result.Script.Name, SHA256: result.Script.SHA256,
		Status: result.Status, TimedOut: result.TimedOut, Canceled: result.Canceled,
		Duration: result.Duration.Milliseconds(), Stdout: result.Stdout, Stderr: result.Stderr,
		Delta: delta,
	}
}

func specialAgent(configuration *config.Config, agent string) bool {
	names := map[string]bool{}
	for _, name := range []string{
		configuration.RoutePlannerAgent(), configuration.TransitionValidatorAgent(),
		configuration.ArbiterAgent(),
	} {
		if name != "" {
			names[name] = true
		}
	}
	if legacy, ok := configuration.SpecialAgent(config.LegacySupervisor); ok {
		names[legacy.Agent] = true
	}
	return names[agent]
}

func lifecycleError(kind string, result lifecycle.Result) error {
	if result.Err == nil {
		return nil
	}
	return fmt.Errorf("lifecycle.%s %s exited with status %d: %w", kind, result.Script.Name, result.Status, result.Err)
}

// stepLifecycle owns one visit's delta and exactly one de-init invocation.
type stepLifecycle struct {
	timeouts lifecycle.Timeouts
	delta    *lifecycle.Delta
	deinit   *lifecycle.Script
	workDir  string
	run      bool
}

func (s *stepLifecycle) teardown() lifecycle.Result {
	if s == nil || s.run || s.deinit == nil {
		return lifecycle.Result{}
	}
	s.run = true
	env := s.delta.ScriptEnvironment(os.Environ())
	return lifecycle.Run(context.Background(), *s.deinit, s.workDir, env, s.timeouts.Deinit, s.timeouts.Grace)
}

func declaredEnvironmentNames(stepEnv, policy []string) []string {
	var names []string
	for _, entries := range [][]string{stepEnv, policy} {
		for _, assignment := range entries {
			name, _, _ := strings.Cut(assignment, "=")
			if name != "" {
				names = append(names, name)
			}
		}
	}
	return names
}

// applyLaunchEnvironments composes the route-wide delta, the ordinary role's
// delta, the preparation-pinned puku home and finally the operator's launch
// policy. Special agents call this with a nil role delta: they receive the
// run-wide environment but never gain role-packet hooks.
func applyLaunchEnvironments(launch *klipspringer.Options, operatorEnv []string, preparation *preflight.Summary, topLevel, role *lifecycle.Delta) {
	if preparation == nil && topLevel == nil && role == nil {
		return
	}
	launch.Env = append(topLevel.Overrides(), role.Overrides()...)
	launch.Unset = append(topLevel.UnsetNames(), role.UnsetNames()...)
	child := topLevel.ChildEnvironment(nil)
	child = role.ChildEnvironment(child)
	if preparation != nil && preparation.PukuHomeSource == "preparation" && preparation.PukuHome != "" {
		if _, operatorSet := os.LookupEnv("PUKU_HOME"); !operatorSet {
			launch.Env = append(launch.Env, "PUKU_HOME="+preparation.PukuHome)
			child = append(child, "PUKU_HOME=replace:"+preparation.PukuHome)
			unset := launch.Unset[:0]
			for _, name := range launch.Unset {
				if name != "PUKU_HOME" {
					unset = append(unset, name)
				}
			}
			launch.Unset = unset
		}
	}
	launch.Env = append(launch.Env, operatorEnv...)
	launch.ChildEnvironment = append(child, launch.ChildEnvironment...)
}
