// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Command fakeklipspringer is the loopback Klipspringer fixture: it reads the
// run-config envelope, writes a ready file naming the test server as its
// endpoint, and stays alive until it is signalled. It performs no inference.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

func main() {
	envelope := ""
	arguments := os.Args[1:]
	for index := 0; index < len(arguments); index++ {
		if arguments[index] == "--run-config" && index+1 < len(arguments) {
			envelope = arguments[index+1]
		}
	}
	raw, err := os.ReadFile(envelope)
	if err != nil {
		os.Exit(2)
	}
	var document struct {
		Options map[string]any `json:"options"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		os.Exit(3)
	}
	readyFile, ok := document.Options["ready-file"].(string)
	if !ok {
		os.Exit(3)
	}
	fields := map[string]any{
		"url":       os.Getenv("FAKE_URL"),
		"sessionID": "ses_fixture",
		"runDir":    os.Getenv("FAKE_RUN_DIR"),
		// The lease id a locked step was launched with, recorded so the fixture
		// can prove the route published it rather than assuming it did.
		"leaseId":       os.Getenv("KUDU_LEASE_ID"),
		"leaseChoices":  os.Getenv("KUDU_LEASE_CHOICES"),
		"configuration": map[string]any{},
		// The arbiter's read-only contract is passed in the child environment;
		// recording it lets a test prove the launch actually carried it.
		"arbiter":          os.Getenv("KLIP_ARBITER"),
		"questionDisabled": os.Getenv("KLIP_QUESTION_DISABLED"),
		"questionSocket":   os.Getenv("KLIP_HARTEBEEST_SOCKET"),
		"readPaths":        os.Getenv("KLIP_ARBITER_READ_PATHS"),
	}
	if name := os.Getenv("HARTEBEEST_FAKE_DIGEST_VARIABLE"); name != "" {
		sum := sha256.Sum256([]byte(os.Getenv(name)))
		fields["lifecycleDigest"] = hex.EncodeToString(sum[:])
	}
	if path := os.Getenv("HARTEBEEST_FAKE_ENV_DUMP"); path != "" {
		if err := exec.Command("bash", "-c", `env -0 > "$HARTEBEEST_FAKE_ENV_DUMP"`).Run(); err != nil {
			os.Exit(6)
		}
	}
	if path := os.Getenv("FAKE_LAUNCH_MARKER"); path != "" {
		if err := os.WriteFile(path, []byte("launched\n"), 0o600); err != nil {
			os.Exit(7)
		}
	}
	payload, err := json.Marshal(fields)
	if err != nil {
		os.Exit(4)
	}
	if err := os.WriteFile(readyFile, append(payload, '\n'), 0600); err != nil {
		os.Exit(5)
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, os.Interrupt)
	<-signals
}
