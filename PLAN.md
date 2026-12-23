# vgo plan

A phase starts only after the previous one meets its Definition of Done. Design is
in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md), decisions in
[docs/DECISIONS.md](docs/DECISIONS.md), component status in
[docs/PARITY.md](docs/PARITY.md). Where an inventory suggests a different phase,
this file wins.

**Order:** 0 to 6, then **10 (plugins)**, then 7, 8, 9, 11, 12, 13, 14. Phase numbers are
kept so that the inventories stay correct.

## Quality gates (every phase with code)

```bash
make check         # format, tidy, lint, extra linters, tests, vuln, sec, cross-compile
make race          # race tests, needs gcc
make race-docker   # race tests in a Linux container, for hosts without gcc
```

A check that was not run is reported as not run.

Before writing a protocol or a file format, look for a trusted package that is
still kept up: the standard library first. See "Protocols: a package first" in
[docs/DEPENDENCIES.md](docs/DEPENDENCIES.md). (Requested 2026-12-14.)

Every phase also: no placeholder that reports success; no silently ignored option;
unimplemented commands and options say so and exit non-zero; `PARITY.md` updated;
ported files carry the IBM MIT header.

## Phase 0: analysis and design

- [x] Licence, `NOTICE`, reference licence copy
- [x] Inventories: core, CLI, environment, configuration, tests, plugins, other areas
- [x] Architecture, parity map, decisions, dependencies, this plan
- [x] Your approval of the architecture and the Proposed decisions

Done when: approved.

## Phase 1: CLI skeleton

Depends on: 0.
Objectives: a binary that parses commands like Vagrant and explains what is not
there yet.
Deliverables: `go.mod`; `cmd/vgo`; `internal/{cli,ui,apperr,platform,process}`;
global flags; `help`, `list-commands`, `version`; aliases; environment variables
marked phase 1 in `inventory/env.md`; CI workflow; `Makefile` with linters;
`internal/logging` with log files; `doctor`; `install` for VirtualBox, Docker,
Hyper-V and OpenSSH on Windows.
Tests: flag interleaving and `--` passthrough; machine-readable escaping; UI
selection order; exit codes; golden help and log output; secret scrubbing;
`doctor` and `install` against a scripted runner (nothing is really installed in
tests; a real install is run only when you ask).
Done when: all 37 command names are recognised, each unimplemented one reports
that and exits 1, and gates pass on Windows with Linux and macOS compiling.

- [x] Code and tests; all gates except `govulncheck` pass (2026-12-12)
- [x] CI and `govulncheck` pass on the pushed code (since commit `9e8bc15`)

Left for later phases: `VAGRANT_VAGRANTFILE` is not read and `VAGRANT_CWD` only
affects `doctor` until configuration loading exists (Phase 2). No real installer
has been run by `vgo install`.

## Phase 2: configuration

Depends on: 1.
Deliverables: `internal/{config,version}`, HCL front end, Ruby subset front end,
layering, merge, finalize, validate, provider overrides.
Tests: merge behaviour per namespace; tri-state values; ordering; the box package
template; rejection messages with line numbers; fuzzing of both front ends.
Done when: the `vm`, `ssh` and `vagrant` keys in `inventory/config.md` load, merge
and validate, or are rejected as unsupported; nothing is ignored.

- [x] Code and tests; local gates pass except `govulncheck` (2026-12-12)
- [x] CI and `govulncheck` pass on the pushed code (since commit `9e8bc15`)

`validate` moved here from Phase 5. Left for later: a box's own Vagrantfile is
read once boxes exist (Phase 4); the JSON form of `Vagrantfile.hcl` is not read;
no result has been compared with real Vagrant, which is not installed (ADR-027).

## Phase 3: core

Depends on: 2.
Deliverables: `internal/{core,action,state,plugin}`; environment, machine,
targeting, default provider selection, batch, locks, index, ownership guard; a
fake provider in `test/fakes`; the `pkg/sdk` interfaces; `verify state` and
`verify project`.
Tests: rollback order and interrupts; concurrent locks in-process and across
processes; refusal to write into real Vagrant state; atomic writes.
Done when: a fake machine goes through its lifecycle with rollback, under `-race`.

- [x] Code and tests; `-race` passes on Linux (2026-12-12)
- [x] CI and `govulncheck` pass on the pushed code (since commit `9e8bc15`)

