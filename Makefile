# vgo developer commands. Run "make help" for the list.
#
# Recipes avoid shell-specific syntax so they work with both sh and cmd.exe.

GO       ?= go
GOLANGCI ?= golangci-lint
# Keep in step with .github/workflows/ci.yml.
GOLANGCI_VERSION := v2.14.0
VERSION  ?= 0.1.0-dev
FUZZTIME ?= 1m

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
	lint-deadcode lint-revive test race race-docker test-ssh-docker test-netfolders-docker integration integration-libvirt vuln sec cross \
	cross-one check licenses release-snapshot release-archives smoke fuzz \
	installer smoke-installer winget-manifests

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
	$(info make test-ssh-docker SSH tests in a Linux container, where antivirus blocks them)
	$(info make test-netfolders-docker real NFS and Samba in a privileged container)
	$(info make integration test with a real VirtualBox machine)
	$(info make integration-libvirt test libvirt in a Linux container, with emulated machines)
	$(info make vuln        known vulnerabilities)
	$(info make sec         security scan)
	$(info make cross       build and vet for Linux and macOS)
	$(info make licenses    check and collect the licences of all dependencies)
	$(info make release-snapshot  build the release archives into dist/, no publishing)
	$(info make release-archives  the same for the tag on this commit)
	$(info make smoke       check the archives in dist/, run the one for this computer)
	$(info make installer   build the Windows installers from dist/, needs Windows and .NET)
	$(info make smoke-installer  check them; INSTALL=1 also installs and removes vgo)
	$(info make winget-manifests URL=...  winget files for a published release)
	$(info make fuzz        run every fuzz target for FUZZTIME ($(FUZZTIME)) each)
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
	$(GO) mod tidy -C tools/release -diff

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

# Some antivirus programs (Kaspersky on the computer vgo is written on) refuse
# to start the test program of the SSH package, which holds an SSH server.
test-ssh-docker: export MSYS_NO_PATHCONV := 1
test-ssh-docker:
	docker run --rm -v "$(CURDIR):/src:ro" -v "$(shell go env GOMODCACHE)/cache/download:/modules:ro" \
		-e GOPROXY=file:///modules,https://proxy.golang.org -w /src golang:1.27 go test -count=1 ./internal/communicator/ssh/

# Real tests of the NFS and SMB synced folders: a kernel NFS server, sudo, and
# Samba in the place of Windows. The container is privileged and makes the kernel
# of Docker load the nfsd and cifs modules.
test-netfolders-docker: export MSYS_NO_PATHCONV := 1
test-netfolders-docker:
	docker build -q -t vgo-netfolders "$(CURDIR)/test/netfolders"
	docker run --rm --privileged --cpus 2 --memory 3g --tmpfs /tmp:exec,mode=1777 -v /lib/modules:/lib/modules:ro \
		-v "$(CURDIR):/src:ro" vgo-netfolders sh /src/test/netfolders/run.sh

# Creates, starts and removes a real virtual machine. Needs VirtualBox and the
# test box (VGO_TEST_BOX). The Debian tests need VGO_TEST_DEBIAN_BOX or its box in
# testboxes/, and VGO_TEST_APK_MIRROR names a faster Alpine mirror.
integration:
	go test -tags integration -count=1 -v -timeout 150m ./test/integration

# Runs libvirt and QEMU in a privileged container and works on emulated machines
# there, so it needs Docker but neither Linux nor KVM. VGO_TEST_LIBVIRT_BOX is the
# box file. --init collects the QEMU processes that end; without it libvirt waits
# for them. The volumes keep the Go caches for the next run.
LIBVIRT_IMAGE ?= vgo-libvirt-test
VGO_TEST_LIBVIRT_BOX ?= $(CURDIR)/testboxes/generic-alpine319-4.3.12/libvirt-amd64.box
integration-libvirt: export MSYS_NO_PATHCONV := 1
integration-libvirt:
	docker build -t $(LIBVIRT_IMAGE) test/libvirt
	docker run --rm --init --privileged --cpus 2 --memory 3g \
		-v "$(CURDIR):/src:ro" -v "$(VGO_TEST_LIBVIRT_BOX):/box/libvirt.box:ro" \
		-v $(LIBVIRT_IMAGE)-build:/root/.cache/go-build -v $(LIBVIRT_IMAGE)-mod:/go/pkg/mod \
		-e VGO_TEST_LIBVIRT_BOX=/box/libvirt.box -e CGO_ENABLED=0 -e GOFLAGS -w /src $(LIBVIRT_IMAGE) \
		go test -tags integration -count=1 -v -timeout 90m -run "$(or $(RUN),Libvirt)" ./test/integration

vuln:
	$(TOOL) govulncheck ./...

sec:
	$(TOOL) gosec -quiet -exclude=G104,G204,G304 -exclude-dir=vagrant -exclude-dir=tools -exclude-dir=build ./...

# Variables given on the command line reach the environment of the recipes.
cross:
	$(MAKE) cross-one GOOS=linux CGO_ENABLED=0
	$(MAKE) cross-one GOOS=darwin CGO_ENABLED=0

cross-one:
	$(GO) build ./...
	$(GO) vet ./...

# Licence files of every dependency into build/licenses, one folder per
# system. Fails on a missing licence or one not on the allow list.
licenses:
	$(GO) run ./tools/licenses

# GoReleaser runs tools/licenses itself, as a hook. It is pinned in its own
# module, tools/release/go.mod.
release-snapshot:
	$(GO) tool -modfile=tools/release/go.mod goreleaser release --snapshot --clean

# The same with the version of the tag on this commit, for
# .github/workflows/release.yml. Publishes nothing itself.
release-archives:
	$(GO) tool -modfile=tools/release/go.mod goreleaser release --clean --skip=publish

smoke:
	$(GO) run ./tools/smoke

# Run release-snapshot first. WiX is pinned in
# tools/installer/.config/dotnet-tools.json. The installers are not signed.
installer:
	$(GO) run ./tools/installer build

# INSTALL=1 installs, upgrades and uninstalls vgo for the current user.
smoke-installer:
	$(GO) run ./tools/installer smoke $(if $(filter 1,$(INSTALL)),-install)

# URL is the folder the release files are downloaded from. Publishes nothing.
winget-manifests:
	$(GO) run ./tools/installer winget -url "$(URL)"

# One target after another; a new FuzzXxx function is found by itself.
fuzz:
	$(GO) run ./tools/fuzz -fuzztime $(FUZZTIME)

check:
	$(MAKE) -k fmt-check tidy-check lint lint-extra lint-ci test vuln sec cross
