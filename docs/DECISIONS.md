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
adapter 1; `base_address`; linked clones; network setup on a Linux that vgo does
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
  the container is not resized.
- `docker-run` holds the lock of the machine while the program runs.

Hyper-V, where vgo differs from Vagrant:

- `suspend` saves the machine to disk (`Save-VM`) instead of pausing it.
- No question about the switch: `bridge`, else the only switch, else the Default
  Switch, else an error. vgo creates and changes no switch.
- Only boxes with a `.vmcx` file. Import removes the DVD, floppy, serial pipe,
  network connections, Fibre Channel and graphics adapters of the box machine,
  and refuses physical or differencing disks, disks outside the box and assigned
  devices.
- Synced folders are `rsync` only; SMB is not implemented and vgo asks for no
  password. `package` is not supported.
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
  run yet, such as `ansible` or `nfs`. Provider plugins are not part of this.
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
