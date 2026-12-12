# Plugin inventory (Vagrant `plugins/`)

Source: the reference checkout, revision `747762783149cb6fe3bd6480970b5b1e660be5e5`
(version 2.4.10.dev). Paths are relative to that checkout. Facts were read from the
source; anything not verified says "unknown". The "vgo phase" values are proposals.

Phases: 5 VirtualBox and SSH; 6 networking, synced folders, shell/file
provisioners, guest capabilities; 7 further lifecycle; 8 Docker and Hyper-V;
9 WinRM, triggers, push, other provisioners; 11 libvirt and macOS.

**libvirt:** there is no libvirt provider in this repository. `plugins/providers/`
holds only `virtualbox`, `hyperv` and `docker`. Phase 11 libvirt work has nothing
to port from here; it needs its own design.

## 1. Cross-cutting model

### 1.1 Registration and extension points

Each directory has a `plugin.rb` that subclasses `Vagrant.plugin("2")` (kernel_v1
also registers through this API) and declares components with lazy blocks. The
class methods are in `lib/vagrant/plugin/v2/plugin.rb`:

| Method | Notes |
|---|---|
| `provider(name, priority: 5, ...)` | Options seen: `box_optional`, `parallel`, `defaultable` |
| `provider_capability(provider, cap)` | Optional provider features |
| `communicator(name)` | |
| `config(name, scope)` | scope is `:provider`, `:provisioner`, `:push` or none (top level) |
| `guest(name, parent)`, `guest_capability(guest, cap)` | |
| `host(name, parent)`, `host_capability(host, cap)` | |
| `provisioner(name)` | |
| `push(name, options)` | |
| `synced_folder(name, priority=10)`, `synced_folder_capability(name, cap)` | |
| `command(name, primary:)` | |
| `action_hook(name, hook_name)` | prepend/append/before/after on middleware |

A plugin may register guest capabilities for guests it does not own (every
provisioner with installers does this). A Go registry must therefore key
capabilities by (guest name, capability), independent of the package that defines
them.

### 1.2 Guest and host autodetection and capability lookup

`lib/vagrant/capability_host.rb`: implementations are tried in order of parent
chain depth (most specific first); the first whose `detect?` is true wins. A
capability is looked up on the detected entry and then up its parent chain.

### 1.3 Action middleware is two-phase

Provider actions are middleware stacks (`lib/vagrant/action/builder.rb`,
`warden.rb`). Each step may do work before and after calling the next step. Work
done after the call runs in **reverse** list order. A flat list of sequential
steps will give the wrong order. Also:

- `Call` runs a sub-action, then lets the block build the branch; the rest of the
  outer chain is appended to that branch (`action/builtin/call.rb`).
- `b.use some_builder` flattens that builder into the current stack.
- On error, `recover` is called on entered steps in reverse. VirtualBox
  `action/import.rb` destroys the VM in `recover` when `destroy_on_error` is set
  and the error is not a `VagrantError`.

## 2. Providers

| Directory | Responsibility | Registration | Core dependencies | External requirements | Phase |
|---|---|---|---|---|---|
| `virtualbox` | VM lifecycle, network, disks, snapshots, packaging, shared folders | provider `:virtualbox` priority 6; config; synced folder `virtualbox` | Action builtins, Subprocess, Which, Retryable, Busy, NetworkIP, Platform, MachineState | `VBoxManage`; `locale` (optional, non-Windows locale choice) | 5 |
| `hyperv` | Same for Hyper-V, through PowerShell | provider `:hyperv` priority 4; config | Action builtins, `Util::PowerShell`, Platform | Windows or WSL, administrator or Hyper-V Administrators, PowerShell, Hyper-V module | 8 |
| `docker` | Containers as machines; optional Linux host VM; image build; compose | provider `:docker` (`box_optional`, `parallel`, not defaultable); communicator `docker_hostvm`; synced folder `docker`; commands `docker-exec`, `docker-logs`, `docker-run` | Action builtins, Subprocess, SafeExec, Which, Environment (second env for the host VM), ShellQuote | `docker`, `docker-compose` (compose mode), `ip` for host networking | 8 |

### 2.1 VirtualBox

**Supported versions** (`driver/meta.rb`): 4.0, 4.1, 4.2, 4.3, 5.0, 5.1, 5.2,
6.0, 6.1, 7.0, 7.1, 7.2, matched by version string prefix. 4.2.14 is rejected as
broken. Other versions raise `VirtualBoxInvalidVersion`.

