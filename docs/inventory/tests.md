# Vagrant test inventory and behaviour contracts

Source: the Vagrant reference checkout (MIT), `test/`. The Ruby tests were not run;
everything below comes from reading them. Contracts are restated, not copied.

Paths are relative to `test/unit/` unless they start with another top directory.
`[src]` marks a fact taken from Vagrant source because no test covers it.

Size: 508 files under `test/unit/` (488 `*_test.rb`, about 4,570 `it` blocks),
8 under `test/acceptance/`, 15 under `test/vagrant-spec/`, 1 under `test/config/`.

## 1. How deeply each area was read

| Level | Meaning |
|---|---|
| full | Test bodies read (comments, blank lines and `end` lines stripped) |
| sampled | Test names plus selected bodies |
| names | Only `describe` / `context` / `it` descriptions |
| files | Only file names and counts |

| Area | Level |
|---|---|
| `base.rb`; `support/`: isolated environment, base/virtualbox/capability/command contexts, dummy provider and communicator | full |
| `support/shared/action_synced_folders_context.rb` | files |
| `config/loader`, `config/v2/{loader,root}`, `vagrantfile_test` | full |
| `config/v1`, `config/v2/{util,dummy_config}`, `config_test` | files |
| `bin`, `cli`, `plugin/v2/command`, `batch_action`; commands `destroy`, `up`, `init`, `ssh_config` | full |
| Other commands (box, snapshot, upload, validate, port, ...) | names |
| Commands `cloud/*`, `plugin/*` | files |
| `kernel_v2/config/vm_test` | sampled; other `kernel_v2` files names |
| `environment`, `machine` | sampled |
| `machine_index` | full |
| Actions: `warden`, `call`, `provision`, `handle_forwarded_port_collisions`, `graceful_halt`, `wait_for_communicator` | full |
| Other actions, `box_test` | names |
| VirtualBox driver tests (4.3, 5.0, 6.1, 7.0, shared examples, `driver/base.rb`), `provider_test` | full |
| VirtualBox `action/network_test` | sampled; other actions, caps, synced folder: names |
| VirtualBox driver 4.0-4.2, 6.0, 7.1, 7.2 wrappers, model, config | files |
| Docker, Hyper-V, WinRM, WinSSH | names (a few files), rest files |
| SSH communicator, `util/ssh` | sampled |
| `box_collection`, `box_metadata`, `box_add` | sampled |
| Shell and file provisioners, rsync, NFS (Linux host), mixin synced folders, triggers, capability host, UI, downloader, scrubber, port check | sampled |
| SMB, plugin manager and registration, platform, powershell, guest detection | names |
| Guests (126) and hosts (18) beyond a few Linux network and mount caps | files |
| Ansible, Chef, Puppet, Salt, Docker, Podman provisioners; pushes; `bundler_test` | files |
| `test/acceptance/` | sampled |
| `test/vagrant-spec/`, `test/config/` | configs read; scripts, `Vagrantfile.spec`, readme: files |
| Anything not listed above (mostly smaller `util` tests) | files or names |

## 2. Test directories

Phases: 2 configuration, 3 core, 4 boxes, 5 VirtualBox and SSH, 6 networking,
synced folders, shell/file provisioners, 7 further lifecycle, 8 Docker and
Hyper-V, 9 WinRM, triggers, push, other provisioners, 10 plugin SDK.

