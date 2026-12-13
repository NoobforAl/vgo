# Dependencies

`go.mod` holds only the modules of Phase 1: `pflag` v1.1.0, `x/sys` v0.51.0 and
`x/term` v0.49.0. Every other entry below is a proposal that is added in the phase
that first needs it, after a re-check.

`govulncheck` has not run yet: `vuln.go.dev` answered `403 Forbidden` from this
machine.

Checked 2026-12-12: versions and Go requirement from `go list -m`, licence from
the downloaded module's licence file, activity from the GitHub API, advisories
from OSV for the listed version.

## Modules

| Module | Version | Licence | Go needed | Last push | Phase | Purpose and reason |
|---|---|---|---|---|---|---|
| `github.com/hashicorp/hcl/v2` | v2.25.0 | MPL-2.0 | 1.25 | 2026-11-19 | 2 | Primary config format. Required by the spec (decision D1). |
| `github.com/zclconf/go-cty` | v1.20.0 | MIT | 1.25 | 2026-11-06 | 2 | Value and type system HCL is built on. |
| `github.com/spf13/pflag` | v1.1.0 | BSD-3-Clause | 1.12 | 2026-12-08 | 1 | GNU-style flags: flags after arguments, short forms, `--`. Stdlib `flag` cannot do this. |
| `golang.org/x/term` | v0.49.0 | BSD-3-Clause | 1.26.0 | 2026-12-09 | 1 | Terminal detection, password prompts, raw mode for `ssh`. |
| `golang.org/x/sys` | v0.51.0 | BSD-3-Clause | 1.26.0 | 2026-12-10 | 1 | Windows and Unix calls the stdlib does not expose. |
| `github.com/gofrs/flock` | v0.13.2 | BSD-3-Clause | 1.26.0 | 2026-12-01 | 3 | Cross-platform file locks for machine and box state. |
| `golang.org/x/crypto` | v0.61.0 | BSD-3-Clause | 1.26.0 | 2026-12-11 | 5 | SSH client and keys. No stdlib equivalent. |
| `github.com/awnumar/memguard` | v0.23.0 | Apache-2.0 | 1.23.1 | 2025-08-27 (release) | 5 | Keep private keys out of dumps and swap (ADR-026, which lists the limits). Brings `memcall` (Apache-2.0), at v0.5.0 since 2026-12-14. `govulncheck` reports nothing for either (2026-12-14). |
| `github.com/pkg/sftp` | v1.13.13 | BSD-2-Clause | 1.25.0 | 2026-12-10 | 6 | File upload over SSH. Confirm in Phase 6 whether SCP behaviour must be matched instead. |
| `github.com/moby/moby/client` | v0.6.4 | Apache-2.0 | 1.25 | 2026-12-10 (release) | 8 | Docker Engine API (ADR-030). Brings `moby/moby/api` v1.57.1, `containerd/errdefs` v1.0.0 (both used directly) and the modules listed below. |
| `github.com/masterzen/winrm` | v0.0.0-20261203182748-da935e8e1142 | Apache-2.0 | 1.24.0 | 2026-12-03 | 9 | WinRM client. **Has no tagged release**, so pin the commit. |
| `github.com/hashicorp/go-plugin` | v1.8.0 | MPL-2.0 | 1.24 | 2026-11-22 | 10 | Out-of-process plugins. Brings in gRPC; re-evaluate its size before adopting. |

None of these repositories is archived. OSV listed no advisory for any version
above when it was checked (`memguard` was added later, see its row).

Installed so far: `pflag`, `x/sys`, `x/term`, `hcl`, `go-cty` and `flock`. HCL also builds
in `agext/levenshtein` v1.2.3 (Apache-2.0), `apparentlymart/go-textseg` v17.0.1
(MIT), `mitchellh/go-wordwrap` v1.0.1 (MIT) and `golang.org/x/text` v0.45.0
(BSD-3-Clause). **`govulncheck` has not passed for any of these**: the database
answered `403 Forbidden`, so the rule below is not met yet.

The Docker library also builds in, at the versions in `go.mod`:
`Microsoft/go-winio` and `felixge/httpsnoop` (MIT); `containerd/errdefs/pkg`,
`distribution/reference`, `docker/go-connections`, `docker/go-units`,
`go-logr/logr`, `go-logr/stdr`, `moby/docker-image-spec`,
`opencontainers/go-digest`, `opencontainers/image-spec`, the OpenTelemetry
modules (Apache-2.0) and `cespare/xxhash` (MIT). Advisories for them are checked
by `govulncheck` in CI.

The OpenTelemetry modules are at v1.48.0, not the v1.35.0 that the Docker
library asks for: `govulncheck` reported GO-2026-6974 in v1.35.0 (2026-12-14).
This brought `go-logr/logr` to v1.4.4 and added `cespare/xxhash` v2.3.0.

On 2026-12-14, at your request, `memcall`, `Microsoft/go-winio`,
`felixge/httpsnoop` and the OpenTelemetry modules were updated to their newest
versions. Their licences did not change.

## Considered and not proposed

| Module | Latest | Licence | Reason |
|---|---|---|---|
| `github.com/spf13/cobra` | v1.10.2 | Apache-2.0 | vgo needs Vagrant's own help layout and command dispatch. A small router over `pflag` gives exact control with less surface. |
| `github.com/urfave/cli/v3` | v3.15.0 | MIT | Same reason. |

## Standard library used instead

| Need | Package |
|---|---|
| Logging with levels | `log/slog` |
| Templates replacing ERB | `text/template` |
| Box archives | `archive/tar`, `compress/gzip` (xz and zstd are not covered; see `DECISIONS.md` ADR-014) |
| Downloads and HTTP proxies | `net/http` |
| Checksums | `crypto/md5`, `crypto/sha1`, `crypto/sha256`, `crypto/sha512` |
| Parsing the Ruby Vagrantfile subset | hand-written lexer and parser |
| External tools (`VBoxManage`, `docker`, PowerShell) | `os/exec` |

## Development tools

Pinned in `tools/go/go.mod`; none is part of the `vgo` binary. Licences checked
2026-12-12 in the downloaded modules. Their transitive dependencies were not
reviewed.

| Tool | Version | Licence |
|---|---|---|
| `staticcheck` | v0.8.2 | MIT |
| `nilaway` | v0.0.0-20261207123437-be94db5d41cc | Apache-2.0 |
| `errcheck` | v1.30.0 | MIT |
| `shadow`, `deadcode` (`golang.org/x/tools`) | v0.54.0 | BSD-3-Clause |
| `wrapcheck` | v2.13.0 | MIT |
| `revive` | v1.17.1 | MIT |
| `govulncheck` | v1.11.0 | BSD-3-Clause |
| `gosec` | v2.30.0 | Apache-2.0 |
| `actionlint` | v1.7.12 | MIT |

`golangci-lint` v2.14.0 is installed separately (`make tools`). It is GPL-3.0: it
only runs on the code and nothing from it is linked or shipped.

## Rules

A new dependency needs a row here first, an allowed licence (MIT, BSD-2-Clause,
BSD-3-Clause, Apache-2.0, MPL-2.0), and a passing `govulncheck`. Versions are not
upgraded automatically.
