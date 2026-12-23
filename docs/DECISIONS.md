# Decisions

"Accepted" means you approved it, in the Phase 0 plan or when you approved the
architecture and started Phase 1. Open questions are listed at the end.

## ADR-001: Module path and Go version (Accepted)

Context: the spec leaves `<ORG>` open.
Decision: `github.com/NoobforAl/vgo`, `go 1.27` (raised from 1.26 on
2026-12-13, at your request). `go.mod` names no patch release.
Alternatives: a local-only module name.
Consequences: renaming later touches every import.

## ADR-002: Project layout (Accepted)

Context: the Go project must not be inside the reference repository.
Decision: the Go module and documents are at the repository root; the reference
checkout sits in `vagrant/`, excluded by `.gitignore`. Changed at your request
from the first plan, which used a `vgo/` subfolder.
Alternatives: a `vgo/` subfolder beside `vagrant/`.
Consequences: CI workflows need no working directory. `vagrant/` must never gain
`.go` files or be committed.

## ADR-003: Licence (Accepted)

Context: the reference is MIT; you want no legal ambiguity, and hosted-service use
is a separate matter.
Decision: unmodified MIT. `NOTICE` covers derivation, trademarks and the fact that
no rights to hosted services are granted.
Alternatives: PolyForm Noncommercial; a custom personal-use licence.
Consequences: anyone, including businesses, may use vgo's code.

## ADR-004: HCL2 is the primary configuration format (Accepted)

Context: Ruby cannot be evaluated natively.
Decision: `Vagrantfile.hcl`; HCL also provides a JSON form.
Alternatives: YAML; a Go-based config.
Consequences: a schema to design and document.

## ADR-005: Native parser for a Ruby subset (Accepted)

Context: existing projects and boxes ship Ruby Vagrantfiles.
Decision: parse a declarative subset; anything else is an error with a line.
Extensions: heredocs without interpolation; top-level `$name = <literal>` and
`CONSTANT = <literal>` (for the common `VAGRANTFILE_API_VERSION`);
an exact match for the v1 file that `vagrant package` writes into boxes, without
which those boxes would not load; `[...].each` over a literal list (at most 100
items, 3 deep), which published boxes use. HCL wins when both formats exist, with
a warning.
Alternatives: shell out to Ruby; convert once; HCL only.
Consequences: about 10% of documentation examples are rejected. No code runs while
reading config.

## ADR-006: VirtualBox first, provider-neutral interface (Accepted)

Context: VirtualBox is Vagrant's default; you want Docker, Hyper-V, Linux and
macOS virtualisation possible later.
Decision: implement VirtualBox first, tested with a light Alpine box. The core
provider interface assumes no hypervisor; extra features are optional interfaces.
Alternatives: Docker first, which is testable on this machine today.
Consequences: VirtualBox must be installed before Phase 5 integration tests.

## ADR-007: No dependence on the hosted box registry (Accepted)

Context: HCP Vagrant is being shut down.
Decision: add boxes from a file, URL or metadata JSON; the catalog server is
configurable. `cloud` and `login` exist only to say they are unsupported.
Alternatives: keep `vagrantcloud.com` as a working default.
Consequences: `org/name` shorthand works only if a server is configured or the
default still answers.

## ADR-008: Plugins (Accepted)

Context: Ruby gems cannot be loaded.
Decision: built-ins register explicitly and in order; external plugins are
separate processes over RPC (Phase 10). `vgo plugin` manages Go plugins only.
Alternatives: Go `plugin` package (no Windows support).
Consequences: no existing Vagrant plugin works.

## ADR-009: Own state, never Vagrant's (Accepted)

Context: vgo and Vagrant may share a machine, and Vagrant has no protection
against another tool's directory.
Decision: `~/.vgo.d` and `.vgo/`, with an ownership marker and a refusal rule
(`ARCHITECTURE.md` section 7). `VGO_HOME` and `VGO_DOTFILE_PATH` take
priority, so a `VAGRANT_HOME` set for real Vagrant does not block vgo.
Alternatives: interoperate with `.vagrant/`, which would require identical lock
names, JSON formats and path normalisation.
Consequences: existing Vagrant machines and boxes are not visible to vgo.

## ADR-010: A port, not a clean room (Accepted)

Context: you asked for the MIT source to be used directly.
Decision: port behaviour, algorithms, templates, messages and data from the pinned
revision. Write idiomatic Go rather than translating line by line. Files with
ported material start with:

```go
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
```

Alternatives: the spec's original clean-room rules.
Consequences: `NOTICE` and `LICENSE.vagrant` ship with every distribution.

## ADR-011: Material that must not be copied (Accepted)

Context: not everything in the reference is plain MIT.
Decision: never copy

| Path in reference | Reason |
|---|---|
| `templates/license/*` | Business Source License text |
| `.ci/` | partly MPL-2.0; build tooling vgo does not need |
| `test/unit/plugins/guests/photon/cap/*_test.rb` | VMware, "All Rights Reserved", no licence grant |
| `test/unit/plugins/synced_folders/rsync/helper_test.rb` fixture | quotes rsync's copyright banner |
| `lib/vagrant/util/which.rb`, `plugins/commands/cloud/util.rb` | parts adapted from Stack Overflow |
| `docs/img/` | logos and trademarks |

Hyper-V PowerShell scripts may be bundled; keep their headers, some of which name
Microsoft Open Technologies (MIT). `.ci/release-initiator` overwrites `LICENSE`
with a BUSL template at release time, so **never take tags, release archives or
later commits without re-checking `LICENSE`**.
Alternatives: trust the root licence for everything.
Consequences: a few functions and tests are written fresh.

## ADR-012: Copy behaviour, fix hazards (Accepted)

Context: the analysis found behaviour that looks unintended. Those inferred by
reading have not been run against Ruby Vagrant.
Decision: copy observable behaviour unless it loses data, races or contradicts its
own documentation. Each fix gets a test.

| Vagrant | vgo |
|---|---|
| State files written in place; box add not atomic | Atomic writes and renames |
| Environment lock lets a second thread through | Real mutual exclusion |
| Loading a machine can wipe its data directory | Loading writes nothing |
| Machine names match index ID prefixes | Exact name first; prefix needs 7 characters |
| Later config blocks silently reset preset values (VirtualBox `network_adapter`, Docker `volumes`, Ansible flags and others) | Only explicit settings override |
| Trigger `only_on` string used as a pattern against itself | Exact name, or a regular expression |
| Trigger `abort` exits without cleanup | Unwind and release locks |
| `box remove --architecture` never matches; box in-use check never matches by default | Compare one architecture type |
| SSH readiness loop has no delay | Short backoff |
| Looks only for `docker-compose` | Try `docker compose`, then `docker-compose` |
| `--machine-readable` escapes only the data fields, so a machine name with a comma or line break splits a record (found by fuzzing) | The target and kind are escaped the same way |
| A resumed download takes a loose `Content-Range` (signs, leading zeros, start after end) | Only plain digits with start ≤ end < total; anything else restarts the download |

Alternatives: bug-for-bug compatibility.
Consequences: documented differences from Vagrant.

## ADR-013: Two-phase action pipeline (Accepted)

Context: order and rollback in provider actions depend on middleware unwinding.
Decision: Go middleware with `next`, optional `Recover`, stable step IDs.
Alternatives: a flat list of steps, which gives the wrong order.
Consequences: more care in each step; rollback is testable in one engine.

## ADR-014: Native box handling and downloads (Accepted)

Context: Vagrant calls `bsdtar` and `curl`.
Decision: `archive/tar`, `gzip`, `bzip2`, `zip` and `net/http`. Unsupported
compression (xz, zstd) and curl-specific download options are explicit errors.
Alternatives: keep the external tools; add compression libraries.
Consequences: path safety is vgo's job. Revisit if a real box fails.

## ADR-015: Own version comparison (Accepted)

Context: box versions and `require_version` follow RubyGems rules, not SemVer.
Decision: a small `internal/version` package. `require_version` is checked against
a declared Vagrant compatibility version (2.4.10), not vgo's own version.
Alternatives: a SemVer library, which would order versions wrongly.
Consequences: the compatibility version is maintained by hand.

## ADR-016: Command line parsing (Accepted)

Context: Vagrant allows flags before and after arguments, global flags anywhere
before `--`, and abbreviated long flags.
Decision: `pflag` with a small router. Abbreviated long flags are rejected with a
clear error at first.
Alternatives: cobra; stdlib `flag`.
Consequences: one known difference.

## ADR-017: `init` writes HCL (Accepted)

Decision: `vgo init` creates `Vagrantfile.hcl`; templates are rewritten.
Consequences: `--template` takes Go templates, not ERB.

## ADR-018: Plugin SDK and `plugin create` (Accepted: requested)

Context: you want to write your own plugins in Go.
Decision: design `pkg/sdk` interfaces in Phase 3; ship RPC plugins and
`plugin list|create|install|uninstall` (alias `plugins`) right after Phase 6,
starting with commands, provisioners and synced folders. Provider plugins follow
after Phase 8.
Alternatives: keep Phase 10 last; publish provider plugins immediately.
Consequences: the SDK is public API early. Providers wait until three built-in
providers have tested the interface, to avoid breaking plugin authors.

## ADR-019: Logs and stable formats (Accepted: requested)