| Directory | Files | vgo phase | Notes |
|---|---|---|---|
| `unit/` root (`base.rb`, `vagrant_test.rb`) | 2 | 2 | test bootstrap, version API |
| `unit/support` | 8 | 3 (5 for VirtualBox context) | fakes |
| `unit/bin` | 1 | 3 | entry point flags |
| `unit/vagrant` top level | 20 | 2, 3, 4, 10 | config, environment, machine, index, CLI, UI, boxes, bundler |
| `unit/vagrant/config` | 8 | 2 | loader, version upgrade |
| `unit/vagrant/action` | 35 | 3, 4, 6, 7 | middleware engine and built-ins |
| `unit/vagrant/plugin` | 19 | 3, 9 (triggers), 10 | registries, command base |
| `unit/vagrant/util` | 40 | 3, 4 (downloader), 5 (ssh), 8 (powershell) | |
| `unit/plugins/kernel_v2` | 10 | 2 (push, trigger used in 9) | config objects |
| `unit/plugins/commands` | 60 | box 6: 4; up/destroy/status-like: 3, 5; snapshot 7, suspend, reload, upload, package: 7; winrm, powershell, push: 9; plugin 5: 10; cloud 22: none assigned | |
| `unit/plugins/providers/virtualbox` | 34 | 5, 6 (network), 7 (disks, snapshots) | |
| `unit/plugins/providers/docker` | 13 | 8 | |
| `unit/plugins/providers/hyperv` | 17 | 8 | |
| `unit/plugins/communicators` | 9 | 5 (ssh, none), 9 (winrm 6, winssh 1) | |
| `unit/plugins/guests` | 126 | 5 (halt, keys), 6 (network, mounts), 9 (Windows) | port per supported guest, not all |
| `unit/plugins/hosts` | 18 | 6 (NFS, SMB, rsync), 8 (Windows) | |
| `unit/plugins/synced_folders` | 10 | 6 | |
| `unit/plugins/provisioners` | 45 | 6 (shell, file: 4), 9 (the rest) | |
| `unit/plugins/pushes` | 10 | 9 | |
| `unit/templates` | 23 | 6 (`commands/init` 1: 3) | golden text |
| `acceptance/` | 8 | 5 (linked clone), 6 (intnet), 8 (Docker lifecycle) | run with `vagrant-spec` |
| `vagrant-spec/`, `config/` | 16 | 5 onwards | CI harness, host setup scripts, box URL list |

## 3. Behaviour contracts

vgo's primary format is HCL plus a parsed subset of Ruby Vagrantfiles
(`docs/DEPENDENCIES.md`). Configuration contracts below are about the model and
apply to both front ends.

### 3.1 Configuration (phase 2)

Layering and loading

- Layer order, lowest first: box Vagrantfile, home, project, `config.vm.define`
  block, provider override. `vagrantfile_test.rb` [order confirmed in src]
- A provider override applies only to that provider. It may change `vm.box` and
  `box_version`, and then the **new** box's Vagrantfile is the one layered in.
  `vagrantfile_test.rb`
- `vm.ignore_box_vagrantfile` drops the box layer. `vagrantfile_test.rb`
- The box layer is chosen by the newest installed version satisfying
  `box_version`; a `box_meta` file in the machine data dir pins the box already in
  use, but is ignored if it no longer satisfies the constraint.
  `vagrantfile_test.rb`
- Each source is evaluated once however often it is set or loaded; identical home
  and project sources apply once (no doubled list entries); unknown load-order
  keys are ignored. `vagrant/config/loader_test.rb`
- Three distinct failures: syntax error, undefined name, other evaluation error.
  `vagrant/config/loader_test.rb`
- V1 config is upgraded to V2, collecting warnings and errors.
  `vagrant/config/loader_test.rb`, `config/v2/loader_test.rb`
- Unknown config namespaces must **not** fail at load: assignments are swallowed
  and the key is recorded (plugin may be absent). Validation errors are
  concatenated per key; empty lists are dropped. `config/v2/root_test.rb`
- Lookup errors: unknown machine, unknown provider, unknown provider with a
  case-insensitive suggestion, unusable provider. With provider validation off
  (plugin discovery), a missing provider is not an error and the box layer is
  still read. `vagrantfile_test.rb`
- `machine_names` keeps definition order; the primary is the single machine or the
  one marked `primary`, else none. `vagrantfile_test.rb`

VM settings

All in `kernel_v2/config/vm_test.rb`.

- Implicit forward: guest 22 to host 2222 on 127.0.0.1, id `ssh`. With the
  WinRM communicator also 5985 to 55985 (`winrm`) and 5986 to 55986
  (`winrm-ssl`), and SSH is **still** forwarded. A user entry with the same id
  replaces the default.
- Forwarded ports are coerced to integers and range checked. At most one network
  may set `hostname: true`, and it needs an `ip`.
- Synced folder `.` to `/vagrant` exists by default. Redeclaring a folder merges
  options, but `disabled` reverts to false unless repeated, and a new `type`
  clears an earlier `nfs: true`.