Driver inheritance: 4.x and 5.0 each derive from `driver/base.rb`; 5.1, 5.2 and
6.0 derive from 5.0; then 6.1 < 6.0, 7.0 < 6.1, 7.1 < 7.0, 7.2 < 7.1. vgo can
express this as one 5.0-level driver plus small overrides (dropping older
versions is a decision for vgo, not made by the source).

**Provider capabilities:** `forwarded_ports`, `nic_mac_addresses`,
`public_address`, `configure_disks`, `cleanup_disks`, `validate_disk_ext`,
`default_disk_exts`, `set_default_disk_ext`, `snapshot_list`.
**Synced folder capabilities:** `mount_options`, `mount_type`, `mount_name`.

**VBoxManage discovery** (`driver/base.rb`): on Windows, PATH, then
`VBOX_INSTALL_PATH` / `VBOX_MSI_INSTALL_PATH` (may be a `;` list), then Program
Files locations. WSL has its own lookup and requires Windows access to be
enabled. Some calls retry up to 3 times. A zero exit with
`VBoxManage...: error:` on stderr is treated as failure.

**VBoxManage subcommands used:** `--version`; `list vms|hdds|bridgedifs|hostonlyifs|hostonlynets|dhcpservers|systemproperties`;
`showvminfo` (mostly `--machinereadable`); `showmediuminfo`; `import` (`-n` dry
run, then real); `export`; `clonevm`; `snapshot take|list|restore|delete`;
`modifyvm`; `startvm --type gui|headless`; `controlvm poweroff|resume|savestate`;
`discardstate`; `unregistervm --delete`; `createmedium`; `clonemedium`;
`closemedium`; `modifymedium`; `storageattach`; `sharedfolder add|remove`;
`setextradata` (symlink creation in shared folders); `guestproperty get`;
`hostonlyif create|ipconfig|remove`; `hostonlynet add|remove`;
`dhcpserver add|remove`.

**Networking notes:** VirtualBox 7.0+ on macOS uses `hostonlynet` instead of
`hostonlyif`. Host-only addresses are validated against
`/etc/vbox/networks.conf` (default 192.168.56.0/21) from 6.1.28, except on
Windows and on macOS with 7.0+.

#### Action sequences (`action.rb`)

Every top-level action below starts with `CheckVirtualbox` (driver `verify!`).
"[post]" marks work that runs after the later steps return.

**up**
1. If not created: `HandleBox` (add or download the box).
2. `ConfigValidate`.
3. If not created: `CheckAccessible`, `Customize "pre-import"`, `ImportMaster`
   (linked clone only), `PrepareClone`, `PrepareCloneSnapshot`, `Import`,
   `DiscardState`, `MatchMACAddress`.
4. `start`.

**start**: `ConfigValidate`, `BoxCheckOutdated`, then by state: running ->
`provision`; saved -> `resume`; paused -> `Resume` step only; otherwise `boot`.

**boot**, in list order: `CheckAccessible`, `CleanMachineFolder`, `SetName`,
`ClearForwardedPorts`, `Provision` (configure; run is [post]), `EnvSet
port_collision_repair: true`, `PrepareForwardedPortCollisionParams`,
`HandleForwardedPortCollisions`, `PrepareNFSValidIds`, `SyncedFolderCleanup`,
`SyncedFolders` (prepare; enable is [post]), `PrepareNFSSettings` (all [post]),
`SetDefaultNICType`, `ClearNetworkInterfaces`, `Network` (adapters; guest
configuration is [post]), `NetworkFixIPv6` ([post]), `ForwardPorts`,
`SetHostname` ([post]), `SaneDefaults`, `CloudInitSetup`, `CleanupDisks`, `Disk`,
`Customize "pre-boot"`, `Boot` (`startvm`), `Customize "post-boot"`,
`WaitForCommunicator [starting, running, paused]`, `CloudInitWait`, `Customize
"post-comm"`, `CheckGuestAdditions`.

**Effective order after `CheckGuestAdditions`:** set hostname -> fix IPv6
host-only routes -> configure guest networks -> compute NFS IPs -> enable
(mount) synced folders -> run provisioners.

**halt**: if not created, message only. Else `CheckAccessible`, `DiscardState`
(saved state only: `discardstate`), if paused `Resume`, then `GracefulHalt`
(guest capability `halt`, wait up to `vm.graceful_halt_timeout`, default 60 s,
for `poweroff`; skipped when forced or not running), and if that did not reach
`poweroff`, `ForcedHalt` (`controlvm poweroff` when running or gurumeditation).