Context: you want logs saved to files in Vagrant's pattern, without breaking
changes.
Decision: Vagrant's log line format, `VAGRANT_LOG_FILE` plus `--log-file`, and the
compatibility promise in `ARCHITECTURE.md` section 17.
Alternatives: `slog`'s own text or JSON format.
Consequences: a custom handler and golden tests.

## ADR-020: Resumable download manager (Accepted: requested)

Decision: keep partial files, resume with validators, retry automatically, and add
`download list|resume|clean`. No new dependency.
Alternatives: call `curl`, as Vagrant does; a third-party download library.
Consequences: partial files use disk space until cleaned.

## ADR-021: `doctor` and `verify` (Accepted: requested)

Decision: both are read-only. `verify` covers project, state, boxes and single
files; box checksums are recorded at `box add`.
Alternatives: one command; automatic repair.
Consequences: repairs are done by the user. `verify box` cannot check boxes added
without the recorded checksums.

## ADR-022: `install` for required tools (Accepted: requested)

Context: you want vgo to install VirtualBox, Docker, Hyper-V and similar.
Decision: only on explicit request, through `winget` and Windows features first,
with the command and licence shown and confirmed. No silent elevation or reboot,
and no Extension Pack.
Alternatives: download vendor installers directly; only print instructions.
Consequences: depends on `winget`. Linux and macOS come later.

## ADR-023: Developer commands and linters (Accepted: requested)

`Makefile` is the one place for build, format, lint and test commands, following
the setup of your other project. Only the Go parts apply: there are no web pages,
database or container image here.

- `golangci-lint` v2.14.0 with `.golangci.yml`, including the dependency rules of
  `ARCHITECTURE.md` (`depguard`).
- Extra tools are pinned in `tools/go/go.mod`, outside vgo's module.
- CI runs `make check`, so the extra linters cannot be skipped, and Dependabot
  watches the tool versions.
- `deadcode` only reports: it has no failing exit status.

## ADR-024: A log file without a level logs at "info" (Accepted)

Vagrant ignores `VAGRANT_LOG_FILE` when `VAGRANT_LOG` is unset. vgo does not
ignore a requested option, so it logs at `info`.

## ADR-025: Progress bar that can be turned off (Accepted: requested)

Context: you want to see the steps and file downloads of a first setup, in a
modern style, and to be able to turn it off like colour.
Decision: a progress bar and step counter in `internal/ui`, built in Phase 4 with
the first downloads and used for `up` in Phase 5. `--no-progress` and
`VGO_NO_PROGRESS` turn it off; it is also off outside a terminal and in
machine-readable or non-interactive output.
Alternatives: a progress-bar library.
Consequences: one more global flag than Vagrant has.

## ADR-026: Hold keys and passwords with memguard (Accepted: requested)

Context: a memory dump, core file or swap file can show SSH keys and other
secrets. You asked to keep them only for a short time and to use
`github.com/awnumar/memguard`.
Decision: the private keys vgo reads are kept in memguard: encrypted while
stored, opened in locked memory only while used, then wiped. A type in
`internal/secrets` wraps it, so no other package uses it. vgo purges it on exit,
using its own signal handling.
Where this falls short (it lowers the risk, it does not remove it):

- **Passwords are not in memguard.** A password read from a Vagrantfile is
  already a Go string, which cannot be wiped, and `x/crypto/ssh` and the output
  scrubber keep copies.
- `x/crypto/ssh` parses a key into its own memory, which vgo cannot lock; only an
  ed25519 key is wiped afterwards. Decoding buffers, and the numbers of a newly
  generated RSA or ECDSA key, also stay in ordinary memory.
- Where the system refuses to lock memory, the secret stays in ordinary memory
  and vgo warns once. (memguard itself would stop the program there, so vgo tests
  first.)
- A program running as the same user can still read the memory while a key is in
  use, and key files on disk are not protected by this.

Side effect: memguard turns off core dumps, for vgo and the programs it starts.
Alternatives: Go's `runtime/secret` (experimental, Linux amd64 and arm64 only);
wiping byte slices by hand.

## ADR-027: One model for both configuration formats (Accepted)

Context: HCL and Ruby Vagrantfiles must mean the same thing.
Decision: each front end only produces a neutral tree (`internal/config/source`),
and one decoder gives it meaning. Unknown keys, unknown provisioner types and
namespaces of later phases are errors. Hyper-V and Docker settings, and the other
known provisioners, are kept with a "not checked yet" warning. Provider blocks
apply for `VAGRANT_DEFAULT_PROVIDER`, else `virtualbox`, until Phase 3 chooses a
provider. `validate` was built in Phase 2 instead of Phase 5.
Differences from Vagrant:

- Unknown options and bad `run` values are errors, as are extra arguments to
  `validate`.
- The Ruby reader rejects `%w[]`, block variables of an outer block and a
  redefined global that was already used, and reports only its first error.

Consequences: a box's own Vagrantfile is read from Phase 4, and the JSON form of
HCL (ADR-004) is not read yet.

## ADR-028: Warn about disk space before creating (Accepted: requested)

Context: a machine can ask for more storage than the computer has, for example a
1 TB disk. Vagrant does not check first.
Decision: before downloading, unpacking or creating a disk, compare the need with
the free space. If it is short, warn and let the user continue or cancel; cancel
is the default. Without a terminal, stop unless `--ignore-disk-space` is given.
`box add` gets this in Phase 4, `init` and `up` in Phase 5.
Alternatives: fail without asking; only report it in `doctor`.
Consequences: growing disks may never reach their full size, so this is a warning
with a choice and not a hard limit.

## ADR-029: Core behaviour (Accepted)

Context: choices made while building machines, state and the step pipeline.
Decision:

- One action at a time per machine, across processes. Actions named `ssh*` take no
  lock, as in Vagrant. Updating stored state uses a second, short lock, so asking
  for a state never makes an action fail.
- A machine's data is removed only while its lock is held and after the provider
  says it does not exist.
- Reading also refuses a directory that is Vagrant's or not vgo's.
- After a failure or interrupt, every entered step is recovered, including the
  test steps of a branch (Vagrant skips those). Hooks run in the order they were
  registered.
- `verify` fails on data that is broken or contradicts other data. Leftovers, such
  as an index entry whose machine is gone, are warnings.

Consequences: `cmd/vgo` still aborts on the first Ctrl-C. Before `up` exists
(Phase 5) it must instead ask for a stop on the first and abort on the second.

## ADR-030: Use the Docker Go library (Accepted: requested)

Context: Vagrant runs the `docker` program. Go has no Docker support of its own,
but the Docker project publishes a library, `github.com/moby/moby/client`.
Decision: in Phase 8, create, start, stop, remove, inspect, exec, logs and image
pull go through the library. The `docker` program is run only where a project
file needs it: `create_args` and `build_args` are raw command line flags, which
the library cannot take, and Compose.
Alternatives: run the `docker` program for everything; reject the raw flags.
Consequences: typed results and errors instead of parsed text, and no CLI needed
for ordinary use. It adds many dependencies, the library is still `0.x`, and the
current `docker context` must be looked up by vgo.

## ADR-031: Box behaviour (Accepted)

Context: choices made while building the box store and `vgo box`.
Decision, where it differs from Vagrant:

- There is no default catalog server (ADR-007).
- Boxes in the old version 1 format are refused.
- A link inside a box archive becomes a copy.
- `box prune` keeps the newest version for each architecture.
- A catalog from a server cannot name local files.
- Conflicting `box remove` options, and `--checksum` with a catalog, are errors.
- No `HEAD` request is made; a catalog is recognised by its content.
- A URL used without `--name`, or with `--box-version`, must be a catalog.
- Warnings about unsupported providers are not shown for the Vagrantfile inside a
  box, which its user cannot change.
- If the home directory is not vgo's, box Vagrantfiles are not read and a warning
  says so.
- A directory holding only Vagrantfiles counts as empty, so a hand-written
  `~/.vgo.d/Vagrantfile` does not stop vgo from using the directory.

Limits: the disk space check before a download needs the size from a catalog.

## ADR-032: Machines and SSH behaviour (Accepted)

Context: choices made while building the VirtualBox provider and SSH.
Decision, where it differs from Vagrant or is worth knowing:

- A failed `up` keeps a machine that had started and then failed with a reported
  error, such as a boot timeout. A machine that never started, or one hit by
  Ctrl-C or an unexpected failure, is removed. `--no-destroy-on-error` keeps all.
  Vagrant also keeps machines that never started; the next `up` would then use
  one without the settings it did not get.
- The first Ctrl-C lets the running step end and cleans up; the second stops at
  once. `VBoxManage` runs outside the terminal's process group, so that the first
  one does not kill it half way.
- A refused SSH login is tried again until `boot_timeout`, as Vagrant does.
- `VBoxManage startvm` may take 10 minutes over all attempts, which Vagrant does not
  limit. After that vgo does not try again: VirtualBox may still be starting the
  machine. A program that VBoxManage left behind cannot hold vgo up for more than
  10 seconds.
- Before creating a machine, the disk check counts the size its disks can grow to
  (ADR-028), which is often far more than they use.
- A setting vgo cannot carry out is an error before anything is created. The
  implicit `/vagrant` folder only warns. Settings that only tune a missing
  feature are accepted: `allow_fstab_modification`, `allow_hosts_modification`,
  `allowed_synced_folder_types`, `functional_vboxsf`;
  `box_download_disable_ssl_revoke_best_effort` has nothing to turn off.
