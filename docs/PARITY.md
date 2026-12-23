# Parity map

Reference: `vagrant/` at `7477627`. Nothing has been compared with a real Vagrant,
which is not installed.

- **Status:** Designed (covered by `ARCHITECTURE.md`), Planned (in the roadmap, not yet
  designed in detail), Implemented, Partially Implemented, Unsupported (vgo says so when
  asked), Excluded (not part of vgo). Phases are the steps in
  which vgo was built. What is not implemented yet is listed in
  [`notimplemented.go`](../internal/cli/notimplemented.go).
- **Priority:** P0 needed for the first working lifecycle, P1 common use, P2 less common,
  P3 niche, `-` not planned.
- **Ruby Component** paths are relative to `lib/vagrant/` or `plugins/`, except in the
  last table.

## Added by vgo (not in Vagrant, or extended)

| Ruby Component | Responsibility | Go Package | Priority | Status | Notes |
|---|---|---|---|---|---|
| `(new) doctor` | Environment checks | `internal/doctor` | P0 | Partially Implemented | Phases 1 and 2; includes the project configuration |
| `(new) install` | Install VirtualBox, Docker, Hyper-V, OpenSSH | `internal/install` | P1 | Partially Implemented | Windows only; tested with a scripted runner, no real install run |
| `(extended) log files` | `--log-file`, Vagrant line format | `internal/logging` | P0 | Implemented | Phase 1; line format not yet compared with a real Vagrant log |
| `(new) verify` | Project, state, box and file checks | `internal/verify` | P1 | Implemented | Phases 3 and 4 |
| `(extended) downloads` | Retry, resume, `download` command | `internal/download` | P0 | Implemented | Phase 4 |
| `(extended) progress` | Progress bar and step counter, can be turned off | `internal/ui` | P1 | Designed | Phases 4 and 5; ADR-025 |
| `(new) disk space check` | Warn before creating, let the user choose | `internal/box`, `internal/core` | P1 | Partially Implemented | `box add` and `update` in Phase 4; `init` and `up` in Phase 5; ADR-028 |
| `(new) machine size` | Default size and host check before `up` | `internal/hostcheck` | P1 | Partially Implemented | Phase 13; Hyper-V with a fake host only; no Docker |
| `(new) plugin create` | Scaffold a Go plugin project | `internal/scaffold` | P1 | Implemented | Phase 10; command, provisioner, synced folder and provider |
| `(new) Go plugin SDK` | Public interfaces and RPC | `pkg/sdk` | P1 | Implemented | Phase 10; all four kinds (ADR-037, ADR-047) |
| `(new) libvirt` | libvirt on Linux, driven through virsh | `internal/provider/libvirt` | P2 | Partially Implemented | ADR-050; run for real with emulated machines only, never with KVM; no `package`, forwarded ports, public networks or NFS |
| `(new) Windows installer` | MSI for Windows, per user | `tools/installer` | P2 | Implemented | Phase 14; ADR-043; not signed; arm64 never installed |

## Core (`lib/vagrant/`)