**destroy**: if not created, message only. Else `DestroyConfirm`; if declined,
message only. If confirmed: `ConfigValidate`, `ProvisionerCleanup :before`,
`CheckAccessible`, `EnvSet force_halt`, `halt`, `Destroy` (`unregistervm
--delete`, clear machine id), `CleanMachineFolder`,
`DestroyUnusedNetworkInterfaces` (if configured), `PrepareNFSValidIds`,
`SyncedFolderCleanup`. `vagrant destroy` forces power-off unless `--graceful`.

**reload**: if not created, message only. Else `ConfigValidate`, `halt`, `start`.

**suspend**: if not created, message only. Else `CheckAccessible`, `Suspend`
(`controlvm savestate`, only when running).

**resume**: if not created, message only. Else `CheckAccessible`, `EnvSet
port_collision_repair: false`, `PrepareForwardedPortCollisionParams`,
`HandleForwardedPortCollisions`, `Resume` (paused: `controlvm resume`; saved:
runs the `Boot` step, i.e. `startvm`), `Provision` ([post]),
`WaitForCommunicator [restoring, running]`, then provisioners.

**Other actions:** `provision` (ConfigValidate, running check, CheckAccessible,
Provision); `package` (PackageSetupFolders, PackageSetupFiles, CheckAccessible,
halt, ClearForwardedPorts, PrepareNFSValidIds, SyncedFolderCleanup, Package,
Export, PackageVagrantfile); `snapshot_save|delete|restore` (restore forces
halt, restores, then optionally deletes and starts); `ssh`, `ssh_run`;
`sync_folders`.

### 2.2 Docker

- **Where Docker runs** (`config.rb`): `force_host_vm` defaults to true only when
  the host is not Linux, macOS or Windows. The default host VM is
  `hostmachine/Vagrantfile` (box `hashicorp/boot2docker`).
- **up**: HandleBox if not created, ConfigValidate, HostMachine, (if not created:
  HandleBox, DestroyBuildImage), start.
- **start**: if running and not `run_command`, provision and stop. Then
  InitState (new) or disable host VM folder sync (existing); HostMachineBuildDir,
  HostMachineSyncFolders, PrepareNFSValidIds, SyncedFolderCleanup, SyncedFolders,
  PrepareNFSSettings, PrepareNetworks, Login, Build; then either (new)
  HostMachinePortWarning/Checker, ForwardedPorts, collision handling, Pull,
  Create, WaitForRunning, or (existing) CompareSyncedFolders; then
  ConnectNetworks, Start, WaitForRunning, WaitForCommunicator only if `has_ssh`.
- **halt** (Stop), **reload** (halt; for built images destroy and recreate),
  **destroy** (halt forced, Destroy, DestroyNetwork, DestroyBuildImage).
- **suspend** and **package** raise "not supported".
- **Capabilities:** `public_address`, `proxy_machine`, `has_communicator`.
- **Docker commands:** `--version`, `build`, `pull`, `ps`, `images`, `inspect`,
  `start`, `stop`, `rm`, `rmi`, `network create|connect|disconnect|inspect|ls|rm|prune`,
  `exec`, `logs`, `run`; compose mode runs `docker-compose -f ...`.
- **Trap:** the source looks for the `docker-compose` binary, not the
  `docker compose` subcommand.

### 2.3 Hyper-V

- **up**: CheckEnabled, CheckAccess, HandleBox, ConfigValidate, Import (if not
  created), start.
- **start**: running -> provision; paused -> resume; otherwise (if not saved:
  Provision, Configure, SetName, NetSetVLan, NetSetMac) then CloudInitSetup,
  CleanupDisks, Disk, SyncedFolderCleanup, StartInstance, WaitForIPAddress,
  WaitForCommunicator, CloudInitWait, SyncedFolders, SetHostname.
- **halt**: GracefulHalt to `:off`, else StopInstance. **destroy**: confirm,
  ProvisionerCleanup, StopInstance, DeleteVM, SyncedFolderCleanup. **reload**:
  halt, start. **suspend/resume**: SuspendVM / ResumeVM, wait for IP and
  communicator. **snapshot**, **package** also implemented.
- SSH info comes from the guest IP reported by Hyper-V; no port forwarding.
- **Capabilities:** `public_address`, `snapshot_list`, `configure_disks`,
  `cleanup_disks`, `validate_disk_ext`, `default_disk_exts`,
  `set_default_disk_ext`.