- With `private_key_path` set, the insecure key is not replaced and vgo warns.
  Vagrant replaces it and can lock the user out.
- The new key must log in before the insecure keys are removed.
- Files are copied to and from the guest through `cat`, not SCP.
- SSH host keys are not checked unless `verify_host_key` asks, as in Vagrant.
  `accept_new` remembers a key for one run only, and `:always` is not supported.
- `destroy` without a terminal needs `--force`.

## ADR-033 Networks, synced folders and provisioning behaviour

Accepted, 2026-12-12 (Phase 6). vgo follows Vagrant except as listed here and in
ADR-032.

**Host networks.** vgo creates a host-only network only when none matches, and
never changes or removes a network or DHCP server that exists. For
`type: "dhcp"` without `dhcp_*` settings it therefore reuses an enabled server
inside the subnet, where Vagrant would refuse it (Windows) or remove the default
one (Linux). Vagrant's IPv6 workaround that reconfigures an adapter is not
ported.

**Guests.** Interfaces are matched by MAC address, not by sorted name. A hostname
change restarts no network service, so the NAT link vgo is connected through is
not touched. Shared folders are not written to `/etc/fstab`: a reboot done by
hand inside the guest loses them until vgo mounts them again. On Alpine and
Debian `ifupdown` a DHCP interface has its default route removed.

**Synced folders.** `virtualbox` and `rsync` work; `nfs`, `smb`, `docker` and
`automount` are errors. Only shares vgo added are removed. `rsync` runs the
host's `rsync`, does not copy the state directories (they hold private keys),
and `rsync-auto` watches by polling once a second.

**Provisioners.** `shell` and `file` only. Values of `env` and items of a list
`args` are single-quoted, so `$VAR` in them is not expanded; a single `args`
string is raw shell text. PowerShell settings are errors.

**Disks.** VirtualBox 7.2 reports an import's disk as a bare file name, which it
would create in the directory vgo runs in. vgo gives it the full path in the
machine folder instead.

**Failures.** As in ADR-032, a new machine that already answered over SSH is kept
when a later step (network, folder, provisioner) fails; Ctrl-C still removes it.

**Not supported.** Network options `hostname`, `use_dhcp_assigned_default_route`,
`ip6`, `alias` and `subnet`; DHCP over IPv6; forwarded ports and NAT anywhere but
adapter 1; `base_address`; network setup on a Linux that vgo does
not recognise; host-only networks with VirtualBox 7 on macOS.

## ADR-034 What a box may set

Accepted, 2026-12-12. A box is downloaded from others. Its Vagrantfile may not
set `config.ssh.` `config`, `extra_args`, `forward_agent`, `forward_env`,
`forward_x11`, `proxy_command` or `ssh_command`: they run programs on the host or
hand something of it to the guest. vgo ignores them there with a warning.
Vagrant allows them, because a box file is Ruby and can do anything.

This does not make an untrusted box safe. As in Vagrant, a box can still ask for
host folders to be shared, host files to be copied by a provisioner, and
`VBoxManage` commands to be run through `customize`. Use boxes you trust.

A box may carry the key of its machine (ADR-035). Only the exact block
`vgo package` and Vagrant write for it is read, and only in a box.

## ADR-035 Lifecycle, snapshots, packaging and disks

Accepted, 2026-12-12 (Phase 7). vgo follows Vagrant except as listed here.

**Machines by ID.** A name of 7 to 32 hex characters is looked up in the global
index. A moved project is noticed from the index and the entry repointed. An ID
whose directory now holds a machine with another ID is refused and the entry
removed, where Vagrant would act on that machine, even for `destroy`. A directory
with no Vagrantfile is refused and the entry kept. `--provider` that differs is
an error. `suspend --all-global` with an empty index does nothing.
`global-status --prune` keeps, with a warning, what it cannot check.

**Lifecycle.** `reload` and `snapshot restore` check the configuration before
they stop a machine; errors that depend on the machine itself, such as a disk
that would shrink, can still come after `reload` stopped it. `resume` of a
machine that is off is an error. `snapshot list` is in tree order. A snapshot of
a running machine brings back the shared folders of that time until a `reload`,
and vgo says so. Folders that left the Vagrantfile are removed again even after
a restore.

**The `none` communicator.** Vagrant answers every call into the guest with
success. vgo refuses what was asked for and needs the guest (provisioners,
`hostname`, network setup, declared synced folders), warns about what it skips,
and `halt` cuts power at once. cloud-init user data is given again on every boot.

**Packaging.** A box of a machine with its own key holds that private key, and
vgo says so. A suspended or missing machine is an error. `--base` needs the
machine powered off and changes nothing on it, so its shared folders and port
rules stay in the box. `--include` refuses `..`, links and two files of one name.
A custom `ssh.username` or your own `private_key_path` is not carried.

**Disks.** vgo detaches only what its record says it attached and deletes only
files it made. Shrinking, floppies, resizing a disk with snapshots and provider
options are errors. A grown VMDK or primary disk becomes a VDI copy; the old one
is deleted only after the copy is attached. `destroy` also deletes disks of vgo
that a restored snapshot left detached. Neither disks nor cloud-init need
`VAGRANT_EXPERIMENTAL`, as in the reference.

**cloud-init.** vgo writes the seed image itself (ISO 9660 with Joliet, label
`cidata`), so no host tool is needed, and waits with `cloud-init status --wait`.

**Known limit.** `up` or `reload` by ID, for a project made with a custom
`VGO_DOTFILE_PATH` inside its folder, does not keep that state directory out of
`rsync` folders synced during the boot. `vgo rsync` and `rsync-auto` do.

## ADR-036 Docker and Hyper-V providers

Status: Accepted.

Both:

- A downloaded box must not reach this computer through them. All `docker`
  settings in a box Vagrantfile are ignored, with a warning. A box may not set
  `hyperv.auto_start_action`, `enable_enhanced_session_mode` or
  `vm_integration_services`. Folders and provisioners of a box still work as in
  Vagrant (ADR-034).

Docker, where vgo differs from Vagrant:

- Images are built by the Engine's classic builder. `docker build` is used only
  with `build_args`, and `docker create` only with `create_args`.
- The image is built again each time a container is made; `reload` builds before
  it removes the old container.
- A changed configuration of an existing container gives a warning.
- Each machine has a random owner label. vgo changes or removes only a container
  that carries it, and only networks and images vgo labelled. It does not forget
  a machine because the current Docker context points at another engine.
- Private networks are IPv4 and are named `vgo_network[_<subnet>]`.
- With an engine on another computer, a synced folder whose host path is a
  Windows path (drive letter or UNC) is refused before the container is made:
  that engine cannot use it, and a Linux engine only says "invalid mode".
  Vagrant passes it on. Volumes are passed on as they are (2026-12-21).
