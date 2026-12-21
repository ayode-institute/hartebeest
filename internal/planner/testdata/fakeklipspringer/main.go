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
	"encoding/json"
	"os"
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
	payload, err := json.Marshal(map[string]any{
		"url":       os.Getenv("FAKE_URL"),
		"sessionID": "ses_fixture",
		"runDir":    os.Getenv("FAKE_RUN_DIR"),
		// The lease id a locked step was launched with, recorded so the fixture
		// can prove the route published it rather than assuming it did.
		"leaseId":       os.Getenv("KUDU_LEASE_ID"),
		"configuration": map[string]any{},
		// The arbiter's read-only contract is passed in the child environment;
		// recording it lets a test prove the launch actually carried it.
		"arbiter":          os.Getenv("KLIP_ARBITER"),
		"questionDisabled": os.Getenv("KLIP_QUESTION_DISABLED"),
		"questionSocket":   os.Getenv("KLIP_HARTEBEEST_SOCKET"),
		"readPaths":        os.Getenv("KLIP_ARBITER_READ_PATHS"),
	})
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
