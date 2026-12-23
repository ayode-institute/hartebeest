# © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
# SPDX-License-Identifier: MIT
#
# Licensed under the MIT License. See LICENSE in the repository root.
# https://ayode.institute

.PHONY: build check test race fmt vet catalog-check machine-check hc hc-check test-install

all: check

# The released binary must report the tag it was built from; `make version=…'
# overrides the tag for a reproducibility check.
version ?= $(shell git describe --tags --always --dirty 2>/dev/null | sed 's/^v//')
ldflags := -X main.version=$(if $(version),$(version),0.1.0-dev)

build:
	mkdir -p bin
	go build -trimpath -ldflags "$(ldflags)" -o bin/hartebeest ./cmd/hartebeest
	go build -trimpath -ldflags "$(ldflags)" -o bin/hc ./utilities/hc

fmt:
	gofmt -l -w cmd internal utilities

vet:
	go vet ./...

test:
	go test -count=1 ./...

race:
	go test -race -count=1 ./...

# The committed catalog is derived: rebuild it from the role tree and require the
# bytes to match, so a role edit cannot land beside a stale capability view.
# The shipped machine and the shipped catalog are both derived artifacts of a
# declaration: validate the document itself, so an edit cannot land a dead end.
machine-check:
	@go run ./cmd/hartebeest machine validate --machine examples/machine.json >/dev/null && echo "machine current"

# The repository's own .agents/ workflow is the reference input for hc. Validate
# it here so a machine or role edit cannot land beside a workflow that no longer
# compiles.
hc-check:
	@go run ./utilities/hc validate --root . >/dev/null && echo "repository workflow current"

hc:
	@mkdir -p bin
	@go build -trimpath -ldflags "$(ldflags)" -o bin/hc ./utilities/hc

catalog-check:
	@mkdir -p .build
	@go run ./cmd/hartebeest catalog build --agents examples/roles --output .build/catalog.json >/dev/null
	@diff -u examples/catalog.json .build/catalog.json && echo "catalog current"

check:
	test -z "$$(gofmt -l cmd internal utilities)"
	go vet ./...
	go test -count=1 ./...
	$(MAKE) --no-print-directory catalog-check
	$(MAKE) --no-print-directory machine-check
	$(MAKE) --no-print-directory hc-check
	bash -n install.sh
	bash -n tests/install-contract.sh
	bash -n tests/prepare-worktree-contract.sh
	bash tests/prepare-worktree-contract.sh

# A disposable prefix, an isolated PATH and a stamped binary: the installer is
# proven to install nothing outside the prefix it was given.
test-install:
	bash tests/install-contract.sh