| Ruby Component | Responsibility | Go Package | Priority | Status | Notes |
|---|---|---|---|---|---|
| `environment.rb, shared_helpers.rb` | Project root object, paths, environment variables | `internal/core` | P0 | Partially Implemented | Phase 3 |
| `vagrantfile.rb, config.rb, config/loader.rb, config/version_base.rb, config/v2*` | Load, layer, merge config | `internal/config` | P0 | Partially Implemented | Phases 2 and 4 |
| `config/v1*, plugin/v1/` | Legacy v1 config and plugin API | - | - | Excluded | Only the box package template is recognised (ADR-005) |
| `machine.rb, machine_state.rb` | Machine, actions, state, SSH info | `internal/core` | P0 | Implemented | Phases 3 and 5 |
| `machine_index.rb` | Global machine index | `internal/state` | P1 | Implemented | Phase 3; own format location |
| `box.rb, box_collection.rb, box_metadata.rb` | Box store and catalog metadata | `internal/box` | P0 | Implemented | Phase 4; differences in ADR-031 |
| `registry.rb, plugin.rb, plugin/v2/{plugin,components}.rb` | Component registration | `internal/plugin` | P0 | Partially Implemented | Phase 3; ordered |
| `plugin/manager.rb, plugin/state_file.rb, plugin/v2/manager.rb` | Installed plugin management | `internal/pluginstore` | P1 | Implemented | Phase 10; Go plugins only |
| `bundler.rb, patches/` | Ruby gem resolution and workarounds | - | - | Excluded | Ruby only |
| `action.rb, action/{builder,runner,primary_runner,warden,hook}.rb` | Middleware pipeline, rollback, hooks | `internal/action` | P0 | Implemented | Phase 3 |
| `action/builtin/box_*, handle_box*` | Box add, remove, update checks | `internal/box` | P0 | Implemented | Phases 4 and 5; box_update stub dropped |
| `action/builtin/ (other)` | Confirm, halt, wait, provision, ports, disks, cloud-init | `internal/action`, `internal/provider/virtualbox` | P0 | Implemented | Phases 5 to 7; on VirtualBox |
| `action/general/` | Packaging | `internal/box`, `internal/command/packagecmd` | P2 | Implemented | Phase 7; ADR-035 |
| `batch_action.rb` | Serial and parallel machine actions | `internal/core` | P1 | Implemented | Phase 3 |
| `capability_host.rb, guest.rb, host.rb` | Guest and host detection, capabilities | `internal/guest, internal/host` | P0 | Designed | Phase 5 |
| `plugin/v2/provider.rb` | Provider contract | `internal/core` | P0 | Partially Implemented | Phase 3; providers of plugins: ADR-047 |
| `plugin/v2/trigger.rb, action/builtin/trigger.rb` | Triggers | `internal/trigger` | P2 | Partially Implemented | Phase 9; action triggers only, no `:command`, `:hook` or Ruby (ADR-039); not run against a real machine yet |
| `cli.rb, alias.rb, plugin/v2/command.rb` | Command dispatch, targeting, aliases | `internal/cli` | P0 | Partially Implemented | Dispatch and aliases done; targeting arrives in Phase 3 |
| `ui.rb` | Output, prompts, machine-readable format | `internal/ui` | P0 | Partially Implemented | No hidden-input prompts or progress lines yet |
| `errors.rb` | Error types and exit codes | `internal/apperr` | P0 | Designed | Phase 1 |
| `util/platform.rb, powershell.rb, which.rb, windows_path.rb` | OS detection, paths, PowerShell | `internal/platform` | P0 | Designed | Phase 1; which.rb not translated (ADR-011) |
| `util/subprocess.rb, safe_exec.rb, io.rb` | Running external programs | `internal/process` | P0 | Designed | Phase 1; replaced by os/exec |
| `util/ssh.rb, keypair.rb` | System ssh arguments, key generation | `internal/communicator/ssh` | P0 | Designed | Phase 5 |
| `util/file_mutex.rb, dot-lock handling` | File locks | `internal/state` | P0 | Implemented | Phase 3 |
| `util/downloader.rb, uploader.rb, file_checksum.rb` | Download, checksum, upload | `internal/download`, `internal/box` | P0 | Partially Implemented | Download and checksum in Phase 4; net/http replaces curl; upload is not started |
| `util/ (remaining)` | Small helpers | `various` | P2 | Planned | Per-file keep or drop in inventory/core.md section 18 |
| `version.rb` | Version number | `cmd/vgo` | P0 | Implemented | Set at build time |

## Providers, communicators, configuration

