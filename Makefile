BINARY  := disc-cuer
MODULE  := github.com/b0bbywan/go-disc-cuer
GO      ?= go
DIST    := dist

# Version stamped into config.AppVersion at build time. Defaults to the git
# description (tag/sha, with -dirty when the tree has uncommitted changes), and
# falls back to "dev" outside a git checkout.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X $(MODULE)/config.AppVersion=$(VERSION)

# golangci-lint version, kept in sync with the CI workflow.
GOLANGCI_LINT_VERSION := v2.12.2

.PHONY: all build dist test test-32bit lint vet tidy clean

all: build

## build: compile a static binary with the version stamped in.
build:
	CGO_ENABLED=0 $(GO) build -ldflags "$(LDFLAGS)" -o $(BINARY) .

## dist: build the static linux/amd64, linux/arm64 and linux/armhf release binaries into $(DIST)/.
# GOARM=6 also runs on the ARMv6 boards (Raspberry Pi 1 and Zero).
dist:
	mkdir -p $(DIST)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
		$(GO) build -ldflags "$(LDFLAGS)" -o $(DIST)/$(BINARY)-linux-amd64 .
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
		$(GO) build -ldflags "$(LDFLAGS)" -o $(DIST)/$(BINARY)-linux-arm64 .
	CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=6 \
		$(GO) build -ldflags "$(LDFLAGS)" -o $(DIST)/$(BINARY)-linux-armhf .

## test: run the full suite with the race detector and coverage.
test:
	$(GO) test -race -coverprofile=coverage.out ./...

## test-32bit: run the suite where int is 32 bits, as on armhf.
# 386 runs on an amd64 machine without emulation. It has no race detector.
test-32bit:
	CGO_ENABLED=0 GOARCH=386 $(GO) test ./...

## lint: run golangci-lint (installs the pinned version if absent).
lint:
	@command -v golangci-lint >/dev/null 2>&1 || \
		$(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
	golangci-lint run

## vet: run go vet across all packages.
vet:
	$(GO) vet ./...

## tidy: prune and sync go.mod / go.sum.
tidy:
	$(GO) mod tidy

## clean: remove build and coverage artifacts.
clean:
	rm -rf $(BINARY) coverage.out $(DIST)