- Not supported: Compose, a Docker host VM, `link`, `git_repo`, registry login
  (the library does not read the CLI's credentials), public networks, synced
  folder types other than `docker`, disks, cloud-init, `suspend`, `snapshot`,
  `package`.
- `docker-exec` and `docker-run` pass on the status of the program, and exit 1 if
  it ran on no machine. A machine of another provider is skipped. A terminal in
  the container gets the size of the window and follows it (2026-12-23).
- `docker-run` holds the lock of the machine while the program runs.

Hyper-V, where vgo differs from Vagrant:

- `suspend` saves the machine to disk (`Save-VM`) instead of pausing it.
- No question about the switch: `bridge`, else the only switch, else the Default
  Switch, else an error. vgo creates and changes no switch.
- Only boxes with a `.vmcx` file. Import removes the DVD, floppy, serial pipe,
  network connections, Fibre Channel and graphics adapters of the box machine,
  and refuses physical or differencing disks, disks outside the box and assigned
  devices.
- Synced folders are `rsync` or, if asked for, `smb` (ADR-048). `package` is not supported.
- Values from a project reach PowerShell as JSON on standard input, never as
  script text.
- Limit: a `.vmcx` that names a network share may make Windows contact it while
  it is read, before vgo can strip it. Vagrant has the same exposure.

## ADR-037 Plugins: JSON-RPC, three kinds (Accepted)

Context: ADR-008 and ADR-018 ask for plugins as separate processes. ADR-018
proposed `hashicorp/go-plugin`, to be checked again for its size.

Decision:

- vgo talks to a plugin in JSON-RPC 2.0, one message per line, over the
  plugin's standard input and output, in both directions, with
  `github.com/sourcegraph/jsonrpc2`. `go-plugin` would bring gRPC, protobuf and
  generated code into vgo and into every plugin. The standard library's
  `net/rpc` is frozen, calls one way only and cannot cancel a call.
- This replaced a protocol of our own (protocol 1) on 2026-12-14, at your
  request to use existing packages for protocols. It is protocol 2; a plugin
  built before must be built and installed again.
- `pkg/sdk` is the only public package. `sdk.Serve` is the whole `main` of a
  plugin. Standard output of the plugin is moved to standard error, so that a
  stray `fmt.Println` cannot break the protocol.
- The plugin describes itself. `plugin install` asks it and writes
  `vgo-plugin.json` into the vgo home; a plugin project needs no manifest.
  vgo starts a plugin only when something of it is used.
- A plugin can add commands, provisioners and synced folder types. It cannot
  replace anything built in, nor take a type name of Vagrant that vgo does not
  run yet, such as `ansible` or `nfs`. Provider plugins came later (ADR-047).
- A plugin synced folder is used only when the folder names its `type`.
- vgo calls no clean-up of a plugin yet, so the interfaces have no method for it.
- Plugin provisioners, plugin folder types and `<type>__` options in the
  Vagrantfile of a box are ignored with a warning: a plugin runs on the host,
  and the box must not choose what it is told.
- A plugin is installed only by `vgo plugin install`, never because a project
  file names it. It runs with the rights of the user, and vgo says so.
- `vgo cap` is not supported: vgo has no list of named capabilities to run.

Alternatives: `hashicorp/go-plugin` (mature, but large); the Go `plugin` package
(no Windows).

Consequences: plugins written for vgo do not work in Vagrant and Ruby plugins do
not work in vgo. The protocol has a version, and vgo refuses another one.

## ADR-038 Machine size and host check (Accepted: requested)

Context: a machine can ask for more memory or processors than the computer has.
You asked for a default size and for a warning with choices.

Decision:

- `vgo init` gives a new project 1 CPU and 1024 MB, or what the installed box
  was made with if that is more. At a terminal it asks (Enter keeps the value);
  `--memory` and `--cpus` set it without asking. The values are written for the
  virtualbox and hyperv providers, where they can be seen and changed.
- Before `up` makes or starts a machine, vgo compares the memory the machine
  needs, with that of the machines started before it in the same run, against
  the free memory, and the processors of each machine against those of the
  computer. Processors are not added up: several machines sharing them is normal.
- When it is short: continue, use a smaller size, or cancel (the default).
  Without a terminal vgo stops unless `--ignore-resource-check` is given. A saved
  machine cannot be made smaller; a running or paused one is not checked.
- The smaller size does not change the project file. A size the project gives is
  applied again at the next `up`; a size that came with the box stays smaller.
- macOS does not say how much memory is free, so the total is used there.
- Hyper-V: only a size the project gives is checked, because the size of a box
  is not read. Docker is not checked: its limits are not reservations.
- `reload` and `resume` do not check.

Consequences: `vgo init` differs from `vagrant init`, and a box that is not
downloaded yet at `init` gets 1024 MB even if it was made with more. `up` then
says so.

## ADR-039 Triggers (Accepted)

`config.trigger.before` and `config.trigger.after`, also on a machine inside
`vm.define`, work in both formats. In `Vagrantfile.hcl`:

```hcl
trigger {
  before "up" "halt" {
    info = "about to change the machine"
    run { inline = "echo hello" }
  }
}
```

The settings are `name`, `info`, `warn`, `on_error`, `ignore`, `only_on`,
`exit_codes`, `abort`, `run` and `run_remote`. Those of the project run first,
then those of the machine, each in the order defined. What differs from Vagrant:

What is refused:

- Only Vagrant's default type, which runs around an action of a machine, exists.
  `type: :command`, `type: :hook` and action class names are errors.
- `ruby` blocks and procs: no Ruby code is run.
- `run` takes `inline`, `path` and `args`. Other shell options, such as `env`,
  are errors; Vagrant ignores them. `privileged` and `powershell_args` warn and
  are ignored, as in Vagrant.
- `run_remote` takes the shell provisioner's options, except `reboot`.
- `abort` is `true` or a status from 1 to 255.
- A setting that would have no effect warns: `ignore` without `:all`,
  `exit_codes` without `run`, `run` beside `abort`, an action nobody has.

What behaves differently:

- The actions are `up`, `halt`, `destroy`, `reload`, `provision`, `suspend`,
  `resume`, `snapshot_save`, `snapshot_restore`, `snapshot_delete`, `package`
  and `run_command`. Looking up a state is not an action, so `:all` does not run
  for it.
- A command that leaves a machine alone, such as `halt` or `destroy` of one that
  does not exist, or `package --base`, runs no trigger. `destroy` asks for
  confirmation before its `before` triggers run.
- An `after` trigger runs only when the action went well. Its failure fails the
  command and keeps what the action did; Vagrant may roll `up` back.
- `only_on` text is an exact machine name. A regular expression is written as a
  string between slashes, `"/^web/"`, in Go's syntax. Ruby regular expression
  literals are not read.
- `abort` ends the action properly and releases its locks. In a parallel run the
  other machines finish first, as in Vagrant.
- `run.inline` is split into words as Vagrant does and started without a shell.
  A list of `run.args` is passed one argument per item; Vagrant splits items at
  spaces again. On Windows PowerShell runs both, so the exit status is
  PowerShell's: 0 or 1 unless the command says `exit`.
- Ctrl-C ends a running trigger command, and `on_error: :continue` does not pass
  over it. A program a command leaves running is waited for 5 seconds at most.
- `run_remote` shows the lines of a shell provisioner. It does not count as
  provisioning the machine.

A trigger in the Vagrantfile of a box is ignored with a warning: it would run
commands on this computer, and a box is downloaded from others (ADR-034).
Vagrant runs it.

Consequences: a Vagrantfile with command or hook triggers, Ruby in a trigger or
a box that relies on its own triggers does not behave as under Vagrant.

## ADR-040 Docker, Podman and Ansible provisioners (Accepted)

`docker`, `podman`, `ansible_local` and `ansible` have typed settings. What
differs from Vagrant:

Settings:

- A setting or method vgo does not have is an error with its place. Refused:
  `post_install_provision`, `podman.kubic = true` (the repository is not
  maintained), `compatibility_mode = "1.8"` (Ansible before 2.0), and options of
  `run` other than `image`, `cmd`, `args`, `restart`, `auto_assign_name` and
  `daemonize`. `verbose` takes a boolean or "v" to "vvvvvv" only.
- Every value from the project file is one quoted word in the machine. A string
  of `args`, `cmd`, `pip_args` or `galaxy_command` is split into words as a POSIX
  shell does, and `$`, `` ` ``, `;`, `|`, `&`, redirections and globs outside
  single quotes are refused, not passed on with another meaning.
  `playbook_command` is one program. `pip_install_cmd` is a command line by
  nature and is run as written.
- `sensitive = true` (new, for the two Ansible provisioners) masks `extra_vars`,
  `host_vars` and the values of `:vars` groups. The first line of a
  `vault_password_file` is always masked, unless the file is a script.

A box:

- The `ansible` provisioner of a box Vagrantfile is ignored with a warning,
  because it runs a program on this computer. The other three act in the
  machine only, as `shell` does.

Installing, as Vagrant does, and only on these guests:

- Docker: debian, ubuntu, centos, fedora. Podman: centos, and redhat, rocky and
  alma of version 7 or 8. Ansible: alpine, arch, debian, ubuntu, fedora, suse
  and the Red Hat family; with pip, not on suse. Elsewhere a missing program is
  an error that says to install it with a shell provisioner.
- `apt-get --force-yes` is left out, and so is the backports line for Debian
  wheezy.

Docker and Podman:

- vgo waits up to 30 seconds for the Docker daemon after starting it. It starts
  it on debian, ubuntu, centos (with `systemctl`) and fedora.
- On Alpine, which has no `usermod`, the user joins the group with `addgroup`.
- Whether the image changed is asked of the container by its ID. Vagrant asks by
  the name before "/" and ":" were replaced, and so makes such a container again
  on every run.

Ansible:

- The inventory is passed with `-i`. ANSIBLE_NOCOLOR is always set.
- `version` must be readable: Vagrant skips the check on the host when python3
  cannot tell, vgo fails.
- `ansible_local`: `provisioning_path` and `tmp_path` are absolute, and
  `tmp_path`, which is given to the login user with all in it, is not a top
  level directory.
- `ansible`: the program runs without a shell. A batch file on Windows is
  refused, as cmd.exe would run what is in the arguments. Ansible itself does
  not run on Windows. "up" fails before making the machine when the program is
  missing. Each machine has its own inventory, in `ansible-inventory/` of its
  data directory, not one shared by the project.

The `ansible` provisioner and the Podman provisioner have only run against
fakes. So have all the installs except that of Ansible on Alpine.

## ADR-041 Push (Accepted)

Context: `vgo push` runs programs on this computer and sends files of the
project away. Vagrant's push plugins (local-exec, ftp, heroku, atlas) are the
behaviour to copy.

Decision:

- Nothing is pushed unless the user runs `vgo push`. A push defined in the
  Vagrantfile of a box is ignored with a warning; one inside a machine or
  provider block has no effect, as in Vagrant, and now warns.
- Settings are typed. An unknown setting or strategy is an error with its
  position when the file is read; Vagrant finds it at push. A definition
  without `strategy:` keeps the strategy of an earlier one of the same name, and
  changing the strategy drops the earlier settings.
- `atlas` is refused at push: the service was shut down. `noop` does not exist.

local-exec:

- A string of `args` is split into words as a POSIX shell does; what a shell
  would expand or act on is refused. Arrays are passed as written.
- The user's script is never made executable. One that is not runs through its
  `#!` interpreter or `sh`. On Windows `.ps1`, `.cmd`, `.bat` and `.exe` run as
  themselves, anything else (and `inline`) through the `#!` interpreter or `sh`
  from PATH. The script runs in the project directory, and vgo ends with its
  status.

ftp:

- Version control and state directories (`.git`, `.hg`, `.svn`, `.vagrant`,
  `.vgo`) are never uploaded, at any depth; the last two hold private keys.
  `exclude` is matched against the path under `dir`.
- No link is followed out of the project. A link to a file inside it is
  uploaded; a link to a directory is skipped. `dir` or `include` that goes out
  through a link is an error. A path the user writes outside the project is
  taken as meant, and links may not leave it.
- A file outside `dir` is placed as it lies in the project, else under the name
  of what was included; Vagrant puts "../" into the destination. Two files with
  one name are an error.
- FTP is `github.com/jlaffaye/ftp`. It is passive only (`passive = false` is
  refused), the address in the PASV reply is ignored, and every push warns that FTP is not encrypted. vgo also
  warns when the uploaded files include the one holding the password.
- SFTP requires the server's key in `known_hosts` (Vagrant accepts an unknown
  server) and explains how to add it. There is no switch to skip the check.
  Without `password`, the usual keys in `~/.ssh` without a passphrase are tried;
  no agent and no `ssh_config`.