| Ruby Component | Responsibility | Go Package | Priority | Status | Notes |
|---|---|---|---|---|---|
| `providers/virtualbox` | VirtualBox lifecycle, network, disks, snapshots | `internal/provider/virtualbox` | P0 | Partially Implemented | Phases 5 to 7; linked clones: ADR-051; ADR-032, ADR-033, ADR-035 |
| `providers/docker` | Containers as machines | `internal/provider/docker` | P1 | Implemented | Real Docker: build, SSH, folders, static network. No Compose or host VM (ADR-036) |
| `providers/hyperv` | Hyper-V through PowerShell | `internal/provider/hyperv` | P1 | Partially Implemented | **Not passed on real Hyper-V**: a machine booted but got no IPv4 address (2026-12-21). rsync folders, no `package` (ADR-036) |
| `communicators/ssh` | Default communicator, key insertion | `internal/communicator/ssh` | P0 | Implemented | Phase 5; not supported: `ssh.config`, `verify_host_key = :always`, key passphrases |
| `communicators/none` | Always-ready stub | `internal/provider/virtualbox` | P2 | Implemented | Phase 7; refuses guest work instead of pretending (ADR-035) |
| `communicators/winrm` | Windows remoting | `internal/communicator/winrm` | P2 | Partially Implemented | Phase 9, ADR-042; **never run against real Windows**; fake endpoint only. No Kerberos |
| `communicators/winssh` | SSH to Windows guests | `internal/communicator/winssh` | P2 | Planned | Phase 9; not built (ADR-042) |
| `kernel_v2` | vm, ssh, vagrant, push, trigger config | `internal/config` | P0 | Partially Implemented | vm, ssh, vagrant in Phase 2; push, trigger, winrm and rdp in Phase 9 (ADR-039, ADR-041, ADR-042) |
| `kernel_v1` | Legacy config | - | - | Excluded | v2 semantics only |

## Commands