- Provisioner merge: same name deep-merges settings and **moves** the entry to the
  overriding config's position, unless `preserve_order`; unnamed entries are
  appended; configs are copied, never shared; unnamed ones get a UUID id.
- Provider list order: the lower layer's order is kept and new names are appended.
- Repeated provider blocks accumulate into one config.
- Disks and provisioners do not duplicate when a config is merged with itself.
  Duplicate disk names or files are errors.
- `box` is required unless the provider says otherwise, cannot be empty, and
  conflicts with `clone`. `box_architecture` defaults to `:auto`, may be nil.
- Push definitions with the same name: same strategy merges, different strategy
  takes the last. `kernel_v2/config/push_test.rb`
- SSH connect options are validated, not silently coerced (timeouts, retries);
  `verify_host_key` `true` and `:very` map to named modes, default `:never`.
  `kernel_v2/config/ssh_connect_test.rb` (names)

### 3.2 CLI (phase 3; command groups follow their feature phase)

- Arguments split into global flags, subcommand, remainder:
  `-v status -h -v` gives `[-v]`, `status`, `[-h -v]`.
  `vagrant/plugin/v2/command_test.rb`
- `-h`/`--help` prints and stops; unknown, ambiguous or value-less options raise a
  typed CLI error. `plugin/v2/command_test.rb`. Ruby OptionParser also accepts
  unique long-option prefixes; `pflag` does not. Decide explicitly (not tested).
- Unknown command: help, exit 1. Interrupt: exit 1. Help lists primary commands
  only. `vagrant/cli_test.rb`
- `--color`, `--no-color`, `--no-tty`, `--machine-readable` select the UI and are
  removed from argv; `--timestamp`, `--debug`, `--debug-timestamp` set log env
  vars. `bin/vagrant_test.rb`
- `plugin ...` skips the Vagrantfile and plugin initialisation, except `list`,
  `--local` and `VAGRANT_LOCAL_PLUGINS_LOAD`. `bin/vagrant_test.rb`
- Machine-readable lines are `timestamp,target,type,data...`; UI messages use type
  `ui` with level then text. Commas become `%!(VAGRANT_COMMA)`; CR and LF become
  literal `\r` `\n`. Prompting in this mode or non-interactive mode is an error.
  `vagrant/ui_test.rb`
- Target selection: no name means all machines in order; the active provider wins
  over the default; asking for a different one is an error; single-target
  commands fall back to the primary; a global index id works outside any project;
  if its directory is gone, error and prune the entry. State is queried after each
  machine to refresh the index. `plugin/v2/command_test.rb`
- `destroy` exit code: 0 all destroyed or none created, 1 nothing destroyed, 2
  partly destroyed. `--graceful` turns off forced halt.
  `commands/destroy/command_test.rb`
- `ssh-config` output is line-exact: Host, HostName, User, Port,
  UserKnownHostsFile, StrictHostKeyChecking, PasswordAuthentication,
  IdentityFile (one per key, quoted if it has spaces), IdentitiesOnly, LogLevel,
  then the two `+ssh-rsa` lines. Host-key lines disappear when verification is
  on. `commands/ssh_config/command_test.rb`
- `init`: refuses to overwrite without `-f`; `--template` beats
  `VAGRANT_DEFAULT_TEMPLATE` and `-m`; accepts name, box URL, `--box-version`,
  `--output`. `commands/init/command_test.rb`
- `upload`: with two args the second is a machine name only if such a machine is
  active, else a destination; trailing quotes are stripped from the source.
  `commands/upload/command_test.rb` (names)
- `box prune` keeps the newest per provider and architecture, with `--dry-run`;
  `box update` errors when provider or architecture is ambiguous.
  `commands/box/command/*_test.rb` (names)
- `snapshot push/pop` and `restore` ignore the provision sentinel; `--no-start`
  skips boot. `commands/snapshot/command/*_test.rb` (names)

### 3.3 Environment (phase 3)

- Home: explicit option, then `VAGRANT_HOME`, then `USERPROFILE/.vagrant.d`, then
  `~/.vagrant.d`. `vagrant/shared_helpers_test.rb` (names)
