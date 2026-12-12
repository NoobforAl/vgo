# vgo developer commands. Run "make help" for the list.
#
# Recipes avoid shell-specific syntax so they work with both sh and cmd.exe.

GO       ?= go
GOLANGCI ?= golangci-lint
# Keep in step with .github/workflows/ci.yml.
GOLANGCI_VERSION := v2.14.0
VERSION  ?= 0.1.0-dev

# The other tools are pinned in tools/go/go.mod, outside vgo's own module.
TOOL    := $(GO) tool -modfile=tools/go/go.mod
GO_DIRS := cmd internal
MODULE  := github.com/NoobforAl/vgo

ifeq ($(OS),Windows_NT)
EXE := .exe
endif

.DEFAULT_GOAL := help

.PHONY: help tools build fmt fix fmt-check tidy-check vet lint lint-ci lint-extra \
	lint-staticcheck lint-nilaway lint-errcheck lint-shadow lint-wrapcheck \
	lint-deadcode lint-revive test race race-docker integration vuln sec cross \
	cross-one check

help:
	$(info make build       build dist/vgo$(EXE))
	$(info make fmt         format the code)
	$(info make fix         format and fix what can be fixed, changes files)
	$(info make lint        golangci-lint, reports only)
	$(info make lint-extra  extra linters, or one of them: make lint-nilaway)
	$(info make lint-ci     check the GitHub workflows)
	$(info make test        unit tests)
	$(info make race        race tests, needs gcc)
	$(info make race-docker race tests in a Linux container)
	$(info make integration test with a real VirtualBox machine)
	$(info make vuln        known vulnerabilities)
	$(info make sec         security scan)
	$(info make cross       build and vet for Linux and macOS)
	$(info make check       everything CI checks, except the race tests)
	$(info make tools       install golangci-lint $(GOLANGCI_VERSION))
	@cd .

tools:
	$(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_VERSION)

build:
	$(GO) build -ldflags "-X main.version=$(VERSION)" -o dist/vgo$(EXE) ./cmd/vgo

fmt:
	$(GOLANGCI) fmt

# -k runs every step even when an earlier one finds something it cannot fix.
fix:
	$(MAKE) -k fix-go fix-fmt fix-tidy fix-lint vet

.PHONY: fix-go fix-fmt fix-tidy fix-lint
fix-go:
	$(GO) fix ./...
fix-fmt:
	$(GOLANGCI) fmt
fix-tidy:
	$(GO) mod tidy
fix-lint:
	$(GOLANGCI) run --fix

fmt-check:
	$(GOLANGCI) fmt --diff

tidy-check:
	$(GO) mod tidy -diff
	$(GO) mod tidy -C tools/go -diff

vet:
	$(GO) vet ./...

lint:
	$(GOLANGCI) run

lint-ci:
	$(TOOL) actionlint

# Every extra linter runs even if one fails. They skip test files.
lint-extra:
	$(MAKE) -k lint-staticcheck lint-nilaway lint-errcheck lint-shadow lint-wrapcheck lint-deadcode lint-revive

lint-staticcheck:
	$(TOOL) staticcheck -tests=false ./...

lint-nilaway:
	$(TOOL) nilaway -include-pkgs=$(MODULE) -test=false ./...

lint-errcheck:
	$(TOOL) errcheck -ignoretests ./...

lint-shadow:
	$(TOOL) shadow -test=false ./...

lint-wrapcheck:
	$(TOOL) wrapcheck -test=false ./...

# deadcode reports only: it exits 0 even when it finds something.
lint-deadcode:
	$(TOOL) deadcode -test ./...

lint-revive:
	$(TOOL) revive -config tools/go/revive.toml -set_exit_status -exclude "**/*_test.go" ./cmd/... ./internal/...

test:
	$(GO) test ./...

race: export CGO_ENABLED := 1
race:
	$(GO) test -race ./...

# MSYS_NO_PATHCONV stops Git's shell on Windows from rewriting /src.
race-docker: export MSYS_NO_PATHCONV := 1
race-docker:
	docker run --rm -v "$(CURDIR):/src:ro" -w /src golang:1.27 go test -race ./...

# Creates, starts and removes a real virtual machine. Needs VirtualBox and the
# test box (VGO_TEST_BOX).
integration:
	go test -tags integration -count=1 -v -timeout 40m ./test/integration

vuln:
	$(TOOL) govulncheck ./...

sec:
	$(TOOL) gosec -quiet -exclude=G104,G204,G304 -exclude-dir=vagrant -exclude-dir=tools ./...

# Variables given on the command line reach the environment of the recipes.
cross:
	$(MAKE) cross-one GOOS=linux CGO_ENABLED=0
	$(MAKE) cross-one GOOS=darwin CGO_ENABLED=0

cross-one:
	$(GO) build ./...
	$(GO) vet ./...

check:
	$(MAKE) -k fmt-check tidy-check lint lint-extra lint-ci test vuln sec cross