| Ruby Component | Responsibility | Go Package | Priority | Status | Notes |
|---|---|---|---|---|---|
| `commands/help` | Command help | `internal/cli` | P0 | Implemented | Phase 1 |
| `commands/list-commands` | List all commands | `internal/cli` | P0 | Implemented | Phase 1 |
| `commands/version` | Version | `internal/cli` | P0 | Implemented | Phase 1; no update check |
| `commands/box` | Manage boxes | `internal/command/box` | P0 | Implemented | Phases 4 and 5 |
| `commands/init` | Create a config file | `internal/command/init` | P0 | Implemented | Phase 5; writes HCL |
| `commands/validate` | Validate config | `internal/command/validate` | P0 | Implemented | Phase 2; not compared with real Vagrant |
| `commands/up` | Create and start | `internal/command/up` | P0 | Implemented | Phases 5 and 6; `--install-provider` is not supported |
| `commands/status` | Machine status | `internal/command/status` | P0 | Implemented | Phase 5 |
| `commands/ssh` | Interactive SSH | `internal/command/ssh` | P0 | Implemented | Phase 5; runs the system `ssh` |
| `commands/ssh_config` | OpenSSH config output | `internal/command/sshconfig` | P0 | Implemented | Phase 5 |
| `commands/halt` | Stop | `internal/command/halt` | P0 | Implemented | Phase 5 |
| `commands/destroy` | Delete | `internal/command/destroy` | P0 | Implemented | Phase 5 |
| `commands/provider` | Show provider | `internal/command/provider` | P2 | Partially Implemented | Phase 5; `--install` is not supported |
| `commands/provision` | Run provisioners | `internal/command/provision` | P1 | Implemented | Phase 6 |
| `commands/upload` | Upload files | `internal/command/upload` | P1 | Implemented | Phase 6; no `--temporary` or `--compress` for Windows guests |
| `commands/reload` | Restart with new config | `internal/command/reload` | P1 | Implemented | Phase 7 |
| `commands/suspend` | Save state | `internal/command/suspend` | P1 | Implemented | Phase 7 |
| `commands/resume` | Restore state | `internal/command/resume` | P1 | Implemented | Phase 7 |
| `commands/snapshot` | Snapshots | `internal/command/snapshot` | P1 | Implemented | Phase 7 |
| `commands/package` | Make a box | `internal/command/packagecmd` | P2 | Implemented | Phase 7; VirtualBox only |
| `commands/port` | Forwarded ports | `internal/command/port` | P2 | Implemented | Phase 7 |
| `commands/global-status` | All machines | `internal/command/globalstatus` | P1 | Implemented | Phase 7 |
| `commands/powershell` | PowerShell remoting | `internal/command/powershell` | P3 | Partially Implemented | Phase 9; starts the host's PowerShell; **never run against real Windows** |
| `commands/push` | Deploy code | `internal/command/push` | P3 | Implemented | Phase 9; see ADR-041 |
| `commands/rdp` | Remote desktop | `internal/command/rdp` | P3 | Partially Implemented | Phase 9; Windows hosts only; **never run against real Windows** |
| `commands/winrm` | Run over WinRM | `internal/command/winrm` | P3 | Partially Implemented | Phase 9; **never run against real Windows** |
| `commands/winrm_config` | WinRM config output | `internal/command/winrm` | P3 | Partially Implemented | Phase 9; a password other than "vagrant" is masked; **never run against real Windows** |
| `commands/cap` | Run a capability (debug) | - | - | Excluded | No named capabilities to run (ADR-037) |
| `commands/plugin` | Manage plugins | `internal/command/plugin` | P1 | Partially Implemented | list, create, install, uninstall; no update, repair, expunge or license; Go plugins only |
| `commands/autocomplete` | Install shell completion | `internal/command/autocomplete` | P3 | Implemented | Phase 12; `install` with `-b`/`-z` as in Vagrant, plus `--fish`, `--powershell`, `uninstall` and `script`; the scripts ask `vgo autocomplete complete` (ADR-044) |
| `commands/cloud` | Hosted service | `internal/cli` | - | Unsupported | Stub that says so (ADR-007) |
| `commands/login` | Alias of cloud auth login | `internal/cli` | - | Unsupported | Stub that says so (ADR-007) |
| `providers/docker (commands)` | docker-exec, docker-logs, docker-run | `internal/command/docker{exec,logs,run}` | P2 | Implemented | The terminal follows the size of the window |
| `synced_folders/rsync (commands)` | rsync, rsync-auto | `internal/command/rsync` | P2 | Partially Implemented | Phase 6; run against a real rsync from a Linux host; no `--no-poll` |

## Guests