- `setup_version` is `1.5`: created if absent; newer or unknown values are two
  different errors; `1.1` is upgraded and boxes are moved.
  `vagrant/environment_test.rb`
- `VAGRANT_CWD` must exist. `VAGRANT_DOTFILE_PATH`: empty means default, relative
  resolves against the **project root** (not cwd), `~` expands, no root gives
  empty. Subdirectories find the parent project. `environment_test.rb` (names)
- Default provider, in order (`environment_test.rb`):
  1. `VAGRANT_DEFAULT_PROVIDER`, even if unusable (unless not forced).
  2. Providers named in the Vagrantfile that are usable: the one earliest in
     `VAGRANT_PREFERRED_PROVIDERS`, else first declared (not highest priority).
  3. Preferred usable providers not in the Vagrantfile.
  4. Highest priority usable, `defaultable` provider not excluded.
  5. Otherwise an error. Machine-level provider blocks count for that machine.
- Environment locks nest within one process and their files are removed.
  `environment_test.rb` (names)
- Insecure private keys are copied into the home directory [src].

### 3.4 Machine lifecycle (phases 3, 5, 7)

- Provider state must be a state object; every query is written to the index.
  `vagrant/machine_test.rb`
- Setting the id persists it with the creator uid and notifies the provider; nil
  removes both and the index entry. Reload trims whitespace and ignores a blank
  file. `machine_test.rb`
- Index file is `{"version":1,"machines":{...}}`; bad JSON or no version is a
  typed corruption error. `get` locks the entry (second get fails until release);
  ids match by unique prefix; `set` with the same name, provider and Vagrantfile
  path reuses the id. `vagrant/machine_index_test.rb`
- A machine run from another directory warns, except for subdirectories and
  paths differing only in case. `machine_test.rb` (names)
- Middleware is an onion. On error, `recover` runs in reverse order, including
  steps inside nested `Call` stacks; exit and out-of-memory skip recovery.
  `action/warden_test.rb`, `action/builtin/call_test.rb`
- Hooks insert before, after, prepend or append, at any depth, matched by several
  name spellings. `action/builder_test.rb`, `plugin/v2/manager_test.rb` (names)
- Graceful halt reports false when forced or the source state does not match, true
  only when the target state is reached.
  `action/builtin/graceful_halt_test.rb`
- Boot wait: unexpected state and timeout are different errors.
  `action/builtin/wait_for_communicator_test.rb`
- Failed import destroys the VM only with `destroy_on_error`, a created VM and a
  non-Vagrant error. `providers/virtualbox/action/import_test.rb` (names)
- Lock middleware fails fast if held and may nest inside one stack.
  `action/builtin/lock_test.rb`
- Batch runs in parallel only when providers allow; a worker's exit code becomes
  the process exit code. `vagrant/batch_action_test.rb`

### 3.5 Providers (phase 5; 8 for Docker and Hyper-V)

VirtualBox (`providers/virtualbox/...`)

- `VBoxManage` runs with a chosen `LANG`: from `locale -a`, C.UTF-8/C.utf8, C,
  POSIX, en_US.UTF-8/utf8; fallback C. `driver/base.rb` (its name does not match
  the rake `*_test.rb` pattern)
- DHCP server listing has two formats (`IP`/`lowerIPAddress` in 4.x,
  `Dhcpd IP`/`LowerIPAddress` with a nested block in 6.x+). Shared examples and
  `driver/version_6_*`.
- Host-only interfaces: omit IPv6 address when blank; keep the interface name and
  the `VBoxNetworkName` separately. Shared 4.x examples.
- Guest IP property: `No value set!`, `0.0.0.0`, and (5.x+) an address ending in
  `.1` all mean "not found". Shared 4.x and 5.x examples.
- SSH port: prefer the forward named `ssh` (lowercase) and bound to 127.0.0.1;
  match by guest port otherwise; none gives nil. Shared 5.x examples.
- On **7.0.0 exactly**, forwards are read from the `.vbox` XML, from the current
  `Hardware`, not a snapshot's; a missing `CfgFile` is an error. Later versions do
  not read the file. `driver/version_7_0_test.rb`