- SFTP is `github.com/pkg/sftp` over `golang.org/x/crypto/ssh`.

heroku:

- A missing remote is added with the HTTPS address
  `https://git.heroku.com/APP.git`; Heroku no longer takes git over SSH.
- `git_bin` is used for every git command; Vagrant only checks that it exists.

Consequences: a Vagrantfile whose push uses active mode, the atlas strategy,
shell syntax in `args`, or a server missing from `known_hosts` needs a change.
The ftp push is tested against servers in the tests and OpenSSH's
`sftp-server`, not against a public server; heroku is tested with a fake git
only.

## ADR-042 Windows guests over WinRM (Accepted)

Context: Phase 9 asks for Windows guests. There is no Windows box here, so
nothing of this has run against a real Windows machine.

Decision:

- WinRM, NTLM and NTLM message sealing are spoken by `github.com/masterzen/winrm`
  (see `DEPENDENCIES.md`). RDP and PowerShell remoting are not spoken at all:
  `vgo rdp` starts `mstsc` and `vgo powershell` starts `powershell`.
- `config.vm.communicator = "winrm"`, `config.winrm` and `config.rdp` work in
  both formats. Only the VirtualBox provider takes it; Hyper-V and Docker refuse.

What goes over the network:

| `winrm.transport` | Connection | Protected |
|---|---|---|
| `negotiate` (default) | HTTP, NTLM | The password is not sent; messages are sealed. NTLM and RC4 are old |
| `plaintext` | HTTP, Basic | **Nothing.** Password, commands, output and files are in clear text. vgo warns |
| `ssl` | HTTPS, Basic | TLS. `ssl_peer_verification = false` warns |

`kerberos` is an error. `ssl` needs Basic authentication allowed in the machine.
No proxy from the environment is used.

What vgo adds around the library, in `internal/communicator/winrm`:

- Questions for output use a connection of their own, so that with NTLM, which is
  bound to one connection, they do not hold up input and termination.
- A SOAP fault is an error. The library asks again at once, for ever, when a
  question for output is answered with one.
- Ctrl-C sends the terminate signal to the command in the machine.
- `winrm.timeout` is how long the machine may give no answer at all.
- Commands go as `-Command` with the script in base64, not as
  `-EncodedCommand`, with which Windows PowerShell writes errors as CLIXML.
  A script too long for a command line, or with a secret, goes on standard input.
- Privileged commands run as a scheduled task, as Vagrant does with the
  `winrm-elevated` gem. The password goes on standard input, not on a command
  line. An interrupted task is stopped and removed.
- The library cannot copy files, and `packer-community/winrmcp` is unmaintained.
  A PowerShell script takes or gives the file as base64 lines on standard input
  or output, and checks it with SHA-256. These lines are our own format between
  two halves of vgo; the protocol under them is the library's.

What differs from Vagrant:

- A box may set `winrm.username`, `password` and the rest, but not `winrm.host`
  or `winrm.port`, which say where the password is sent (as ADR-034).
  A box may also set `transport`, `ssl_peer_verification` and `basic_auth_only`:
  real Windows boxes need them. The connection only ever goes to the forwarded
  port on this computer, which reaches the machine of that box, so what a box
  chooses concerns its own machine. `plaintext` still warns.
- The address does not look at `config.ssh`. With nothing forwarded to
  `guest_port` and no `winrm.port`, it is an error; Vagrant tries the default
  port of the host, where the host's own WinRM may listen.
- `winrm.codepage` is an error (vgo always uses UTF-8). `max_tries` counts the
  tries to open a shell. A password other than "vagrant" is masked in output,
  also in `winrm-config`.
- Shell provisioner: values of `env` and items of a list `args` arrive as
  written; one string of `args` is PowerShell, as in Vagrant. A `.ps1` with
  characters outside ASCII gets a UTF-8 mark unless `binary` is set.
  `powershell_elevated_interactive` is an error.
- Shared folders are links to `\\vboxsvr\NAME`, as in Vagrant, but vgo fails
  when the share cannot be reached. `owner`, `group`, `mount_options` and the
  `rsync` type are errors.
- Refused before the machine is made: networks with `auto_config` (vgo does not
  set up networks in Windows), a hostname with a dot, `cloud_init`, a guest
  other than `windows`, and the `docker`, `podman`, `ansible` and
  `ansible_local` provisioners. No key is inserted.
- `upload --temporary` and `--compress` are errors. `ssh` and `ssh-config` do
  not work for a winrm machine.
- `vgo powershell` does not change `TrustedHosts` of the host; it prints the
  command. The password reaches the local PowerShell in its environment.
- `vgo rdp` runs on Windows hosts only and uses `rdp.username` when written.
  As Vagrant does, it stores the password with `cmdkey`, on a command line, and
  says how to remove it.
- `winssh` is not built: the SSH communicator runs `bash` and copies with `cat`,
  so Windows would need its own commands and transfer. `config.winssh` and
  `config.windows` are errors.

Tested against a fake WinRM endpoint, which takes Basic authentication only, and
a fake VirtualBox. On Windows, tests also run the PowerShell that vgo sends with
the local Windows PowerShell, with a fake task scheduler. The NTLM handshake and
sealing, the real task scheduler, renaming, restarting, the shared folder links,
RDP and remoting have never run.

Consequences: a Windows box that works with Vagrant may still fail; expect
fixes at the first real run. NTLM brings Kerberos modules into the binary,
which vgo does not use.

## ADR-043 Windows installer (Accepted)

Context: a release had only a zip for Windows. The user had to unpack it, choose
a folder and change `PATH` by hand.

Decision: an MSI for amd64 and one for arm64, built by `make installer` from the
zip files GoReleaser left in `dist/`, so both ship the same bytes. The source is
`tools/installer/vgo.wxs`; the program around it is `tools/installer`.

What it does:

- Installs for the current user only, into `%LocalAppData%\Programs\vgo`, without
  administrator rights. `ALLUSERS` is refused. A per-machine install was left
  out: it needs a second set of rules for the folder, `PATH` and upgrades, and
  Windows cannot upgrade between a per-user and a per-machine install.
- Installs `vgo.exe`, `LICENSE`, `LICENSE.vagrant`, `NOTICE` and `licenses\`.
- Adds the folder at the end of the user's `Path`, and removes that entry on
  uninstall.
- The folder is fixed. A property to change it would be lost at the next upgrade.
- Upgrade: a fixed UpgradeCode, `7C0F7A0B-5B0E-4E0C-9D53-3F1A8C2E6D41`, which must
  never change and is the same for both processors. The old version is removed
  first, in the same transaction, so a failed upgrade should bring it back
  (Windows Installer does this; not tested).
- A downgrade is refused with a message.
- The folder belongs to the installer: an upgrade also replaces files the user
  edited there (`REINSTALLMODE=amus`), so that none gets lost.
- One entry in Installed Apps. On Windows 11 it is kept in the list of the
  computer (`HKLM`) although the install is per user; Windows does this itself.
- Uninstall does not touch `~/.vgo.d` (boxes, plugins, machine records).
- No custom programs run during the install, and no window asks questions.
- A running vgo is not stopped by an upgrade (`MSIRESTARTMANAGERCONTROL` is
  `DisableShutdown`). Not tested.

Versions: Windows Installer compares `x.y.z` numbers only, at most
255.255.65535. Everything after them is cut off for that purpose:
`0.0.1-snapshot+584d930` becomes `0.0.1`. The full version is shown in the
comments of the entry in Installed Apps, and `vgo version` prints it. So all
builds of one `x.y.z` (snapshots, `-rc.1`, the release) replace each other, in
any order: installing `1.0.0-rc.1` over `1.0.0` is not refused.

Tool: WiX 5.0.2, pinned as a local .NET tool (facts from the projects' own
pages, 2026-12-23):

| Tool | Terms | Support | Result |
|---|---|---|---|
| WiX 5.0.2 (2024-10) | MS-RL, no fee | Security fixes ended 2026-02-05 | **Chosen** |
| WiX 6.0.2 | MS-RL source; the released binaries fall under the maintenance fee (terms v1.0) | Security fixes until 2027-02-05 | No |
| WiX 7.0.1 (2026-10) | As 6, terms v1.1: a fee of US$10 a month or more for revenue-generating use from US$10,000 a year. **Every** user must accept an agreement before it builds | Until 2028-02-05 | The next step, see below |
| Inno Setup | Own free licence; commercial users are asked to buy one | Active | Makes a setup `.exe`, not an MSI |
| NSIS 3.13 (2026-09) | zlib and others | Active | Makes an `.exe`; `PATH`, upgrade and uninstall are scripts we would write |
| msitools 0.106 (`wixl`) | LGPL/GPL | Active | Runs on Linux, but knows only part of the WiX language and has no Windows checks |
| GoReleaser `msi` | Paid edition only | Active | No |

An MSI was chosen because Windows itself then does the install, the upgrade, the
roll back and the `Path` entry, and because company tools and winget know it.

WiX 5 is out of support, which is a real drawback. It is accepted because WiX
runs only while building, reads only our own files, and puts none of its own code
into the MSI (no extensions, no custom actions). The WiX repositories list no
published advisory for version 5 (the last ones were fixed in 4.0.5). WiX 7 is
the better choice as soon as the owner of the project reads and accepts its
agreement; an agent cannot accept it for them. A project without revenue owes no
fee. The change is then: the version in `.config/dotnet-tools.json`, `-acceptEula
wix7` in `build.go`, and a new test run; 7 was not tried here.

WiX 5 was made for .NET 6. `tools/installer` starts it on the newest .NET present
(tested with .NET 11.0.1).

Windows Installer's own checks (ICE) run on every build and must pass, except
ICE38, ICE64 and ICE91, which are about roaming profiles (LocalAppData does not
roam) and ICE61, which warns that a version may replace itself.

Checksums: `make installer` adds the MSI files to `dist/checksums.txt`.
`make release-snapshot` empties `dist/`, so run it first.

Signing: there is no certificate, so nothing is signed. Effects: SmartScreen
shows "Windows protected your PC" for a downloaded file, and Smart App Control,
where it is on, may block it with no way around. A checksum shows an
intact download, not who made it. When there is a certificate: sign `vgo.exe` in a
GoReleaser build hook, before it is archived, and the MSI in `buildAll`
(`tools/installer/build.go`) after `validateMSI` and before `addChecksums`.

winget: `make winget-manifests URL=https://...` writes the three manifest files
into `dist/winget/`. It refuses a snapshot, and downloads each MSI from its final
address and compares it with the one in `dist/`, so it works only after a release
was published. Nothing is sent to winget. The package name would be
`NoobforAl.vgo`.