| Ruby Component | Responsibility | Go Package | Priority | Status | Notes |
|---|---|---|---|---|---|
| `guests/alma` | Guest detection and capabilities | `internal/guest` | P1 | Partially Implemented | Phase 6; detection, hostname, keys, rsync and a static address run in a container; folders against a fake guest only |
| `guests/alpine` | Guest detection and capabilities | `internal/guest` | P0 | Partially Implemented | Phases 5 and 6; tested on a real VM and in a container |
| `guests/alt` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; detection, hostname, keys and rsync run in a container; networks and folders against a fake guest only |
| `guests/amazon` | Guest detection and capabilities | `internal/guest` | P1 | Partially Implemented | Phase 6; detection, hostname, keys and rsync run in a container; networks and folders against a fake guest only |
| `guests/arch` | Guest detection and capabilities | `internal/guest` | P1 | Partially Implemented | Phase 6; detection, hostname, keys, rsync and a static address run in a container; folders against a fake guest only |
| `guests/atomic` | Guest detection and capabilities | `internal/guest` | P3 | Unsupported | ADR-046: Project Atomic ended; refused with that reason |
| `guests/bsd` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; keys and halt for a BSD without a guest of its own; fake guest only |
| `guests/centos` | Guest detection and capabilities | `internal/guest` | P1 | Partially Implemented | Phase 6; detection, hostname, keys and rsync run in a container; networks and folders against a fake guest only |
| `guests/coreos` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; also Flatcar; tested against a fake guest only; no Docker daemon or cloud-init options |
| `guests/darwin` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 11; tested against a fake guest only; no NFS, SMB or VMware folders |
| `guests/debian` | Guest detection and capabilities | `internal/guest` | P1 | Partially Implemented | Phase 6; detection, hostname, keys and rsync run in a container; networks and folders against a fake guest only |
| `guests/dragonflybsd` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; tested against a fake guest only; no NFS |
| `guests/elementary` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; detection, hostname, keys and rsync run in a container; networks and folders against a fake guest only |
| `guests/esxi` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; tested against a fake guest only |
| `guests/fedora` | Guest detection and capabilities | `internal/guest` | P1 | Partially Implemented | Phase 6; detection, hostname, keys and rsync run in a container; networks and folders against a fake guest only |
| `guests/freebsd` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; tested on a real FreeBSD 14 VM; no NFS |
| `guests/funtoo` | Guest detection and capabilities | `internal/guest` | P3 | Unsupported | ADR-046: Funtoo ended; refused with that reason, detected as `linux` |
| `guests/gentoo` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; detection, hostname, keys and a static address run in a container; folders against a fake guest only |
| `guests/haiku` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; tested against a fake guest only |
| `guests/kali` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; detection, hostname, keys and rsync run in a container; networks and folders against a fake guest only |
| `guests/linux` | Guest detection and capabilities | `internal/guest` | P0 | Partially Implemented | Phases 5 and 6; no network setup |
| `guests/mint` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; tested against a fake guest only |
| `guests/netbsd` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; tested against a fake guest only; no NFS |
| `guests/nixos` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; tested against a fake guest only |
| `guests/omnios` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; tested against a fake guest only; no NFS; `config.solaris`, `config.solaris11`, `config.smartos` are errors |
| `guests/openbsd` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; tested against a fake guest only; no NFS |
| `guests/openwrt` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; detection, hostname, keys and rsync run in a container; no networks or VirtualBox folders, as in Vagrant |
| `guests/photon` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; detection, hostname and keys run in a container; networks and folders against a fake guest only |
| `guests/pld` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; tested against a fake guest only |
| `guests/redhat` | Guest detection and capabilities | `internal/guest` | P1 | Partially Implemented | Phase 6; detection, hostname, keys and rsync run in a container; networks and folders against a fake guest only |
| `guests/rocky` | Guest detection and capabilities | `internal/guest` | P1 | Partially Implemented | Phase 6; detection, hostname, keys and rsync run in a container; networks and folders against a fake guest only |
| `guests/slackware` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; detection, hostname, keys and a static address run in a container; folders against a fake guest only |
| `guests/smartos` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; tested against a fake guest only; no NFS; `config.solaris`, `config.solaris11`, `config.smartos` are errors |
| `guests/solaris` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; tested against a fake guest only; no NFS; `config.solaris`, `config.solaris11`, `config.smartos` are errors |
| `guests/solaris11` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; tested against a fake guest only; no NFS; `config.solaris`, `config.solaris11`, `config.smartos` are errors |
| `guests/suse` | Guest detection and capabilities | `internal/guest` | P1 | Partially Implemented | Phase 6; detection, hostname, keys and rsync run in a container; networks and folders against a fake guest only |
| `guests/tinycore` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; detection, hostname, keys and a static address run in a container; folders against a fake guest only |
| `guests/trisquel` | Guest detection and capabilities | `internal/guest` | P3 | Partially Implemented | Phase 6; tested against a fake guest only |
| `guests/ubuntu` | Guest detection and capabilities | `internal/guest` | P1 | Partially Implemented | Phase 6; detection, hostname, keys and rsync run in a container; networks and folders against a fake guest only |
| `guests/windows` | Guest detection and capabilities | `internal/guest` | P2 | Partially Implemented | Phase 9; halt, hostname, restart, shared folders; no networks, rsync, keys or SMB; **never run against real Windows** |