No command changes a machine yet: the first one is `up` in Phase 5. Left for
later (ADR-029): two-step Ctrl-C in `cmd/vgo` (Phase 5), targeting a machine by
its index id and the moved-project warning (Phase 7), the box Vagrantfile
(Phase 4), `verify box` and `verify file` (Phase 4).

## Phase 4: boxes

Depends on: 3.
Deliverables: `internal/box`; `box add|list|remove|outdated|prune|repackage|update`;
`internal/download` with retry and resume; `download list|resume|clean`; catalog
metadata; safe extraction; `verify box` and `verify file`; a modern progress bar
for downloads and extraction, with `--no-progress` and `VGO_NO_PROGRESS` to turn
it off (ADR-025). Before a download or unpack, check free disk space and, if it
is short, warn and let the user choose (ADR-028).
Tests: progress output at fixed widths and with progress off; `httptest` catalog; a server that drops the connection, ignores `Range` or
changes the file; architecture and version resolution; hostile archives
(traversal, links); interrupted add leaves no partial box.
Done when: an Alpine VirtualBox box can be added from a file and a URL. The test
box is `generic/alpine319` 4.3.12, kept in `testboxes/` (not in git). Its own
Vagrantfile loops over provider names with `.each`, so the Ruby reader
reads a loop over a literal list.

- [x] Code and tests; `-race` passes on Linux (2026-12-12)
- [x] The Alpine box added from a file and from its URL, a killed download
      continued, `verify box`, `repackage` and `remove` (by hand, Windows)
- [x] The progress bar in an interactive terminal: `TestTerminalQuestionsAndProgress`
      runs vgo in a real Windows pseudo console (2026-12-23)
- [x] CI and `govulncheck` pass on the pushed code (since commit `9e8bc15`)

Nothing from the box has been run: no machine can be started yet. Behaviour that
differs from Vagrant is in ADR-031.

## Phase 5: VirtualBox and SSH

Depends on: 4. **Needs VirtualBox installed.**
Deliverables: VirtualBox driver and actions for `up`, `status`, `ssh`,
`ssh-config`, `halt`, `destroy`, plus `init`, `validate`, `provider`; forwarded
port collisions; SSH communicator and insecure key replacement; `linux` and
`alpine` guests (detect, halt, keys); `windows` and `linux` hosts (key
permissions); `internal/keys`; keys and passwords held in memory with memguard
(ADR-026), tested also where locked memory is limited; the same disk space check
in `init` and before `up` creates a machine or a disk; step progress for `up` and first setup (step count,
current step, elapsed time) using the Phase 4 progress bar.
Left over from Phase 4: `up` adds a missing box (`box_url`, checksum and download
settings) and checks for updates; `box remove` and `prune` ask before removing a
box a machine uses, and `prune --keep-active-boxes` keeps it; `box outdated` and
`update` use each machine's real provider.
Tests: scripted `VBoxManage` runner with recorded output; in-process SSH server;
opt-in integration test `init`, `up`, `ssh`, `halt`, `destroy` with Alpine.
Done when: the integration test passes on this machine. Synced folders are not
there yet, so the implicit `/vagrant` folder prints a warning and an explicit one
is an error.

- [x] Code and tests; `-race` passes on Linux (2026-12-12)
- [x] `make integration` passed on this machine (VirtualBox 7.2.22, Alpine):
      `init`, `up`, `ssh -c`, `ssh-config`, `halt`, `up`, `destroy`
- [x] Interactive `ssh` (exit status, window size) and Ctrl-C during a real `up`,
      in a real Windows pseudo console (`TestTerminal...`, 2026-12-23)
- [x] Fixed: with `keep_alive` off, a machine that froze right after the login was
      waited for longer than `boot_timeout` (2026-12-23)
- [x] `internal/communicator/ssh` tests: Kaspersky on this computer refuses to
      start their test program (it scores the whole binary, no single test);
      `make test-ssh-docker` runs them in a Linux container, where they pass
      (2026-12-21)
- [x] CI and `govulncheck` pass on the pushed code (since commit `9e8bc15`)

There is no `internal/host` package yet: the only host difference needed, key
file permissions, is in `internal/keys`. Behaviour that differs from Vagrant is
in ADR-032.

## Phase 6: networking, folders, provisioning