- **PowerShell** (`scripts/`): add_dvd, attach_disk_drive, check_hyperv,
  check_hyperv_access, clone_vhd, configure_vm, create_snapshot,
  delete_snapshot, delete_vm, dismount_vhd, export_vm, file_sync,
  get_network_config, get_network_mac, get_scsi_controller, get_switches,
  get_vhd, get_vm_status, has_vmcx_support, import_vm, list_hdds,
  list_snapshots, new_vhd, remove_disk_drive, remove_dvd, resize_disk_drive,
  restore_snapshot, resume_vm, set_enhanced_session_transport_type, set_name,
  set_network_mac, set_network_vlan, set_vm_integration_services, start_vm,
  stop_vm, suspend_vm (all `.ps1`), plus `utils/VagrantVM` and
  `utils/VagrantMessages` modules. vgo can embed these unchanged (MIT) and keep
  the same JSON message protocol.

## 3. Communicators

A communicator implements `match?`, `wait_for_ready`, `ready?`, `execute`,
`sudo`, `test`, `upload`, `download`, `reset!`. `config.vm.communicator` selects
it.

| Directory | Responsibility | Transport | Requirements | Phase |
|---|---|---|---|---|
| `ssh` | Default | Ruby `net-ssh`, `net-scp` (no `ssh` binary) | guest sshd, shell, `scp`; `sudo` for privileged work | 5 |
| `winssh` | SSH to Windows guests; subclass of `ssh` | `net-ssh`, `net-sftp` | guest OpenSSH and PowerShell or cmd | 9 |
| `winrm` | WinRM to Windows guests | gems `winrm`, `winrm-elevated`, `winrm-fs` | guest WinRM; a Go WinRM library (choice unknown) | 9 |
| `none` | Stub: always ready, every command succeeds | none | none | 7 |

Separate from the communicator, `vagrant ssh` executes the system `ssh` binary
(`lib/vagrant/util/ssh.rb`; PuTTY `plink` is rejected). It adds
`StrictHostKeyChecking=no` and `UserKnownHostsFile=/dev/null` when host
verification is off, and `+ssh-rsa` for accepted key and host key algorithms
unless `disable_deprecated_algorithms` is set.

### 3.1 SSH connection info, readiness and retries

- **ssh_info** (`lib/vagrant/machine.rb`): provider host/port, overridden by
  `config.ssh`. A file `private_key` in the machine data dir replaces the key
  list unless `config.ssh.private_key_path` is set. Default keys are the insecure
  keys copied to `~/.vagrant.d`. Key file permissions are checked.
- **Defaults** (`kernel_v2/config/ssh*.rb`): username `vagrant`, guest port 22,
  `connect_timeout` 15 s, `connect_retries` 5, `connect_retry_delay` 2 s,
  `insert_key` true, `key_type` `:auto`, `keys_only` true, `verify_host_key`
  `:never`, `shell` `bash -l`, `sudo_command` `sudo -E -H %c`, `keep_alive` true,
  `pty` false, `vm.boot_timeout` 300 s.
- **WaitForCommunicator**: one thread runs `wait_for_ready(boot_timeout)` while
  another polls the provider state every second and fails with `VMBootBadState`
  if it leaves the allowed list.
- **wait_for_ready**: polls `ssh_info` every 0.5 s until non-nil, then loops
  `connect(retries: 1)` + `ready?`. Connection errors print "Warning: ...
  Retrying..." (same message at most every 10 s). Key type, key owner or
  permission, invalid shell and key-insert errors are fatal. There is **no sleep
  in the connect loop** (the source is so); vgo should add a short backoff.
- **connect**: reuses a live connection (5 s probe). Otherwise retries
  `connect_retries` times with `connect_retry_delay` on EACCES, EADDRINUSE,
  ECONNABORTED, ECONNREFUSED, ECONNRESET, ENETUNREACH, EHOSTUNREACH, EPIPE,
  disconnect and timeout, with a 60 s cap per attempt. Auth methods: none,
  hostbased, publickey, password. User known hosts are ignored.
- **ready?**: connects, runs an empty command through the configured shell
  (non-zero exit is `SSHInvalidShell`), then does key insertion once.

### 3.2 Insecure key replacement

1. Runs only when `config.ssh.insert_key` is true.
2. Insert if a password is set and there are no key paths, or any configured key
   file equals one of `keys/vagrant.key.*` (content comparison).
3. The guest must have both `insert_public_key` and `remove_public_key`
   capabilities, else `SSHInsertKeyUnsupported`.
4. Choose key type. `:auto` reads `sudo sshd -T | grep key` in the guest
   (`pubkeyacceptedalgorithms`, `pubkeyacceptedkeytypes`, `hostkeyalgorithms`),
   falling back to the server's host key algorithm list, and finally RSA.
   Preference: ed25519, ecdsa256, ecdsa521, ecdsa384, rsa.
5. Generate the pair; `insert_public_key` (append to `~/.ssh/authorized_keys`).
6. Write the private key to the machine data dir `private_key`; run host
   capability `set_ssh_key_permissions` if present.