Differences from Vagrant: Vagrant's Windows installer is per machine and brings
its own Ruby. This one is per user and holds one program.

Limits:

- Building and testing need Windows.
- Windows policies (`DisableMSI`, `DisableUserInstalls`) can forbid it; use the zip.
- If the folder was on the user's `Path` before the install, uninstall removes
  that entry too.
- Two builds of the same version are not byte for byte the same: WiX makes a new
  ProductCode each time.

## ADR-044: Completion asks vgo (accepted)

**Context.** The completion scripts were made from the command table and knew
only commands and the global options. Subcommands, their options and names from
the project were missing. Names cannot be in a script: they change with the
directory.

**Decision.**

- *The script is a thin shim.* On Tab each shell runs
  `vgo autocomplete complete <shell> ...`, a helper that the help does not list,
  and offers what it prints. Reading the command line is thus written once, in
  Go, and not four times in shell languages. The helper takes about as long as
  `vgo --version`.
- *One source.* `internal/cli/completion.go` describes the commands of the table:
  subcommands, what each argument is, and which options have known values. The
  options themselves are not written there. vgo asks the command: it runs it with
  `-h`, and `Invocation.Parse` hands over the options instead of printing the
  help. A test in `cmd/vgo` checks that the description fits the commands.
- *Plugins.* A command of a plugin is offered by name. It has no description and
  is never run or asked, so no plugin starts. `vgo plugin uninstall` completes
  names from the install records.
- *It only reads.* Machine and push names come from the project files, which vgo
  parses and never runs; box names from the box directory. No program, provider,
  plugin or network is used. A missing or broken project gives an empty answer,
  no message and status 0. After 2 seconds the helper gives up.
- *Names are untrusted.* The answer is read as data, never evaluated, and each
  shell quotes the word for its command line: `printf %q` in bash, `compadd` in
  zsh, fish itself, and `EscapeSingleQuotedStringContent` in PowerShell. Names
  with control or invisible characters, names that start with `-` and names that
  hold a secret of the project are not offered.
- *Which vgo runs.* Always the one on the `PATH`. Tab after `./vgo` does not run
  a program of the project directory.

**Differences from Vagrant.** Vagrant's scripts have fixed lists and read machine
names with `grep` from the Vagrantfile or from `.vagrant`. zsh, fish and
PowerShell offer more here than there.

**Limits.**

- Snapshot names are completed for VirtualBox only, which keeps them in its own XML
  files (`VirtualBox.xml` names the file of each machine). With the other providers
  only their program knows the names. Without a machine, `snapshot restore` and
  `delete` offer the names that every machine of the project has, because they act
  on all of them.
- IDs from `global-status`, download IDs, box versions for `--box-version`,
  provisioner names and the options of plugin commands are not completed.
- If the user has set `VAGRANT_LOG_FILE`, Tab adds lines to that log, as every
  run of vgo does.
- fish: a name that starts with `~` is not offered, because fish would expand it.
- bash: inside open quotes a name that needs more quoting is not offered.
- bash 3.2 (macOS) offers file names where a name is wanted but none fits.
  PowerShell does so everywhere.

## ADR-045 Chef, Puppet, Salt and CFEngine provisioners (Accepted)

Context: Phase 9 asks for the last provisioners of Vagrant: `chef_solo`,
`chef_zero`, `chef_client`, `chef_apply`, `puppet`, `puppet_server`, `salt`,
`cfengine` and `container`. Since Vagrant wrote them, some vendors changed how
their packages are given out (checked on 2026-12-22):

| Vendor | Then | Now |
|---|---|---|
| Chef | The installer gives packages to everybody | The installer and its version list answer, but the packages need a licence ID (HTTP 402 without). Chef 15 and later also asks to accept a licence |
| Cinc | - | The free build of Chef, from the same kind of installer |
| Puppet | Packages for everybody | The public repositories have old releases only. OpenVox is the free build. Debian has its own `puppet-agent` |
| Salt | `bootstrap.saltproject.io` | The script and its SHA-256 are in the GitHub releases of `salt-bootstrap` |
| CFEngine | `cfengine.com/pub` | Leads to an Amazon S3 address, which the vendor documents. `apt-key` is gone |

Decision:

- All of them run inside a Linux machine. The code is in `internal/config` and
  `internal/provision`. The settings are typed, in both formats; an unknown or
  impossible one is an error with its place, before anything is made.
- **Folders** (cookbooks, roles, data bags, nodes, environments, manifests,
  modules) become normal synced folders, so they work with every provider and
  every folder type. When one is not in the machine, the error says to run
  `vgo reload`.
- **Files** go to a directory that only the login user can enter, and from there
  to their place, where they belong to root. Keys, the JSON of Chef and the
  configuration have mode 0600. The validation key, the data bag secret, the keys
  of Puppet and of Salt are removed after the run, also when it fails or is
  interrupted.
- **Secrets in the output**: the lines of a key file, `license_id` and the proxy
  passwords are always masked. The new setting `sensitive` also masks the JSON,
  facts, variables and pillar, as it does for Ansible.
- **Arguments**: a string is split into words like a shell does, and every word is
  quoted. Shell syntax such as `$(...)`, `|` or `;` is an error.
- **A box** may use these provisioners only when no setting names something of the
  computer. Otherwise the provisioner is left out with a warning (ADR-034).
- **Windows machines** (WinRM) are refused. There is no Windows box to test with,
  and Vagrant itself has no `puppet_server` or `cfengine` there.
- **`container`** is refused. Vagrant accepts the name, and then does nothing: it
  is only the base of `docker` and `podman`.

Chef:

- With `product = "chef"` and no licence ID, vgo does not start a download that
  must fail. It says what is needed: `license_id`, or `product = "cinc"`.
- vgo never accepts the Chef licence for the user. The error says how to do it.
- The certificate of the server is checked. Vagrant turns that off for
  `chef_client`. `custom_config_path` can turn it off again.
- `delete_node` and `delete_client` are errors when true: they need `knife`, which
  is no longer installed with the client.
- `binary_path` and `binary_env` also work for `chef_apply`; Vagrant ignores them.
- More than one directory in `environments_path` is an error. Chef reads one.

Puppet:

- As in Vagrant, Puppet is not installed. The error names the packages. It is also
  found in `/opt/puppetlabs/bin` when that is not in the `PATH`.
- `structured_facts` go to the directory that the Facter of the machine reads.
  On Debian's own package that is not the one Vagrant writes to, so there Vagrant's
  facts are silently lost.

Salt:

- The bootstrap script is downloaded on the computer and compared with the
  published SHA-256, then copied to the machine. `bootstrap_script` replaces it.
- `run_overstate` is an error when true: Salt has had no `state.over` since 2015.
- The keys are in a new directory for each run, below `temp_config_dir`.
- The `salt` command ends with status 0 when it reaches no master, so Vagrant takes
  that for a success. vgo waits until a minion answers its master before
  `run_highstate`, and it is an error when none does or the master does not run.
- `minion_id` and `master_id` are also set when Salt is there already.

CFEngine:

- A `run_file` is checked with `cf-promises` first. With a file that it cannot
  read, `cf-agent` runs another policy and ends with status 0.
- `masterfiles/failsafe.cf` runs only when it is there; newer versions have it
  built in.

Limits:

- `cf-agent` ends with status 0 when a promise is not kept, so vgo cannot see it.
  Vagrant cannot either. The output shows it.