Depends on: 5.
Deliverables: private and public networks; VirtualBox shared folders, rsync, then
NFS and SMB; `shell` and `file` provisioners; `provision`, `upload`, `rsync`,
`rsync-auto`; other Linux and BSD guests and their templates.
Tests: golden guest network files; provisioner ordering and run-once rules;
argument quoting; integration with a mounted folder and a provisioner.
Done when: a two-machine project with a private network, a folder and a shell
provisioner works end to end.

- [x] Private and public networks, hostname, VirtualBox shared folders, `rsync`,
      `shell` and `file` provisioners, `provision`, `upload`, `rsync`,
      `rsync-auto`, common Linux guests; `-race` passes on Linux (2026-12-12)
- [x] `make integration` passed on this machine (Alpine): shared folder both
      ways, static address, provisioners, `provision`, `upload`, and two
      machines that reach each other
- [x] NFS folders: Linux and macOS hosts, exports, mount, cleanup, pruning
- [x] SMB folders: Windows and macOS hosts, credentials, mount, cleanup
- [x] `make test-netfolders-docker`: a kernel NFS server, sudo and mounts over NFS 3
      by a user who is not root, and mounts from Samba
- [ ] Mount through vgo with `nfs_version: 4`: the file system of a container cannot
      be the root of NFS 4, so only a mount by hand was tried
- [ ] Run once for real: `New-SmbShare` with administrator rights
      (`go test ./internal/syncedfolder -run TestRealWindowsShare` in an
      administrator terminal), and a Hyper-V or VirtualBox machine that mounts it
- [ ] Run once for real: installing the NFS and SMB client in a machine that has none
      (Alpine, Debian, Red Hat, SUSE, Arch); only the commands were checked, with fakes
- [ ] Run once for real: a macOS host, NFS and SMB
- [ ] Run once for real: NFS with a VirtualBox machine on a Linux computer
- [x] BSD, macOS, Solaris and rarer Linux guests (ADR-046). FreeBSD 14 ran as a real
      machine, by hand; 20 Linux systems run in containers (`TestGuestContainers`)
      (2026-12-23)
- [ ] Guests with a fake only: OpenBSD, NetBSD, DragonFly, macOS, the four Solaris
      systems, Haiku, ESXi, Flatcar, NixOS, PLD, Mint, Trisquel
- [ ] Never run for real on the new Linux guests: folder mounts, halt, reboot, DHCP;
      the networks of ALT and Photon. On FreeBSD: an rsync folder and Ansible
- [ ] Not built: NFS on BSD and Solaris guests, `config.solaris`, `solaris11`, `smartos`
- [x] Run for real (2026-12-21): a public network bridged to the LAN, a
      host-only network over DHCP, a reboot from a provisioner, and a Debian 12
      guest (hostname, static address, shared folder, halt and up)
- [x] Creating a host-only network, which the test removes again (2026-12-22)
- [x] `rsync`, `rsync-auto` and `rsync__exclude` run for real from a Linux host
      (2026-12-23)
- [ ] Never run for real: `rsync` from Windows or macOS
- [ ] Host to guest over the private network: not checked. Kaspersky's
      firewall forbids it; a Windows Firewall rule did not help (2026-12-22).
      Guest to guest works
- [x] CI and `govulncheck` pass on the pushed code (since commit `9e8bc15`)

## Phase 7: remaining lifecycle

Depends on: 6.
Deliverables: `reload`, `suspend`, `resume`, `snapshot`, `package`, `port`,
`global-status`; disks and cloud-init; `none` communicator.
Tests: snapshot push and pop; a packaged box can be added and booted.
Done when: each command passes an integration test.

- [x] The commands, `package`, data and primary disks, cloud-init and the `none`
      communicator; machines by ID; differences are in ADR-035
- [x] `make integration` passed on this machine (Alpine, 2026-12-12); `-race`
      passes on Linux
- [ ] On 2026-12-22, while Hyper-V tests ran beside it, a machine restored by
      `snapshot pop` never answered, and vgo kept waiting for 25 minutes,
      longer than `boot_timeout` (5 minutes). Alone the test passes (pop in
      17s). Where the time went is still not known. Since then (2026-12-23): two
      waits without a limit are fixed (a freeze right after the login, and asking
      which system it is, now 5 minutes), and the test log has times.
      `VBoxManage startvm` still has no limit
- [x] Run for real (2026-12-21): `global-status --prune`, `suspend
      --all-global`, a DVD disk, waiting for cloud-init (on a box the test makes
      by installing cloud-init) and `package` of that machine, which leaves out
      the seed image

## Phase 8: Docker and Hyper-V