- On **macOS with 7.0+ only**, use `hostonlynet`: network name is prefix plus
  highest number + 1; no DHCP server objects; the host address is derived from the
  lower IP; unused networks are removed only if no VM references them. Shared 7.x
  examples.
- Import does a dry run first, requires a suggested VM name (else error),
  redirects disks to absolute paths and makes the name unique.
  `driver/version_5_0_test.rb`
- Allowed host-only ranges come from the VirtualBox `networks.conf` (comments,
  several ranges per line, IPv4 and IPv6); skipped on Windows and old versions;
  defaults apply without the file. `action/network_test.rb`
- DHCP private network defaults to 192.168.56.0/24 with server `.2`, pool
  `.3-.254`; VirtualBox's stock DHCP server on `vboxnet0` is removed unless the
  user asked for those exact values. An address like `192.168.33.06` is invalid.
  `action/network_test.rb`
- Shared folder ids are sanitised (spaces, slashes, backslashes, leading
  underscore); symlink creation is enabled by default, can be switched off, and
  warns only once. `synced_folder_test.rb` (names), shared 5.x examples
- Disks (phase 7): per-controller limits; VMDK resize goes through VDI and back,
  reattaching the original on failure; shrinking only warns.
  `cap/configure_disks_test.rb` (names)
- A NIC type is defaulted only where unset; E1000 triggers a warning.
  `action/set_default_nic_type_test.rb` (names)

Docker and Hyper-V (names only; re-read in phase 8)

- Docker image id parsing must handle classic, BuildKit (old and new),
  containerd and Podman output. `providers/docker/driver_test.rb`
- Private networks reuse an existing network with a matching subnet; static IP or
  `dhcp` is required. `providers/docker/action/prepare_networks_test.rb`
- Hyper-V drives PowerShell scripts returning JSON; an error pattern in stdout
  fails even with exit 0; true flags become switches, false are omitted.
  `providers/hyperv/driver_test.rb`

### 3.6 Communicators (phase 5; WinRM, WinSSH phase 9)

SSH (`communicators/ssh/communicator_test.rb`)

- Commands are written to the stdin of a login shell (`bash -l`), preceded by a
  marker printed to both stdout and stderr; everything up to the marker is
  dropped from each stream, and empty chunks are not emitted. The PTY mode uses a
  start/end delimiter instead. A plain `exec` of the command is wrong.
- `sudo` replaces the shell using the `sudo_command` template (`%c`).
- Missing exit status is its own error. Non-zero raises unless error checking is
  off; `test` returns a boolean.
- `ready?` runs a shell probe; failure means "invalid shell", not "not ready".
- Readiness retries until `ssh_info` is non-nil, printing each message once.
- Key insertion needs both guest capabilities (insert and remove), prefers
  ed25519 over rsa from the server's `sshd -T` output, falls back to rsa if the
  query fails, then writes the key and removes the insecure one.
- Auth methods: `none`, `hostbased`, plus `publickey` and `password` when given.
  Connect retries and delay come from config.
- Upload creates parent directories; `dir/.` copies contents only; a trailing
  separator on the destination means "into"; permission errors are translated.
- Environment export uses a template, default `export K="V"`.

SSH information and `vagrant ssh`

- Precedence: config value, then provider value, then config default. A config
  `false` for agent or X11 forwarding beats a provider `true`. Key paths expand
  `~` and are relative to the project root. `vagrant/machine_test.rb`
- Default keys are not added when a password is set (even `""`). The machine's
  `private_key` in the data dir beats defaults, but not an explicit config path.
  `machine_test.rb`
- Exec argv order is asserted exactly; extra args (string or array) go last; a `%`
  in a key path switches to `-o IdentityFile="..."` with `%%`; plain mode drops
  user and key; PuTTY's `ssh` on Windows is rejected; key permissions are fixed
  except on Windows. `vagrant/util/ssh_test.rb`
- WinRM `test` is false when stderr has output; elevated runs retry with a
  computer-qualified user name. `communicators/winrm/*_test.rb` (names)

### 3.7 Boxes (phase 4)