- Chef and CFEngine install on Debian, Ubuntu, RHEL, CentOS, Rocky, Alma, Fedora,
  Amazon Linux and SUSE. On others, install them first with a shell provisioner.
- `synced_folder_type = "nfs"` and the like follow the provider's own limits.

## ADR-046 More guest systems

Context: Phase 6 asks for the BSD and rarer Linux guests, Phase 11 for the
macOS guest.

Decision:

- `internal/guest/catalog.go` lists every guest. A guest implements only the
  interfaces of `core` for what it can do; a provider that asks for more says
  the guest is not supported for it.
- What works, by guest ("all Linux" is hostname, networks, VirtualBox folders,
  rsync, keys, halt and reboot):

| Guest | Can do |
|---|---|
| `alt`, `coreos` (Flatcar), `elementary`, `gentoo`, `kali`, `mint`, `nixos`, `photon`, `pld`, `slackware`, `tinycore`, `trisquel` | All Linux |
| `freebsd`, `dragonflybsd` | Hostname, networks, VirtualBox folders, rsync, keys, halt |
| `openbsd`, `netbsd`, `darwin` | Hostname, networks, rsync, keys, halt |
| `solaris`, `solaris11`, `omnios`, `smartos` | Hostname, networks, VirtualBox folders, rsync, keys, halt |
| `openwrt`, `haiku` | Hostname, rsync, keys, halt |
| `esxi` | Hostname, networks, keys, halt |
| `bsd` (any other BSD) | Keys, halt |

- Vagrant has no reboot outside Linux and Windows, so `reboot: true` is refused
  there.
- Left out, with an error that says why: `atomic` (Project Atomic ended) and
  `funtoo` (Funtoo ended). A Funtoo machine is detected as `linux`, because the
  settings of Gentoo would do nothing in it. Void Linux is `linux`: Vagrant has
  no Void guest.
- `guest.Family` names the system another one is made from, so that the Docker,
  Podman and Ansible provisioners install on Kali as on Debian, and on Mint,
  elementary and Trisquel as on Ubuntu.

Differences from Vagrant:

- An interface is found by its hardware address, not by counting. Only Solaris
  10 is still counted (`e1000g` and the number of the adapter).
- FreeBSD, DragonFly, OpenBSD and Slackware: vgo fails when a static address did not come
  up. Vagrant ignores the result.
- BSD and macOS get the hostname at 127.0.0.1 in `/etc/hosts`. Vagrant writes
  127.0.1.1, where only Linux answers.
- A missing `hostname=` line in `rc.conf` is added; Vagrant changes one only.
- NixOS: Vagrant writes `vagrant-hostname.nix` and `vagrant-network.nix` and
  stops, so nothing changes. vgo runs `nixos-rebuild switch` too, which takes a
  while, and refuses when `/etc/nixos` does not import the file.
- Photon uses systemd-networkd, not `ifconfig`, which it no longer has.
- Slackware: Vagrant writes the address as the netmask, and `/etc/hostname`,
  which Slackware does not read. vgo writes the netmask and `/etc/HOSTNAME`.
- Gentoo: always named by the first label, and `net.DEVICE` is added to the
  default runlevel.
- Solaris 11 and OmniOS use `ipadm`; DHCP is DHCP (Vagrant asks for `addrconf`,
  which is IPv6).
- OpenBSD and NetBSD install rsync over HTTPS, from the server the system is
  set up with if there is one.
- FreeBSD: Ansible is installed as the newest `py3*-ansible`; the `py37-ansible`
  of Vagrant is gone.
- systemd is recognised by `/run/systemd/system`, not with `ps`, which small
  systems do not have. This is for all Linux guests.
- `config.solaris`, `config.solaris11` and `config.smartos` stay errors. Use
  `config.ssh.sudo_command` for another way to become the superuser. SmartOS
  always uses `pfexec`.

Other parts that assumed Linux:

- `upload` and `download` ran their line in the login shell of the user, which
  may be the csh of a BSD. The line now goes through `sh -c`.
- `core.RsyncRemote` is new: OpenWrt and Haiku have no sudo, so rsync runs as
  `rsync -zz` there and the owner of the files is left alone, as in Vagrant.

Limits:

- `config.ssh.shell` is `bash -l`, as in Vagrant. A machine without bash needs
  `config.ssh.shell = "sh"`.
- No static IPv6 on NetBSD, Solaris, ESXi, Slackware, Tiny Core and ALT's etcnet:
  Vagrant has no settings for it. It is refused before anything is changed.
- VirtualBox folders on OpenBSD, NetBSD and macOS are refused, as in Vagrant.

## ADR-047: Provider plugins (accepted)

**Context.** ADR-037 gave plugins commands, provisioners and synced folders.
Providers were left out until vgo had more than one of its own.

**Decision.**

- *The plugin answers for one machine, vgo does the rest.* A provider has eight
  methods: `Usable`, `Check`, `State`, `Create`, `Start`, `Halt`, `Destroy` and
  `SSHInfo`. Suspend, snapshots and forwarded ports are optional interfaces.
  Boxes, locks, the machine ID, the wait for SSH, the key, the hostname, rsync
  folders, provisioners and triggers stay in vgo (`internal/provider/external`).
- *Protocol 3, and 2 still works.* Only new calls were added. A plugin says 3
  only if it has a provider, so older plugins need no new build, and an older vgo
  refuses a provider plugin with a clear message instead of hiding a part of it.
  Protocol 1 and older are refused.
- *Nothing is started to find out.* The install record says which providers there
  are, which boxes they take and what they can do. A plugin starts when a machine
  of its provider is used. To choose the default provider vgo does not ask it: if
  the project names a plugin provider, it counts as usable, and an error comes
  when the machine is used.
- *Only the user chooses.* A plugin provider is the default only if the project
  or the user's own Vagrantfile names it. In the Vagrantfile of a box, its block
  and its overrides are ignored, with a warning.
- *Names.* A plugin cannot take `virtualbox`, `docker` or `hyperv`, nor the names
  Vagrant knows: `libvirt`, `vmware_desktop`, `vmware_fusion`,
  `vmware_workstation`, `parallels`.
- *Settings.* `provider "name" { }` takes settings and tables in both formats,
  not calls. The plugin judges them in `Check`, before anything is made.
- *Boxes.* A provider names the box formats it takes. vgo then requires a box,
  installs it and gives `Create` its directory. A provider without formats needs
  no box, as with Docker; a `vm.box` is then ignored with a warning.
- *The ID comes first.* The plugin gives the ID with `Created`, during `Create`.
  If `up` fails after that, vgo calls `Destroy`, and forgets the machine only
  when `State` says it is gone. Otherwise the ID stays, for `vgo destroy`.
- *Crash and hang.* Each machine has its own plugin process. A question may take
  1 minute, and work 30 minutes without a word from the plugin. After a crash, a
  time-out or Ctrl-C vgo ends a process that does not stop, then asks a new one
  what there is. A failed call is not repeated.

**Differences from Vagrant.** Vagrant providers are Ruby classes that build their
own action chains. Here the chain is fixed. `package` is not supported. Halt is
the work of the plugin, because what it runs may be a computer that must not be
switched off; `graceful_halt_timeout` therefore has no effect, with a warning.

**Refused before anything is made.** Private and public networks, disks,
cloud-init, `base_address`, `box_download_options`, every communicator but SSH,
and forwarded ports if the plugin does not forward them.

**Limits.**

- Machines of one plugin provider start one after another.
- vgo does not check memory, CPUs or disk space for them (ADR-028, ADR-038).
- `vgo validate` does not ask the plugin about its settings. Like Docker, a
  provider without boxes needs `VAGRANT_DEFAULT_PROVIDER` for `vgo validate`.
- If a plugin breaks in `Create` before it gives an ID, vgo cannot find what is
  left. It says so.
- After a plugin is uninstalled, vgo cannot reach its machines until it is
  installed again.
- An unprivileged container may not change its hostname, so `vm.hostname` fails
  there after the boot.
- A command that uses a machine starts the plugin and asks `Usable` each time.

## ADR-048: NFS and SMB synced folders

**Status:** accepted. Extends ADR-034 (a box is untrusted).

**Context.** Both types change the computer, not only the machine: NFS adds
lines to `/etc/exports`, SMB adds a share and gives a password to the machine.

**General decisions**

- `nfs` and `smb` are used only when a folder names them, or when the user's own
  `allowed_synced_folder_types` does. The defaults stay `virtualbox`, then
  `rsync`, also with Hyper-V.
- What a machine left on the computer is taken away before the machine is
  deleted. If that fails, for example without administrator rights, `destroy`
  stops and the machine stays, so that nothing is forgotten.
- A box may name these types only for directories inside the project; links are
  followed first. A box may not set the mapping of users, export options, the
  name of a share, its address or credentials, nor
  `allowed_synced_folder_types` with one of these types. vgo warns and ignores
  such a setting.
- Windows guests cannot use either type.

**NFS**

- Linux and macOS hosts. On Windows it is refused with a reason.
- Each machine has a block in `/etc/exports` between `# VGO-BEGIN: <user>
  <state directory> <machine ID>` and `# VGO-END:`. The markers are not
  Vagrant's, so neither program removes the blocks of the other. A block without
  an end stops vgo; it then changes nothing.