Depends on: 6.
Deliverables: both providers; `docker-exec|logs|run`; embedded Hyper-V scripts;
parallel `up` for Docker. Docker is driven with its Go library (ADR-030).
Tests: a fake Docker API server; scripted runners; Docker integration on this machine; Hyper-V needs
administrator rights.
Done when: lifecycle integration tests pass for both, or an untested one is
reported as untested.

- [x] Docker provider and `docker-exec|logs|run`; differences are in ADR-036.
      Integration tests (SSH, image, args, parallel `up`) passed on this
      machine (Docker 29.10.1, 2026-12-13); `-race` passes on Linux
- [x] Hyper-V provider with embedded scripts, tested with a fake host
- [x] Fixed (2026-12-22): where Hyper-V is usable (an administrator shell),
      the provider blocks in a box's Vagrantfile made vgo pick Hyper-V for a
      VirtualBox box. As in Vagrant, they no longer choose the default provider
- [x] VirtualBox integration tests still pass (2026-12-13)
- [ ] **Hyper-V has never run against real Hyper-V** (needs administrator):
      `TestHyperVLifecycle` and `TestHyperVPlugins` are written and skip
      without it; the box is `testboxes/generic-alpine319-4.3.12/hyperv-amd64.box`
- [x] Run for real with Docker (2026-12-21): `expose`, `privileged`,
      `auto_correct`, `pull`, a DHCP network, `docker-exec -i` with piped input,
      `docker-run --detach`, `docker-logs --follow` ended by Ctrl-C, Ctrl-C
      during `up`, and a remote engine over TCP with TLS (Docker in Docker at
      the network address of this computer)
- [x] Found by the remote engine test: a synced folder with a Windows path is
      now refused with a clear reason, where the engine said "invalid mode"
- [x] `docker-exec -t` and `docker-run -t` in a real terminal, which now follow the
      size of the window (`TestDockerTerminal`, 2026-12-23)

## Phase 9: Windows guests, triggers, push, other provisioners

Depends on: 6.
Deliverables: WinRM and WinSSH; `winrm`, `winrm-config`, `powershell`, `rdp`;
triggers; `push`; Ansible, container, Chef, Puppet, Salt, CFEngine provisioners.
Tests: trigger ordering, abort and `on_error`; WinRM against a fake endpoint; a
Windows guest test where a box is available.
Done when: each item is tested or listed as unsupported.

- [x] Triggers, `config.trigger.before` and `after` (ADR-039)
- [x] `docker`, `podman`, `ansible_local` and `ansible` provisioners (ADR-040)
- [x] `push` with `local-exec`, `ftp`/SFTP and `heroku` (ADR-041)
- [x] Windows guests over WinRM on VirtualBox, `winrm`, `winrm-config`,
      `powershell`, `rdp` (ADR-042): code and tests against fakes, and the
      PowerShell scripts run with the local Windows PowerShell
- [ ] **Never run against real Windows**: no Windows box here. Nothing of the
      WinRM, NTLM, elevated, restart, shared folder, RDP or remoting paths
- [ ] WinSSH: not built, listed as unsupported (ADR-042). Without a Windows box
      nothing of it could be tested
- [x] Chef (four types), Puppet (two), Salt and CFEngine (ADR-045), run for real in
      Debian 12 containers, Chef with Cinc; `container` is refused (2026-12-23)
- [ ] Of these never run for real: Chef's own packages (no licence), installing on
      anything but Debian, a CFEngine client of another hub, proxies,
      `install_syndic`, `custom_config_path`. Refused: Windows guests, `delete_node`,
      `delete_client`
- [x] `TestVirtualBoxProvisioners` needs a fast network (cut off at 25 minutes
      on 2026-12-19). `VGO_TEST_APK_MIRROR` now points it at a faster Alpine
      mirror; without one it still depends on the line
- [x] Run for real on Debian 12 (2026-12-21): the Docker install commands,
      the Ansible install, and `podman` (installed by a shell provisioner: vgo
      does not install Podman on Debian, ADR-040)
- [x] `ansible` on a Linux host, against an Alpine machine (2026-12-23); Galaxy and
      vault were not run
- [ ] Never run for real: `push` to a public server or to Heroku (no account)

## Phase 10: plugin SDK