- Layout `boxes/<name>/<version>[/<arch>]/<provider>/`, `metadata_url` beside the
  versions; `/` and `:` in names become `-VAGRANTSLASH-` and `-VAGRANTCOLON-`.
  `support/isolated_environment.rb`, `vagrant/box_collection_test.rb`
- Versions and constraints follow RubyGems, not SemVer: any number of segments,
  `.dev` and `-alpha.1` are pre-releases below the release, comma-separated
  constraints, `v1.2.2` is invalid. `>= 0` returns a pre-release if nothing else
  exists. `box_collection_test.rb`, `box_metadata_test.rb`
- A legacy box (only `box.ovf`) is VirtualBox. Adding checks the provider matches,
  refuses duplicates without force, and removal deletes parent directories only
  when empty. `box_collection_test.rb`
- Direct file add: name required, version forbidden (stored as `0`). Checksums are
  trimmed, case-insensitive, ignored if empty. `action/builtin/box_add_test.rb`
- Metadata is detected by content type, including `; charset=`. Shorthand
  `org/name` expands against the server URL, preferring the API path. Only one
  metadata URL; several providers prompt the user; architecture filtering applies
  unless nil. `box_add_test.rb`
- Downloads are locked per URL (`box<sha1>.lock` in tmp); credentials are scrubbed
  from output; a URL given as the name only warns. `box_add_test.rb`
- Automatic update checks are throttled by a timestamp file; metadata download or
  parse failures there are silent. `vagrant/box_test.rb`,
  `action/builtin/box_check_outdated_test.rb` (names)
- Removal requires disambiguation across versions, providers and architectures
  and confirms for a box in use. `action/builtin/box_remove_test.rb` (names)

### 3.8 Provisioners (phase 6 shell and file, 9 rest)

- "Already provisioned" is the file `action_provision` containing
  `1.5:<machine id>`; a new id provisions again.
  `action/builtin/provision_test.rb`
- `once` skips when provisioned, `always` runs, `never` runs only when selected
  **by name** (not by type); `once`/`always` are selectable by name or type.
  `provision_test.rb`
- `before`/`after` a name orders around it; `:each` repeats around every ordinary
  provisioner; `:all` wraps the whole list once.
  `action/builtin/mixin_provisioners_test.rb`
- Without a communicator, provisioners that need one are skipped.
  `action/builtin/has_provisioner_test.rb` (names)
- Shell config: `inline` and `path` exclusive, one required unless `reset` or
  `reboot`; args are scalar or array of scalars, integers stringified; env must be
  a map; `sensitive` scrubs env values; elevated interactive needs privileged.
  `provisioners/shell/config_test.rb` (names)
- Shell run: default upload path `/tmp/vagrant-shell` (`C:/tmp/vagrant-shell` on
  Windows), backslashes normalised; CRLF to LF without choking on non-ASCII bytes;
  remote script checksums; `reset` without a script only reconnects; on Windows the
  extension selects cmd or PowerShell. `provisioners/shell/provisioner_test.rb`
- Argument and env quoting is **not tested**; read `quote_and_escape` in
  `plugins/provisioners/shell/provisioner.rb` [src].
- File: relative source resolves against cwd; parent of destination is created
  (paths with spaces); a directory source gets `/.` appended; the guest may
  expand the destination. `provisioners/file/provisioner_test.rb`

### 3.9 Plugins (phases 3 registries, 10 SDK)

- Registry entries are lazy and cached; a plugin registers once, when named; bad
  command names are rejected; pushes and synced folders carry priorities.
  `vagrant/registry_test.rb`, `plugin/v2/plugin_test.rb` (names)
- Guest/host detection picks the deepest matching child first; capabilities are
  inherited up the chain; an explicit unknown value and a failed detection are
  different errors. `vagrant/capability_host_test.rb`
- Triggers (phase 9): before/after, `:all`, `ignore`, `only_on` (strings or
  regexps on machine name), `exit_codes` allow-list, `on_error` halt or continue;
  host scripts use PowerShell on Windows; guest runs require an existing, running
  machine. `plugin/v2/trigger_test.rb`, `kernel_v2/config/vm_trigger_test.rb`
- Gem install, Bundler and `plugins.json` tests are Ruby-specific; only the user
  visible `plugin` command behaviour carries over (files only).