## Hosts

| Ruby Component | Responsibility | Go Package | Priority | Status | Notes |
|---|---|---|---|---|---|
| `hosts/windows` | Host detection and capabilities | `internal/keys` | P0 | Partially Implemented | Key file permissions and SMB shares; the shares never made with administrator rights; no host package |
| `hosts/linux` | Host detection and capabilities | `internal/keys` | P0 | Partially Implemented | Key file permissions and NFS exports; no host package |
| `hosts/null` | Host detection and capabilities | `internal/host` | P0 | Planned | Phase 6 |
| `hosts/alt` | Host detection and capabilities | `internal/host` | P3 | Planned | Phase 6 |
| `hosts/arch` | Host detection and capabilities | `internal/host` | P2 | Planned | Phase 6 |
| `hosts/gentoo` | Host detection and capabilities | `internal/host` | P3 | Planned | Phase 6 |
| `hosts/redhat` | Host detection and capabilities | `internal/host` | P2 | Planned | Phase 6 |
| `hosts/slackware` | Host detection and capabilities | `internal/host` | P3 | Planned | Phase 6 |
| `hosts/suse` | Host detection and capabilities | `internal/host` | P2 | Planned | Phase 6 |
| `hosts/void` | Host detection and capabilities | `internal/host` | P3 | Planned | Phase 6 |
| `hosts/darwin` | Host detection and capabilities | `internal/host` | P2 | Planned | Phase 11 |
| `hosts/bsd` | Host detection and capabilities | `internal/host` | P3 | Planned | Phase 11 |
| `hosts/freebsd` | Host detection and capabilities | - | - | Excluded | No FreeBSD host planned |

## Provisioners, pushes, synced folders

| Ruby Component | Responsibility | Go Package | Priority | Status | Notes |
|---|---|---|---|---|---|
| `provisioners/shell` | Run scripts | `internal/provision` | P0 | Partially Implemented | Phase 6; PowerShell and batch in Windows guests since Phase 9, **never run against real Windows**; no `ftp` URLs or interactive elevation |
| `provisioners/file` | Upload files | `internal/provision` | P0 | Implemented | Phase 6 |
| `provisioners/ansible` | Ansible host and guest mode | `internal/provision` | P2 | Partially Implemented | Phase 9, ADR-040; `ansible_local` run on an Alpine VirtualBox machine; `ansible` run with ansible-core 2.19 from a Linux host (`raw`, `copy`, `become`), Galaxy and vault not; pip and other installs only against fakes; no WinRM |
| `provisioners/chef` | Chef | `internal/provision` | P3 | Partially Implemented | Phase 9, ADR-045; all four types run in Debian with Cinc 19 (`chef_client` against `cinc-zero`); Chef's own packages never installed (no licence); no `delete_node` or `delete_client`; no WinRM |
| `provisioners/puppet` | Puppet | `internal/provision` | P3 | Partially Implemented | Phase 9, ADR-045; both types run in Debian with Puppet 7, `puppet_server` against a real server; no WinRM |
| `provisioners/salt` | Salt | `internal/provision` | P3 | Partially Implemented | Phase 9, ADR-045; masterless, and a master with a minion, run in Debian with Salt 3008; no `run_overstate`; no WinRM |
| `provisioners/cfengine` | CFEngine | `internal/provision` | P3 | Partially Implemented | Phase 9, ADR-045; a single run and a policy hub run in Debian with CFEngine 3.29; a client of another hub never run |
| `provisioners/container` | Shared container logic | `internal/provision` | P2 | Implemented | Phase 9; no `post_install_provision`; the type `container` itself does nothing in Vagrant and is refused |
| `provisioners/docker` | Docker in the guest | `internal/provision` | P2 | Partially Implemented | Phase 9; run on an Alpine VirtualBox machine with Docker installed by a shell provisioner; the installs only against a fake |
| `provisioners/podman` | Podman in the guest | `internal/provision` | P3 | Partially Implemented | Phase 9; only against a fake; no Kubic repository |
| `pushes/local-exec` | Run a local command | `internal/push/localexec` | P3 | Implemented | Phase 9; on Windows needs `sh` for shell scripts |
| `pushes/ftp` | FTP and SFTP upload | `internal/push/ftp` | P3 | Partially Implemented | Phase 9; passive FTP only; SFTP host keys from known_hosts, no agent |
| `pushes/heroku` | Git push to Heroku | `internal/push/heroku` | P3 | Implemented | Phase 9; not run against Heroku |
| `pushes/atlas` | Deprecated upload | - | - | Excluded | The service is shut down; `vgo push` refuses it |
| `pushes/noop` | Test stub | - | - | Excluded | Test only |
| `synced_folders/rsync` | One-way sync | `internal/syncedfolder` | P1 | Implemented | Run against a real rsync 3.5 from a Linux host to an Alpine machine (2026-12-23); not from Windows or macOS |
| `synced_folders/nfs` | NFS | `internal/syncedfolder` | P2 | Implemented | ADR-048; Linux tested for real, macOS with fakes only; VirtualBox provider only |
| `synced_folders/smb` | SMB | `internal/syncedfolder` | P2 | Partially Implemented | ADR-048; mounting tested for real against Samba; making the shares never run on Windows or macOS |
| `synced_folders/unix_mount_helpers.rb` | Shared mount helpers | `internal/guest` | P2 | Implemented | Phase 6 |
| `providers/virtualbox/synced_folder.rb` | VirtualBox shared folders | `internal/provider/virtualbox` | P1 | Partially Implemented | Phase 6; no automount |