7. `remove_public_key` with the content of `keys/vagrant.pub` (both public keys).
8. Close the connection and check readiness again with the new key.

### 3.3 Command execution protocol

The command is written to the stdin of the shell channel. Output before a fixed
marker string (`CMD_GARBAGE_MARKER`, printed on stdout and stderr) is discarded,
ANSI escapes are stripped, and `TERM=vt100` is exported. With agent forwarding
and sudo, `SSH_AUTH_SOCK` is re-exported. A dropped connection while waiting is
treated as exit 0 (assumed reboot). PTY mode uses delimiters. Uploads use SCP.

### 3.4 WinRM and WinSSH settings

WinRM: user and password `vagrant`, transport `negotiate`, port 5985 (5986 for
`ssl`), `max_tries` 20, `retry_delay` 2 s, `timeout` 1800 s,
`execution_time_limit` `PT2H`. WinSSH: shell `powershell`, sudo command `%c`,
`upload_directory` `C:/Windows/Temp`.

## 4. Guests

Every directory has `plugin.rb`, `guest.rb` (detection) and `cap/`. "Capabilities"
lists what the guest directory itself registers; inherited ones come from the
parent. Phase for `linux` is 5 because SSH key insertion and halt depend on it.
Other non-Windows, non-macOS guests are phase 6; vgo may stage them by
popularity.

In the table, `-` means none.