### 3.10 Networking (phase 6)

- Collision handling runs under a global lock. Repair needs **both** the action
  flag and the port's `auto_correct`; it takes the lowest free port of
  `usable_port_range`, excluding the original and reserved ports. Disabled and
  non-TCP forwards are skipped.
  `action/builtin/handle_forwarded_port_collisions_test.rb` [skips from src]
- On Windows, `0.0.0.0` counts as in use only if the port is open on **every**
  IPv4 interface. A non-local host IP is not an error. Same file.
- Refused and "already in progress" mean closed; "address not available" is an
  error. `vagrant/util/is_port_open_test.rb`
- Guest NICs are sorted naturally, `eth*`/`en*` before virtual devices; index into
  this order to map adapters. `guests/linux/cap/network_interfaces_test.rb`
- Network config depends on the manager (ifupdown, netplan, networkd,
  NetworkManager, `nm_controlled`). `guests/{debian,redhat}/cap/configure_networks_test.rb`
  (names)
- Generated blocks are delimited `#VAGRANT-BEGIN` / `#VAGRANT-END` and compared
  byte for byte. `templates/guests/**`

### 3.11 Synced folders (phase 6)

- Default type is the highest-priority usable one;
  `allowed_synced_folder_types` filters **and** orders. An explicit unusable type
  errors. Disabled folders are ignored; `nfs__opt` becomes `opt` for NFS only.
  `action/builtin/mixin_synced_folders_test.rb`
- Host path resolves against the project root unless `hostpath_exact`; created
  only with `create`; all `prepare` before `enable`; used folders are cached so
  removed ones can be cleaned later. `synced_folders_test.rb`,
  `mixin_synced_folders_test.rb`
- rsync: source gets a trailing slash, cwd is the project root, IPv6 hosts are
  bracketed, `--chown` only if both ends support it, pre/post guest caps wrap the
  run. `synced_folders/rsync/helper_test.rb`
- `rsync-auto` exclude patterns are turned into a regexp without translating `*`
  to a glob (`fo*o` stays a regexp quantifier). The test asserts this; choose
  whether to copy it. `helper_test.rb`
- NFS exports: keep foreign entries, prune stale ids, one line per host path,
  reject conflicting options, write only on change, keep owner and mode, sudo only
  if needed. `hosts/linux/cap/nfs_test.rb`
- SMB: prompt for credentials, retry validation a limited number of times, never
  persist the password, scrub it. `synced_folders/smb/synced_folder_test.rb`
  (names)
- vboxsf mounts skip if mounted; `uid`/`gid` in mount options override owner and
  group; read-only skips chown; fstab gets a removable managed block.
  `providers/virtualbox/cap/mount_options_test.rb`, `guests/linux/cap/*` (names)

### 3.12 Error handling (all phases)

- User errors exit 1 with a translated message. `vagrant/errors_test.rb`. In
  machine-readable mode an `error-exit` record carries class and message
  (`bin/vagrant` [src]).
- Tests assert error **types**, not text. Use typed Go errors with stable codes
  and take message text from `templates/locales/en.yml`.
- Scrubbing replaces whole words only, escapes special characters, and strips
  URL credentials. `vagrant/util/credential_scrubber_test.rb`
- Retry helper: no retry and no sleep by default; only listed error types.
  `vagrant/util/retryable_test.rb`
- Downloads: HTTP 416 is success; URL credentials are unescaped into basic auth;
  every supplied checksum must match; a redirect to another host is announced.
  `vagrant/util/downloader_test.rb`
- Every persisted file (index, box metadata, state) has a distinct corruption
  error.

## 4. How the Ruby tests fake things, and the Go equivalents