## Other repository areas

| Ruby Component | Responsibility | Go Package | Priority | Status | Notes |
|---|---|---|---|---|---|
| `templates/guests, templates/networking` | Guest network config | `internal/guest` | P1 | Partially Implemented | Phase 6; all guests above, rewritten as text/template; no NFS for BSD and no `etc_fstab` |
| `templates/nfs` | NFS export lines | `internal/syncedfolder` | P2 | Implemented | Export lines for Linux and macOS (`exports.go`); no BSD hosts |
| `templates/commands` | init and config output | `internal/command` | P0 | Designed | init rewritten for HCL |
| `templates/provisioners` | Chef config files | `internal/provision` | P3 | Implemented | Phase 9; written new in Go (ADR-045) |
| `templates/locales` | User messages (English) | `internal/apperr` | P0 | Designed | Ported per feature |
| `templates/license` | BUSL licence text | - | - | Excluded | Never copy (ADR-011) |
| `templates/rgloader.rb, ext/` | Ruby loader and C extension | - | - | Excluded | Ruby only |
| `keys/` | Public insecure keypairs | `internal/keys` | P0 | Implemented | Phase 5; bundled unchanged with attribution |
| `contrib/` | Completion, sudoers, editor files | `internal/command/autocomplete` | P3 | Partially Implemented | Completion scripts are made from the command table (`vgo autocomplete script`), not copied; they also complete subcommands and the names of machines, pushes, boxes, plugins, providers and VirtualBox snapshots. Sudoers rules in 6; editor files not ported |
| `docs/` | Website documentation | - | - | Excluded | Behaviour reference only |
| `test/` | Ruby tests | - | - | Excluded | Behaviour specification; Go tests written fresh |
| `.ci/, tasks/, scripts/, .github/` | HashiCorp build and CI | - | - | Excluded | vgo has its own CI |
| `bin/vagrant` | Entry point | `cmd/vgo` | P0 | Designed | Phase 1; flag behaviour ported |