| Directory | Parent | Detection (in guest) | Capabilities | Phase |
|---|---|---|---|---|
| `alma` | redhat | os-release / lsb_release / issue: `almalinux` | flavor | 6 |
| `alpine` | linux | `/etc/alpine-release` | configure_networks, halt, change_host_name, nfs_client_install, rsync_installed, rsync_install, smb_install | 6 |
| `alt` | redhat | `/etc/altlinux-release` | change_host_name, configure_networks, flavor, network_scripts_dir, rsync_install | 6 |
| `amazon` | redhat | os-release "Amazon Linux" | flavor, configure_networks | 6 |
| `arch` | linux | `/etc/arch-release` | change_host_name, configure_networks, nfs_client_install, nfs_client_installed, nfs_pre, rsync_install, smb_install | 6 |
| `atomic` | fedora | `ostree=...atomic` in `/proc/cmdline` | change_host_name, docker_daemon_running | 6 |
| `bsd` | - | `uname -s` contains BSD | create_tmp_path, decompress_tgz, decompress_zip, halt, insert_public_key, mount_nfs_folder, mount_virtualbox_shared_folder, remove_public_key | 6 |
| `centos` | redhat | `centos` | flavor | 6 |
| `coreos` | linux | os-release `ID=coreos` (and variant) | change_host_name, configure_networks, docker_daemon_running | 6 |
| `darwin` | bsd | `uname -s` Darwin | change_host_name, choose_addressable_ip_addr, configure_networks, darwin_version, darwin_major_version, halt, mount_smb_shared_folder, mount_vmware_shared_folder, rsync_installed, rsync_command, rsync_post, rsync_pre, shell_expand_guest_path, verify_vmware_hgfs | 11 |
| `debian` | linux | `debian` | configure_networks, change_host_name, nfs_client_install, rsync_install, smb_install | 6 |
| `dragonflybsd` | freebsd | `uname -s` DragonFly | - | 6 |
| `elementary` | ubuntu | `elementary` | - | 6 |
| `esxi` | - | `uname -s` VMkernel | change_host_name, configure_networks, mount_nfs_folder, halt, remove_public_key, insert_public_key | 6 |
| `fedora` | redhat | `fedora` | flavor | 6 |
| `freebsd` | bsd | `uname -s` FreeBSD | change_host_name, configure_networks, rsync_install, rsync_installed, rsync_command, rsync_post, rsync_pre, shell_expand_guest_path, mount_virtualbox_shared_folder, unmount_virtualbox_shared_folder | 6 |
| `funtoo` | gentoo | Funtoo in `/etc/gentoo-release` | configure_networks | 6 |
| `gentoo` | linux | Gentoo in `/etc/gentoo-release` | change_host_name, configure_networks | 6 |
| `haiku` | - | `uname -o` Haiku | halt, change_host_name, insert_public_key, remove_public_key, rsync_install, rsync_installed, rsync_command | 6 |
| `kali` | debian | `kali` | - | 6 |
| `linux` | - | `linux` | change_host_name, choose_addressable_ip_addr, create_tmp_path, decompress_tgz, decompress_zip, halt, insert_public_key, shell_expand_guest_path, mount_nfs_folder, mount_smb_shared_folder, mount_virtualbox_shared_folder, persist_mount_shared_folder, network_interfaces, nfs_client_installed, port_open_check, read_ip_address, wait_for_reboot, reboot, remove_public_key, rsync_installed, rsync_command, rsync_post, rsync_pre, unmount_virtualbox_shared_folder | 5 |
| `mint` | ubuntu | `Linux Mint` | - | 6 |
| `netbsd` | bsd | `uname -s` NetBSD | change_host_name, configure_networks, rsync_install, rsync_installed, rsync_command, rsync_post, rsync_pre, shell_expand_guest_path | 6 |
| `nixos` | linux | `/run/current-system/nixos-version` | configure_networks, change_host_name, nfs_client_installed | 6 |
| `omnios` | solaris | OmniOS in `/etc/release` | change_host_name, mount_nfs_folder, rsync_install | 6 |
| `openbsd` | bsd | `uname -s` OpenBSD | change_host_name, configure_networks, halt, rsync_install, rsync_installed, rsync_command, rsync_post, rsync_pre, shell_expand_guest_path | 6 |
| `openwrt` | linux | `openwrt` | insert_public_key, remove_public_key, change_host_name, rsync_installed, rsync_install, rsync_pre, rsync_command, rsync_post, halt | 6 |
| `photon` | linux | `/etc/photon-release` "VMware Photon" | change_host_name, configure_networks, docker_daemon_running | 6 |
| `pld` | redhat | `/etc/pld-release` | change_host_name, network_scripts_dir, flavor | 6 |
| `redhat` | linux | `/etc/redhat-release` | change_host_name, configure_networks, flavor, network_scripts_dir, nfs_client_install, rsync_install, smb_install | 6 |
| `rocky` | redhat | `rocky` | flavor | 6 |
| `slackware` | linux | `/etc/slackware-version` | change_host_name, configure_networks | 6 |
| `smartos` | solaris | SmartOS in `/etc/release` | change_host_name, configure_networks, halt, insert_public_key, mount_nfs_folder, remove_public_key, rsync_installed, rsync_command, rsync_post, rsync_pre | 6 |
| `solaris` | - | SunOS, not 5.11 | create_tmp_path, decompress_tgz, decompress_zip, change_host_name, configure_networks, insert_public_key, halt, mount_virtualbox_shared_folder, remove_public_key, rsync_installed, rsync_command, rsync_post, rsync_pre | 6 |
| `solaris11` | solaris | "Solaris 11" and SunOS 5.11 | change_host_name, configure_networks, shell_expand_guest_path | 6 |
| `suse` | linux | `/etc/SuSE-release` or SUSE in os-release | change_host_name, configure_networks, halt, network_scripts_dir, nfs_client_install, rsync_install, rsync_installed | 6 |
| `tinycore` | linux | `Core Linux` | configure_networks, change_host_name, halt, rsync_install, mount_nfs_folder | 6 |
| `trisquel` | ubuntu | `lsb_release -i` | - | 6 |
| `ubuntu` | debian | `ubuntu` | - | 6 |
| `windows` | - | `test -d $Env:SystemRoot` | change_host_name, configure_networks, halt, create_tmp_path, decompress_zip, mount_virtualbox_shared_folder, mount_vmware_shared_folder, mount_parallels_shared_folder, wait_for_reboot, reboot, choose_addressable_ip_addr, mount_smb_shared_folder, rsync_scrub_guestpath, rsync_pre, insert_public_key, remove_public_key | 9 |

Guest scripts in `guests/windows/scripts/`: `mount_volume.ps1.erb`,
`reboot_detect.ps1`, `set_work_network.ps1`, `winrs_v3_get_adapters.ps1`.
`guests/windows` also registers a `windows` config and its own locale file.

Capabilities added by provisioners (section 6): `ansible_installed`,
`ansible_install`, `cfengine_*`, `chef_install`, `chef_installed`,
`docker_install`, `docker_start_service`, `docker_installed`,
`docker_configure_vagrant_user`, `docker_daemon_running`, `podman_install`,
`podman_installed`. `guests/darwin` also adds an action hook on `synced_folders`
(APFS firmlinks).

## 5. Hosts

Hosts provide NFS export management, SMB sharing, RDP and PowerShell clients, ISO
creation (cloud-init), SSH key permissions and a VirtualBox installer.

