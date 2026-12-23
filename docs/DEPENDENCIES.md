# Dependencies

`go.mod` holds only the modules of Phase 1: `pflag` v1.1.0, `x/sys` v0.51.0 and
`x/term` v0.49.0. Every other entry below is a proposal that is added in the phase
that first needs it, after a re-check.

`govulncheck` ran on 2026-12-14, after earlier `403 Forbidden` answers: it
reports nothing in any module. It reports findings in the standard library of
Go 1.27.4, which are fixed in 1.27.5.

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
| `github.com/pkg/sftp` | v1.13.13 | BSD-2-Clause | 1.25.0 | 2026-12-10 | 9 | SFTP for `push`. Brings `kr/fs` v0.1.0 (BSD-3-Clause). Copies into a machine go through `cat` over SSH and do not need it. |
| `github.com/jlaffaye/ftp` | v0.2.4 | ISC | 1.20 | 2026-08-22 (release) | 9 | FTP for `push`; the standard library has no FTP client. |
| `github.com/sourcegraph/jsonrpc2` | v0.2.5 | MIT | 1.12 | 2026-12-02 (release) | 9 | JSON-RPC 2.0 between vgo and its plugins; `net/rpc` calls one way only. Plugins built with `pkg/sdk` include it. |
| `github.com/moby/moby/client` | v0.6.4 | Apache-2.0 | 1.25 | 2026-12-10 (release) | 8 | Docker Engine API (ADR-030). Brings `moby/moby/api` v1.57.1, `containerd/errdefs` v1.0.0 (both used directly) and the modules listed below. |
| `github.com/masterzen/winrm` | v0.0.0-20261203182748-da935e8e1142 | Apache-2.0 | 1.24.0 | 2026-12-03 | 9 | WinRM client (ADR-042). **Has no tagged release**, so the commit is pinned. Brings the modules listed below. |
| `github.com/hashicorp/go-plugin` | v1.8.0 | MPL-2.0 | 1.24 | 2026-11-22 | 10 | Out-of-process plugins. Brings in gRPC; re-evaluate its size before adopting. |

None of these repositories is archived. OSV listed no advisory for any version
above when it was checked (`memguard` was added later, see its row).

The WinRM library also brings these, with the licences read in the downloaded
modules (2026-12-14):

| Module | Version | Licence |
|---|---|---|
| `masterzen/simplexml` | v0.0.0-20190410153822-31eea3082786 | Apache-2.0 |
| `Azure/go-ntlmssp` | v0.1.2-0.20261111092545-5846b35b583b | MIT |
| `ChrisTrenkamp/goxpath` | v0.0.0-20210404020558-97928f7e12b6 | MIT |
| `gofrs/uuid` | v4.4.0+incompatible | MIT |
| `jcmturner/gokrb5/v8` | v8.4.4 | Apache-2.0 |
| `jcmturner/aescts/v2`, `dnsutils/v2`, `goidentity/v6`, `rpc/v2` | v2.0.0, v2.0.0, v6.0.1, v2.0.3 | Apache-2.0 |
| `jcmturner/gofork` | v1.7.6 | BSD-3-Clause |
| `hashicorp/go-uuid` | v1.0.3 | MPL-2.0 |
| `golang.org/x/net` | v0.65.0 | BSD-3-Clause |

It also uses `golang.org/x/crypto` and `x/text`, which were there already.

Installed so far: `pflag`, `x/sys`, `x/term`, `hcl`, `go-cty` and `flock`. HCL also builds
in `agext/levenshtein` v1.2.3 (Apache-2.0), `apparentlymart/go-textseg` v17.0.1
(MIT), `mitchellh/go-wordwrap` v1.0.1 (MIT) and `golang.org/x/text` v0.45.0
(BSD-3-Clause).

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

## Protocols: a package first

Before vgo speaks a protocol or writes a file format, look for a package: the
standard library first, then a module that can be trusted and is still kept up
(not archived, recent commits and releases, a usable licence, no open
advisory). vgo writes its own only when none is good enough, and says why here.

Checked 2026-12-14 on GitHub:

