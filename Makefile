# SPDX-FileCopyrightText: 2026 Aloha Social contributors
# SPDX-License-Identifier: MIT

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/alohasocial/cli/internal/version.Version=$(VERSION) \
           -X github.com/alohasocial/cli/internal/version.Commit=$(shell git rev-parse HEAD 2>/dev/null)

.PHONY: all build install test race e2e golden lint docs snapshot clean

all: build

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o aloha ./cmd/aloha

install:
	go install -trimpath -ldflags "$(LDFLAGS)" ./cmd/aloha

test:
	ALOHA_KEYRING=file go test -count=1 ./...

race:
	ALOHA_KEYRING=file go test -race -count=1 ./...

# Runs the real binary against a test account on a real server; see e2e/e2e_test.go.
# ALOHA_E2E=1 ALOHA_SERVER=https://social.test ALOHA_TOKEN=… make e2e
e2e:
	go test -tags e2e -count=1 -v ./e2e

# Rewrite golden files after an intended change in output.
golden:
	go test ./internal/render ./internal/cli -update

lint:
	test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	go vet ./...
	@command -v staticcheck >/dev/null && staticcheck ./... || echo "staticcheck not installed; skipped"
	@command -v reuse >/dev/null && reuse lint || echo "reuse not installed; skipped"

docs:
	go run ./cmd/gendocs -md docs/reference -man docs/man

snapshot:
	goreleaser release --snapshot --clean

clean:
	go clean
	rm -f aloha
	rm -rf dist dist-docs