| Directory | Parent | Detection | Capabilities | External binaries and scripts | Phase |
|---|---|---|---|---|---|
| `linux` | - | host OS is Linux | isofs_available, create_iso, nfs_export, nfs_installed, nfs_prune, rdp_client, nfs_apply_command, nfs_check_command, nfs_start_command, set_ssh_key_permissions | sudo, systemctl, modinfo, grep, chown, mv, `/bin/sh`; xfreerdp or rdesktop (cmdkey.exe in one path); an ISO builder | 5 (key permissions), 6 (NFS) |
| `windows` | - | host OS is Windows | isofs_available, create_iso, provider_install_virtualbox, nfs_installed, rdp_client, ps_client, smb_installed, smb_prepare, smb_cleanup, smb_mount_options, configured_ip_addresses, set_ssh_key_permissions, smb_validate_password | powershell, net, mstsc, cmdkey; scripts check_credentials, host_info, install_virtualbox, set_share, set_ssh_key_permissions, unset_share (`.ps1`), `utils/VagrantSSH/VagrantSSH.psm1` | 5 (key permissions), 6 (SMB) |
| `null` | - | `detect?` returns false; only chosen explicitly | - | - | 5 |
| `alt` | linux | `/etc/altlinux-release` | nfs_installed, nfs_check_command, nfs_start_command | ps, NFS service tools | 6 |
| `arch` | linux | `/etc/arch-release`, not Artix | nfs_installed, nfs_check_command, nfs_start_command | systemctl | 6 |
| `gentoo` | linux | `/etc/gentoo-release` | nfs_check_command, nfs_start_command | systemctl or init script | 6 |
| `redhat` | linux | `/etc/redhat-release` (CentOS etc.) | nfs_check_command, nfs_start_command | NFS service tools | 6 |
| `slackware` | linux | `/etc/slackware-version` | nfs_check_command, nfs_start_command | NFS service tools | 6 |
| `suse` | linux | SUSE release files | nfs_installed, nfs_check_command, nfs_start_command | NFS service tools | 6 |
| `void` | linux | os-release `ID="void"` | nfs_installed, nfs_check_command, nfs_start_command | xbps-query | 6 |
| `bsd` | - | `Platform.darwin?` (same test as darwin) | nfs_export, nfs_exports_template, nfs_installed, nfs_prune, nfs_restart_command, nfs_update_command, nfs_status_command, resolve_host_path, set_ssh_key_permissions | nfsd, sudo | 11 |
| `darwin` | bsd | `Platform.darwin?` | isofs_available, create_iso, provider_install_virtualbox, resolve_host_path, rdp_client, smb_installed, smb_prepare, smb_mount_options, smb_cleanup, smb_start, configured_ip_addresses, nfs_exports_template, version | sharing, launchctl, pwpolicy, sudo, sw_vers, open, bash (`scripts/install_virtualbox.sh`), ISO builder | 11 |
| `freebsd` | bsd | `Platform.freebsd?` | nfs_export, nfs_exports_template, nfs_restart_command | NFS tools | Excluded: no FreeBSD host in the phase plan; revisit if FreeBSD becomes a target |

`provider_install_virtualbox` downloads and runs a VirtualBox installer. Whether
vgo should do that is an open decision.

## 6. Provisioners

Lifecycle: `configure(root_config)` for all provisioners before boot (may add
synced folders or networks), `provision` after the communicator is ready,
`cleanup` at destroy (`ProvisionerCleanup :before`). Run-once behaviour is held
in the `action_provision` sentinel (`1.5:<machine id>`) in the core
`Provision` action; `run: "always"` and `"never"` override it. Each provisioner
registers a `provisioner` and a `config` with scope `:provisioner`.

| Directory | Names | Responsibility | Requirements (host / guest) | Hooks beyond provision | Phase |
|---|---|---|---|---|---|
| `shell` | shell | Upload and run an inline or file/URL script; checksums, env, args, privileged, `reboot`, `reset` | host: downloader for URLs / guest: POSIX shell, or PowerShell over winrm/winssh; `reboot` needs guest capability | - | 6 (Windows paths 9) |
| `file` | file | Upload file or directory | communicator upload; `shell_expand_guest_path` if present | - | 6 |
| `ansible` | ansible, ansible_local | Run playbooks from host, or inside guest | host mode: `ansible-playbook`, `ansible-galaxy`, OpenSSH (warns that a Windows control machine is unsupported) / local mode: installs via OS package manager or pip (`bootstrap.pypa.io`) | - | 9 |
| `chef` | chef_apply, chef_client, chef_solo, chef_zero | Run Chef | guest: chef tools, installed from `omnitruck.chef.io` | configure (synced folders), cleanup | 9 |
| `puppet` | puppet, puppet_server | `puppet apply` or agent | guest: puppet already installed (no installer capability) | configure (synced folders) | 9 |
| `salt` | salt | Salt minion/masterless | guest: salt bootstrap script downloaded from GitHub releases | - | 9 |
| `docker` | docker | Install Docker, pull, build, run | guest: get.docker.com / download.docker.com; uses `container` classes | - | 9 |
| `podman` | podman | Same with Podman | guest: distro packages / openSUSE repo; uses `container` classes | - | 9 |
| `container` | container | Shared base for docker and podman; also registered itself | guest: a container client | - | 9 |
| `cfengine` | cfengine | Install and bootstrap CFEngine | guest: cfengine.com repositories, `cf-agent` | - | 9 |