| Seam | Ruby technique | Go recommendation |
|---|---|---|
| Filesystem | `IsolatedEnvironment`: temp home and project; helpers for Vagrantfiles, three box layouts and real `.box` files built with `bsdtar` | `testkit.Env(t)` on `t.TempDir` and `t.Setenv`; build archives with `archive/tar` |
| Provider | Registered `dummy` provider keeping state in `data_dir/dummy_state`; default via `VAGRANT_DEFAULT_PROVIDER`; stub classes with only `usable?` and priority | In-memory fake provider in an explicit (non-global) registry |
| Host detection | All host plugins unregistered at load | Inject the host; never auto-detect in unit tests |
| Guest commands | `DummyCommunicator`: exact command string to response; call counts; unknown commands silently succeed with nil; `sudo` is indistinguishable from `execute` | Recording fake that stores command, sudo and options, and fails on unexpected calls |
| Subprocess (VBoxManage) | `Vagrant::Util::Subprocess` constant replaced by a double; expectations on exact argv plus `{env: {LANG}, notify}`; returns `{exit_code, stdout, stderr}`. Higher layers stub `driver.execute` or the whole driver | `Runner` interface used by every driver; scripted fake matching argv and env, recording order, failing on unknown calls. A second interface for the driver itself for action tests |
| SSH | Doubles for Net::SSH connection, channel and SCP: `open_channel`, `exec`, `on_data`, `on_extended_data`, `exit-status` yield canned values; `retryable` stubbed to return the connection | Do not mock `x/crypto/ssh` types. Run an in-process SSH server with scripted behaviour (marker, PTY, missing exit status, auth, keepalive, upload); keep a `Communicator` interface above it |
| HTTP, FTP | WEBrick on fixed port 3838; fake FTP patch | `httptest.Server`; test the `net/http` downloader directly instead of asserting `curl` argv |
| Env and platform | `with_temp_env`, `stub_env`, stubbed `Platform.windows?` etc. | Inject an env lookup and a `Platform` value so Windows/macOS/WSL paths run on any CI host |
| Time, ports, interfaces | stubbed `sleep`, `IsPortOpen`, `IPv4Interfaces` | `Clock`, `PortChecker`, `Interfaces` interfaces |
| Actions and UI | doubled action runner, silent UI | Recording UI; test the middleware engine separately from commands |

### Fixtures worth porting to `testdata/` (keep the MIT notice)

| Fixture | Location |
|---|---|
| `list hostonlyifs` (empty, one, two, IPv6), `list dhcpservers` (4.x format), guest property replies | `providers/virtualbox/support/shared/..._4_x_examples.rb` |
| `list dhcpservers` 6.x format | `driver/version_6_0_test.rb`, `version_6_1_test.rb` |
| `list bridgedifs`, `list hostonlynets` (static and range), `showvminfo` with host-only net, `.vbox` XML | `..._7_x_examples.rb` |
| `import -n` output, `list systemproperties`, storage controller and HDD data | `driver/version_5_0_test.rb` |
| Box metadata JSON documents | `action/builtin/box_add_test.rb`, `box_metadata_test.rb` |
| Guest network and NFS export golden output | `templates/guests/**`, `templates/nfs/` |
| `ssh-config` block, `ssh` argv lists | `commands/ssh_config`, `util/ssh_test.rb` |
| Vagrantfile cases for loading and merging | `vagrantfile_test.rb`, `kernel_v2/config/vm_test.rb` |
| Docker build outputs, Hyper-V JSON (phase 8; not inspected) | `providers/docker/driver_test.rb`, `providers/hyperv/` |

### Gaps: record real output, the Ruby unit tests do not cover these

- `VBoxManage` failures, retries and error classification (no test mentions
  `VBoxManageError`).
- VM state parsing from `showvminfo --machinereadable` (no `VMState` fixture) and
  `VBoxManage --version` parsing.
- Forwarded port parsing from `showvminfo` on versions other than 7.0.0.
- Shell provisioner argument and env quoting; `error-exit` output.

Record these per supported VirtualBox version on Windows, Linux and macOS,
including CRLF output from Windows.

### Acceptance tests

`acceptance/` has three black-box specs that drive the `vagrant` binary: linked
clone, VirtualBox internal network, Docker lifecycle (up, halt, up, destroy,
checked with `docker ps`). `vagrant-spec/` holds CI config and host setup scripts.
Their framework (`vagrant-spec`) is an external Ruby gem. Rewrite them as Go tests
behind a build tag that execute the `vgo` binary; they are few, so also add a
VirtualBox up/ssh/halt/destroy path early in phase 5.