- vgo shows the lines and the command before it uses `sudo`. The text reaches
  `sudo tee` on its input. When nothing changed, sudo is not used.
- vgo looks whether the server runs after it started it: some start scripts report
  success without a server.
- When the server does not take the exports, the old file is put back.
- vgo adds `retry=0` to the mount and tries four times itself. `mount.nfs` alone
  would try for two minutes each time.
- Blocks of the same user and state directory whose machine is gone are removed.
  If one project of the machine index cannot be read, none is removed.
- On Linux every byte of a path other than letters, digits and `/._-` is written
  as an octal number, and each option and address is checked, so nothing in a
  project can add an option or a line. macOS has no such escape: a path with a
  quote, a backslash or a control character is refused.
- The machine needs a network where the computer has an address too. The provider
  tells both addresses (`core.NFSProvider`); VirtualBox does so for host-only
  networks. An address from DHCP comes from the guest additions, so it is taken
  only when it is in that network.

**SMB**

- Windows and macOS hosts, as with Vagrant.
- Windows lets only an administrator make shares. vgo checks this before the
  machine is made. A later `up` without these rights uses the shares that are
  there.
- The share is named `vgo-<machine>-<folder>` or by `smb_id`. The shares made
  are recorded, and only those are removed, and only while they still have the
  mark (Windows) or the path (macOS) vgo gave them. A share of somebody else
  for the same directory is used and never changed.
- Name and password come from the settings or a question without echo. They are
  kept in memory as a secret, are hidden in messages and logs, and are not in the
  state directory or on a command line. In the machine they are in a file of mode
  0600 in `/etc` that is removed when the mount ends, also when it fails.

**Differences from Vagrant**

| Vagrant | vgo |
|---|---|
| NFS uses UDP by default | TCP by default, because new Linux kernels have no NFS over UDP. `nfs_udp: true` asks for it, and is refused with version 4 |
| A directory of root maps the machine to root | Refused unless vgo runs as root or `map_uid` is set |
| The share is open to Everyone | Only to the account given |
| SMB version 2.0 | 3.0; set `mount_options: ["vers=2.0"]` for old guests |
| Password in the machine for the time of the mount | The same. The question says so |
| Prunes the exports of every unknown machine | Only its own, see above |

**Limits**

- NFS works with the VirtualBox provider only. Another provider has to implement
  `core.NFSProvider`.
- The machine knows the password while it mounts. An account made only for this
  is safer.
- Shares and exports of a machine that was deleted outside of vgo: the exports go
  with the next machine that uses NFS, the shares stay.

- NFS 4 finds a directory from the root of the computer, so the root file system
  must be one that can be exported. This is a rule of NFS 4, not of vgo.

ADR-049 was kept free for WinSSH, which is not built (ADR-042).

## ADR-050 libvirt provider (Proposed)

Context: Vagrant has no libvirt provider in its core, so there is nothing to
port. The community plugin vagrant-libvirt (MIT) shows which boxes and which
setting names people have. No code was taken from it.

### How vgo talks to libvirt

Decision: vgo runs `virsh` through `process.Runner`. DEPENDENCIES.md had
suggested `digitalocean/go-libvirt`.

- Everyone who uses libvirt has `virsh`. It adds no module and no licence.
- Its errors are the ones people find on the web, and vgo shows them.
- A test replaces the runner, as with VirtualBox and Hyper-V.
- `libvirt.org/go/libvirt` needs CGO, which the release builds turn off.

Rules for each call: no shell; every value is written as `--name=value`, so it
cannot be read as an option; XML is made by `encoding/xml` and goes in over
standard input; the language is C; `virsh` has no terminal, so it cannot stop to
ask for a password. Whether something exists is found by listing it, never by
reading an error text.

### Where it works

Linux on amd64, with the system libvirt of this computer (`qemu:///system`).
Another computer and the session of a user are refused: vgo reaches a machine by
an address that only this computer has, and a session has no such network.
Priority 3: below VirtualBox (6), Docker (5) and Hyper-V (4).

### Boxes

A box is untrusted, and QEMU opens its disk with more rights than it deserves.

- Both forms work: `box.img`, and a `disks` list. A disk path must be the plain
  name of an ordinary file in the box. Only qcow2, only amd64, at most 4 disks.
- vgo reads the qcow2 header itself, before any program opens the file, and
  refuses a backing file, an external data file, encryption and unknown features.
  `qemu-img info` cannot do this safely: some versions open the file that a
  crafted image names (CVE-2024-4467). This is about 40 lines.
  `lima-vm/go-qcow2reader` reads whole images, which vgo does not need.
- A box may set memory, cpus, machine_type, cpu_mode, disk_bus and
  nic_model_type. Everything else in its libvirt block is left out with one
  warning. Raw XML does not exist in vgo at all.

### Storage

The disk of a box is copied once into the storage pool, read only (0444). Each
machine has its own qcow2 volume on top. The copy goes with the last machine that
needs it: only when no volume of an active pool is based on it and no other
machine opens it. In doubt it stays, and vgo says so. vgo does not make the
storage pool; without one it says how to make it.

### What belongs to vgo

Machines and networks carry the ID of the vgo home and their own UUID in their
libvirt metadata. vgo checks both before it changes or removes one. Volumes have
no metadata: those of a machine have its random UUID in their name, and those of
boxes are listed in `<home>/libvirt`. A record is written before anything is made,
so the next `up` cleans up after one that was killed. One lock per home guards
the shared parts.

### Networks

- One NAT network per home for all its machines, on the first free
  192.168.130-199.0/24. vgo and the machine talk over it. Its DHCP leases give the
  address.
- `private_network` makes an isolated network, which the machines with the same
  subnet share. An active network of the user with that subnet is used as it is
  and never changed.
- Networks go with the last machine that needs them.

### Lifecycle

- The machine is defined again from the configuration at every boot, so changes
  made with `virsh edit` are lost.
- `suspend` saves to disk (managed save). vagrant-libvirt pauses by default, which
  a restart of the computer would lose.
- Snapshots are internal qcow2 snapshots. QEMU takes only letters, digits, `-`,
  `_` and `.` in the name for a running machine, so vgo asks for that always.
- There is no graphics device: a VNC server would be open to every user of the
  computer. `virsh console` works.

### Differences from vagrant-libvirt

- Settings vgo does not know are errors, not ignored, but only when the libvirt
  provider is used. Old Vagrantfiles used with VirtualBox keep working. Ruby code
  in such a block that vgo cannot read counts in the same way.
- Default folder type is rsync; no NFS, 9p or virtiofs.
- No `package`, forwarded ports, public networks, extra disks, cloud-init, UEFI,
  other architectures, remote hosts, or `libvirt__*` network options. Each is
  refused before anything is created.

Limit: if the user removes the machine with `virsh undefine`, vgo sees no machine
any more, and its disk volume stays in the pool.

## ADR-051 Linked clones on VirtualBox (Accepted: requested)

Context: with `linked_clone`, Vagrant imports a box once as a "master" and makes the
machines as clones that store only their changes. The disk of the master is part of
every clone.

Decision: as Vagrant, with these rules.

- **One master for each installed box** (name, version, provider, architecture).
  `virtualbox_master.json` in the directory of the box names it. The master is never
  started, and is called `<box>_vgo_master_<time>_<number>`.
- **One lock** covers looking for the master, making it, its snapshot, and the clone.
  It works between processes. Vagrant takes one lock by the name of the box and
  another for the snapshot.
- **vgo never deletes a master that is finished**, not with the last clone and not
  with the box. Vagrant does not either. The user can delete it in VirtualBox once
  no clone is left; the next `up` makes a new one.
- **A master that is not finished is removed.** Its name is recorded before the
  import and its ID only after the snapshot, and clones are made only after that. A
  record without an ID is what a killed run left, and nothing depends on it.
- **`destroy` refuses a machine that has linked clones**, before it is turned off.
  VirtualBox does not protect them: it keeps the disk but unregisters the machine
  the disk belongs to. This can only happen when somebody cloned a machine of vgo by
  hand.
- **A box may not contain `virtualbox_master.json`.** It could name any machine of
  the user. vgo also deletes only a machine whose name has the mark of a master.
- `linked_clone_snapshot` names another snapshot of the master. If it is missing it
  is made, as in Vagrant.
- The disk of a clone cannot be resized. `config.vm.disk` puts a full, larger copy
  in its place, which no longer shares the disk of the master.
- The check of the free disk space counts the box twice when there is no master yet.

Consequences: the master stays after `vgo box remove`, and takes the space of the box.

## Open questions

1. The pasted spec stops partway through D1. Is there a D2 or later?
2. Should vgo ever import an existing Vagrant machine or box store? Proposed: not
   before Phase 12.
3. Should HCL get variables and `for_each` for repeated machines? Ruby loops are
   the most common thing the subset cannot express.
4. Answered 2026-12-12: the test box is `generic/alpine319` 4.3.12 (Roboxes),
   downloaded from the public registry and kept locally in `testboxes/`, with its
   source and SHA-256 in `SOURCE.json`. It is not redistributed. The checksum
   comes from the same registry, so it shows an intact download, not a trusted
   publisher.
5. Will the repository be published as `github.com/NoobforAl/vgo`? Plugin projects
   need to fetch `pkg/sdk`; until then `plugin create` points them at your local
   copy.
6. Is any legacy crypto algorithm needed for old boxes? Unknown until tested.
7. Should abbreviated long flags be supported for script compatibility?