## 7. Pushes

Each registers `push(:name)` and `config(:name, :push)`; lifecycle is `push`,
run by `vagrant push`.

| Directory | Responsibility | Dependencies | Phase |
|---|---|---|---|
| `ftp` | Upload a directory over FTP or SFTP | `net-ftp`, `net-sftp` | 9 |
| `heroku` | Git push to Heroku | `git` binary | 9 |
| `local-exec` | Run a local script or inline command | shell; SafeExec (replaces the process) or Subprocess | 9 |
| `atlas` | Upload through `atlas-upload` | `atlas-upload` binary | Excluded: the push class includes `CommandDeprecation::Complete`, so it only raises "deprecated" |
| `noop` | Prints "pushed" | none | Excluded: test stub |

## 8. Synced folders

Interface: `usable?`, `prepare` (before boot), `enable` (after boot), `disable`,
`cleanup`. Default type: the usable implementation with the highest priority
(`virtualbox` and `docker` 10, `smb` 7, `nfs` and `rsync` 5); the VirtualBox and
Docker ones are usable only with their provider. Persisting mounts to fstab is
done by the core `SyncedFolders` action through `persist_mount_shared_folder`
(config `vm.allow_fstab_modification`). `synced_folders/unix_mount_helpers.rb`
is a shared module (owner/group ids, mount options, upstart notification), not a
plugin.

| Directory | Responsibility and extras | Host requirements | Guest requirements | Phase |
|---|---|---|---|---|
| `nfs` | NFS exports and mounts; action hook `nfs_cleanup` prunes stale exports; config `nfs` | host capability `nfs_installed` (linux, bsd families), sudo | NFS client (can be installed); host-only network for VirtualBox | 6 |
| `rsync` | One-way copy; commands `rsync`, `rsync-auto` (file watching) | `rsync` and `ssh`; Windows path handling and `--chmod` defaults | `rsync` (can be installed) | 6 (`rsync-auto` 7) |
| `smb` | SMB shares; prompts for host credentials; capabilities `default_fstab_modification`, `mount_options`, `mount_name`, `mount_type` | Windows or macOS; admin rights | CIFS client (`smb_install`) | 6 (macOS host 11) |

rsync uses `ControlMaster`, `StrictHostKeyChecking=no` and
`UserKnownHostsFile=/dev/null` in its ssh command (under the conditions in
`rsync/helper.rb`).

## 9. Kernel (configuration)

| Directory | Responsibility | Extension points | Phase |
|---|---|---|---|
| `kernel_v2` | Current config (`Vagrant.configure("2")`): `ssh`, `package`, `push`, `vagrant`, `vm` (with sub-VMs, providers, provisioners, networks, synced folders, disks, cloud-init), `trigger` | `config(name)`; each class merges, finalizes and validates | 5 (core `vm`, `ssh`, `vagrant`); disks and cloud-init 7; triggers and push 9 |
| `kernel_v1` | Legacy V1 config (`ssh`, `nfs`, `package`, `vagrant`, `vm`), upgraded to V2 by the loader (`lib/vagrant/config.rb`) | `config(name, true)` (upgrade safe) | Excluded: legacy format; vgo should target V2 semantics only |

## 10. Commands (names only)

Command plugins belong to [cli.md](cli.md). Their phases are in
[../PARITY.md](../PARITY.md), listed per directory. The directories are
`autocomplete`, `box`, `cap`, `cloud`, `destroy`, `global-status`, `halt`,
`help`, `init`, `list-commands`, `login`, `package`, `plugin`, `port`,
`powershell`, `provider`, `provision`, `push`, `rdp`, `reload`, `resume`,
`snapshot`, `ssh`, `ssh_config`, `status`, `suspend`, `up`, `upload`,
`validate`, `version`, `winrm`, `winrm_config`.

`plugins/README.md` is a developer note, not a plugin.

## 11. Unknown

- Which Go libraries replace `net-ssh`/WinRM behaviour.
- Exact behaviour of each provisioner and guest capability script beyond the
  summary above; read the individual `cap/` file when porting.