Depends on: 6. Runs before Phase 7.
Deliverables: `proto`, RPC host, `plugin list|create|install|uninstall` (alias
`plugins`), `cap`, `internal/scaffold`, a plugin author guide.
Tests: version negotiation; a plugin that crashes or hangs; each scaffold type
builds and passes its own test.
Done when: a project made by `plugin create` builds, installs and runs. Provider
plugins are added after Phase 8.

- [x] `pkg/sdk`, vgo's own protocol instead of `go-plugin` (ADR-037), `plugin
      list|create|install|uninstall`, `internal/scaffold`, `docs/PLUGINS.md`
- [x] Commands, provisioners and synced folders of plugins; a project of each
      kind was built, installed and used on a VirtualBox machine (2026-12-13)
- [x] `cap` is not supported: vgo has no named capabilities (ADR-037)
- [x] Provider plugins (ADR-047): SDK, protocol 3, `internal/provider/external`,
      `plugin create --type provider`
- [x] The created project, whose machines are containers with sshd, run for real
      from Windows with Docker (2026-12-23, `TestProviderPlugin`): create, test,
      install, up, status, ssh -c, provision, halt, up, destroy, in HCL and in a
      Vagrantfile; a wrong setting and a machine removed by hand
- [ ] Never run for real: a plugin provider that takes boxes, has snapshots,
      suspend or forwarded ports (tested with a fake provider in its own process);
      a plugin provider with rsync folders; the end-to-end test on Linux or macOS
- [x] A provisioner plugin on a Docker machine (2026-12-21); a synced folder
      plugin is refused there with a clear reason, as ADR-036 says
- [ ] Never run for real: plugins with Hyper-V machines
- [x] `plugin create` without `--sdk` fetches the SDK from GitHub, builds and
      installs (tried 2026-12-19)

## Phase 11: libvirt and macOS

Depends on: 8.
Deliverables: designs first (there is no code to port), then a libvirt provider,
`darwin` hosts and guests, and a macOS virtualisation provider.
Done when: tested on real Linux and macOS hosts.

- [x] libvirt provider (ADR-050), run for real in a privileged container with
      `driver = "qemu"` and Alpine: `up`, `ssh`, `halt`, `reload`, `suspend`,
      `resume`, snapshots, rsync folders, provisioners, a private network between
      two machines, `destroy`; repeatable with `make integration-libvirt` (2026-12-23)
- [ ] **KVM, the default driver, has never started a machine** (no /dev/kvm here)
- [ ] libvirt on a normal Linux installation (systemd, polkit, AppArmor, SELinux),
      guests other than Alpine, versions older than 11.3; CI does not run the test
- [ ] libvirt, not built: `package`, forwarded ports, public networks, extra disks,
      UEFI, arm64, NFS folders (`core.NFSProvider`)
- [x] `darwin` guest, against a fake only (ADR-046)
- [ ] macOS virtualisation provider: not started, needs a Mac

## Phase 12: hardening and release

Depends on: 7 at minimum.
Deliverables: fuzzing campaign, shell completion, user documentation,
`.goreleaser.yaml`, licence files (also of every dependency) in every archive.
Done when: cross-compiled artefacts pass a smoke test on each target.

- [x] `.goreleaser.yaml`: Windows, Linux and macOS, amd64 and arm64, CGO off;
      zip on Windows, tar.gz elsewhere; `checksums.txt`; nothing published
      (2026-12-21)
- [x] Each archive has LICENSE, LICENSE.vagrant, NOTICE and `licenses/` with
      the licence of every dependency and of Go; `make licenses` fails on a
      missing licence or one off the allow list (2026-12-21)
- [x] `make release-snapshot` and `make smoke`; CI builds and checks a snapshot
      on Ubuntu (2026-12-21)
- [x] Smoke test on this computer: windows/amd64 runs, linux/amd64 runs in
      Docker; the other four checked by binary format only (2026-12-21)
- [ ] Not run on macOS or on an arm64 computer
- [x] Fuzzing: 16 targets, `make fuzz`; each ran 2 minutes; two bugs fixed,
      in `Content-Range` and in `--machine-readable` (2026-12-21)
- [x] Shell completion: `vgo autocomplete install|uninstall|script` for bash,
      zsh, fish and PowerShell, made from the command table; the bash,
      PowerShell 7 and Windows PowerShell scripts were run in those shells
      (2026-12-21)
- [x] Completion of subcommands, their options, and names of machines, boxes, pushes
      and plugins (ADR-044); bash, zsh and fish run on a terminal in Alpine
      (`TestDockerCompletion`, 2026-12-23)
- [ ] Completion: no snapshot names; bash 3.2 and macOS not run
- [x] User guide: [docs/USER.md](docs/USER.md) (2026-12-21)

## Phase 13: machine size and host check

Requested 2026-12-13. Depends on: 6. It does not need Phase 11 or 12, so it can
run right after Phase 10.
Deliverables:

- A default size for a new machine: 1 CPU and 1 GB of memory. `vgo init` offers
  it (Enter keeps it, or type other values) and writes the choice into the new
  project file, where it can be seen and changed. Flags set it without a
  question; without a terminal the default is written.
- A project or box that asks for more keeps its values. vgo never lowers them
  by itself. A project with no size keeps the size of its box, as now.
- Before `up` creates or starts a machine, compare the CPUs and memory needed by
  all machines of the run with what the computer has (CPU count, free memory).
  Disk space is already checked (ADR-028).
- If the computer does not have enough, warn with both numbers and offer:
  continue anyway; use a smaller size for this run (the project file is not
  changed); or cancel, which is the default.
- Without a terminal, stop, unless a flag says to go on.
- VirtualBox and Hyper-V (ADR-038 says what differs from this list).

Tests: host values faked (enough, too little memory, too few CPUs, several
machines, no terminal); one real check on this computer.
Done when: each choice is tested, and a machine that fits gets no question.

- [x] Code and tests; a refused machine was checked on this computer
      (2026-12-14)
- [ ] Hyper-V: only with a fake host
- [x] The questions answered at a real terminal: smaller size and cancel; "continue"
      was not tried (2026-12-23)

## Phase 14: Windows installer

Requested 2026-12-23. Depends on: 12.
Deliverables: an MSI for amd64 and arm64 from the release output, per user,
without administrator rights (ADR-043).
Done when: install, upgrade, refused downgrade and uninstall are tested, and the
computer is afterwards as it was.

- [x] `make installer`: both MSI files from the zips in `dist/`, checked by
      Windows Installer's own rules, listed in `checksums.txt` (2026-12-23)
- [x] `make smoke-installer`: reads both files and compares their contents with
      the zips; with `INSTALL=1` it also installs, upgrades, tries a downgrade and
      uninstalls, and compares `Path` (value and type), Installed Apps, the folder
      and `~/.vgo.d` with before (2026-12-23)
- [x] The amd64 file passed that on this computer, Windows 11, without
      administrator rights (2026-12-23)
- [x] winget manifests: `make winget-manifests`; the files passed
      `winget validate`, made from a snapshot served by a local test server
      (2026-12-23)
- [ ] The CI job `installer` (windows-latest) has not run yet
- [ ] arm64: built and inspected only, never installed
- [ ] Not signed: no certificate. SmartScreen and Smart App Control were not
      tried with a downloaded file
- [ ] Not tested: double-clicking the file, an upgrade while vgo runs, a failed
      upgrade that rolls back, a user without a `Path`
- [ ] WiX 5 is out of support; WiX 7 needs the owner to accept its agreement
- [ ] No release was published, so nothing was sent to winget

## Checks on 2026-12-23

On the code of Phases 6 to 14 together, on this computer (Windows 11):

- [x] Unit tests; the SSH package in Docker; format, tidy, all linters, `govulncheck`,
      `gosec`; build and vet for Linux and macOS
- [x] With real machines: VirtualBox (lifecycle, snapshots, two machines, triggers,
      Debian, package, plugins, host-only network) and Docker (all tests, a provider
      plugin, completion in bash, zsh and fish)
- [ ] The race tests, and the release and installer built from this code
- [ ] libvirt, NFS, SMB, guest container and Chef/Puppet/Salt/CFEngine tests: passed
      before the parts were put together, not repeated since

## Risks

| Risk | Effect | Response |
|---|---|---|
| Vagrant is at end of life | No upstream fixes to follow | Pin `7477627`; treat it as the specification |
| Public boxes disappear with the registry | No test or user boxes | Keep local copies; document building one |
| VirtualBox alongside Hyper-V or WSL2 on Windows may run slowly or misbehave | Unreliable integration tests | Verify at the start of Phase 5 |
| Behaviour inferred from reading is wrong | Wrong port | Confirm "(from reading)" items against real Vagrant when it matters |
| Scope is large: about 76k lines of Ruby outside tests | Stalls before useful | Phases 1 to 6 give a usable tool; later phases are optional |