| Module | Last push | Commits, last 12 months | Note |
|---|---|---|---|
| `pkg/sftp` | 2026-12-10 | 64 | Its four advisories are fixed in v1.13.13, which vgo uses |
| `jlaffaye/ftp` | 2026-12-08 | 31 | Its two advisories are fixed in v0.2.4, which vgo uses |
| `sourcegraph/jsonrpc2` | 2026-12-02 | 14 | No advisory |
| `moby/moby` | 2026-12-12 | 100 or more | Advisories checked by `govulncheck` |
| `hashicorp/hcl` | 2026-11-19 | 100 or more | No advisory |
| `zclconf/go-cty` | 2026-11-06 | 48 | No advisory |
| `gofrs/flock` | 2026-12-13 | 36 | No advisory |
| `spf13/pflag` | 2026-12-12 | 100 or more | No advisory |
| `awnumar/memguard` | 2026-05-08 | 1 | **Quiet.** No advisory; small and finished, but watch it |

For what is not built yet:

| Need | Candidate | Verdict |
|---|---|---|
| WinRM | `masterzen/winrm` (Apache-2.0, 79 commits) | Use it. It has no release tags, so a commit is pinned, and it brings `jcmturner/gokrb5`, which has had no commit since July 2024 |
| Copying files over WinRM | `packer-community/winrmcp` | No: no commit since 2022 |
| libvirt | `digitalocean/go-libvirt` (Apache-2.0, 16 commits) | Not used: vgo runs `virsh` (ADR-050). The provider needs `virsh` and a running libvirt with QEMU |

Kept as our own code:

- The lines of `/etc/exports`. A search found `johanneswuerbach/nfsexports`,
  `Bowery/exportfs` and one inside `katsew/docker-nfs`. They are small, and by their
  descriptions they cover part of this only; their source was not reviewed. vgo writes
  the lines itself, because the escaping of paths and the use of sudo decide the
  safety here, and checks the result against the table of `exportfs`.
- The disc image for cloud-init (about 200 lines). `diskfs/go-diskfs` is active
  and can write Joliet, but brings about a dozen modules for one small file.
  `kdomanski/iso9660` has had no commit since January 2024.
- Copying files into a machine: `cat` over SSH, not a protocol of ours; a
  machine needs only a shell.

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
| `go-licenses` (`github.com/google/go-licenses/v2`) | v2.0.1 | Apache-2.0 |

`go-licenses` was added on 2026-12-21 for `make licenses`. It is quiet (last
commit September 2025, not archived) but works with Go 1.27.5. It is built for
this computer and then started once per target system, because it reads
`GOOS` to choose the packages. If it stops working, a small program that walks
`go list -deps -json` and copies the licence files can replace it.

GoReleaser (`github.com/goreleaser/goreleaser/v2` v2.20.6, MIT, last push
2026-12-21) is pinned in its own module, `tools/release/go.mod`: in
`tools/go` it raises `go.yaml.in/yaml/v4` to a version that `actionlint` does
not build with. Run it with `make release-snapshot`.

`golangci-lint` v2.14.0 is installed separately (`make tools`). It is GPL-3.0: it
only runs on the code and nothing from it is linked or shipped.

WiX Toolset (`wix` 5.0.2, MS-RL, released 2024-10-05) builds the Windows
installers. It is a .NET tool pinned in `tools/installer/.config/dotnet-tools.json`
and is taken from nuget.org. MS-RL is not on the allow list for dependencies; that
list is for code in vgo, and nothing of WiX is linked or shipped. Its security
support ended on 2026-02-05; ADR-043 says why it is used and when to go to WiX 7.
No Go module was added: `golang.org/x/sys` was there already.

## Addresses used by provisioners

Only when a project asks for Chef, Salt or CFEngine: `omnitruck.chef.io`, `omnitruck.cinc.sh` and
`cfengine-package-repos.s3.amazonaws.com` (from the machine), and
`github.com/saltstack/salt-bootstrap` (from the computer).

## Rules

A new dependency needs a row here first, an allowed licence (MIT, BSD-2-Clause,
BSD-3-Clause, Apache-2.0, ISC, MPL-2.0), and a passing `govulncheck`.
`make licenses` (and so every release build) fails on a module with no licence
file or another licence; the list is in `tools/licenses/main.go`. ISC is
there for `jlaffaye/ftp`. Versions are not
upgraded automatically.
