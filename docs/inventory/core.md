# Core inventory: `lib/vagrant/` (for the vgo Go port)

Source: `vagrant/` reference checkout (MIT). All paths are relative to `lib/vagrant/` unless they start with `plugins/`, `lib/` or `bin/`.
Verified by reading, not by running. "(from reading)" marks an inferred bug or race. "unknown" marks what was not verified.

## 0. Decisions and traps that shape the architecture

1. **A Vagrantfile is Ruby code** (`Kernel.load`, `config/loader.rb`). So are box-embedded Vagrantfiles, `.vagrantplugins`, trigger `ruby` blocks, and every plugin (a gem). A Go port needs an explicit decision: embed or shell out to Ruby, define a new format, or evaluate a subset.
2. **Loading a machine has side effects**: it creates the data dir, reads and writes the global index, and if the provider reports `:not_created` it wipes the data dir (`machine.rb` initialize).
3. **`Environment#lock` is not thread-safe**: a second thread asking for a held name gets in without blocking (`environment.rb`, `return yield if @locks[name]`).
4. **Middleware is Rack-style and order-sensitive**: recovery runs for every middleware that was entered, including completed ones.
5. **State files are mostly written in place** (truncate and write). Only `plugins.json` is written atomically.
6. **Core depends upward on plugins** in places: triggers call `VagrantPlugins::Shell::Provisioner`; config classes (`vm`, `ssh`, `trigger`) live in `plugins/kernel_v2`.
7. **Versions follow RubyGems rules** (`Gem::Version`, `Gem::Requirement`, `~>`), not SemVer.

### Suggested dependency direction
```
cli -> environment -> {config, machine, boxstore, machineindex, plugin registry}
machine -> {provider, communicator, guest} (interfaces only)
action engine -> nothing domain-specific
plugins (providers, guests, hosts, provisioners, synced folders) -> core interfaces
util / ui / errors -> leaf packages
```
Cycles to break: Provider <-> Machine; `MachineIndex::Entry#valid?` builds a whole `Environment`; `Vagrantfile#machine` constructs `Machine` with the `Environment`.

---

## 1. Environment
**Responsibility:** root object for one project: paths, config, machines, boxes, index, host, hooks, locks, batch.
**Files:** `environment.rb`, `shared_helpers.rb`.

**Init order (keep it):**
1. `cwd` = option, else `VAGRANT_CWD`, else pwd. Must be a directory.
2. `vagrantfile_name` = option or `VAGRANT_VAGRANTFILE`; default tries `Vagrantfile`, `vagrantfile`.
3. `home_path` = option, else `VAGRANT_HOME`, else `%USERPROFILE%/.vagrant.d`, else `~/.vagrant.d`; expanded and case-corrected.
4. `aliases` path = `VAGRANT_ALIAS_FILE` or `<home>/aliases`.
5. Set up home (section 17): create dirs, write-permission probe, `setup_version` check or upgrade, copy `rgloader`.
6. `root_path`: walk from cwd upward (filesystem root included) until a Vagrantfile is found.
7. `local_data_path` = `VAGRANT_DOTFILE_PATH` (relative to root; ignored for child envs), else `<root>/.vagrant`, or the explicit option.
8. Load `<root>/.vagrantplugins`.
9. Set up local data (upgrades a V1 `.vagrant` *file*). Created only when `root_path` exists.
10. Copy insecure keys; chmod 0600 off Windows.
11. Load local plugins, then global plugins, then `config.vagrant.plugins` (may prompt, install, `exit(-1)` asking for a rerun).
12. Hooks `environment_plugins_loaded`, `environment_load`. `environment_unload` runs on `unload`.

**Behaviour to reproduce:**
- Machines are cached per `(name, provider)`; `refresh` busts the cache. The cache is not thread-safe.
- `active_machines` = every `machines/<name>/<provider>/` that has an `id` file.
- `primary_machine_name`: the only machine, else the first with `primary: true`, else nil.
- `environment(vagrantfile)` builds a child env (used for `vm.clone`).
- `host`: `config.vagrant.host` (`:detect` means autodetect). No detection gives a `generic` host with no capabilities; an explicit unknown host is an error.
- The default UI is `Silent`.

**Go:** an `Environment` struct built by an explicit constructor. Drop `.vagrantplugins`, rgloader and Bundler steps (subject to the plugin decision). Make `guess_provider` take the parsed flag instead of reading global `ARGV`.

## 2. Vagrantfile loading and config layering
**Files:** `vagrantfile.rb`, `config.rb`, `config/loader.rb`, `config/version_base.rb`, `config/v1*`, `config/v2*`, `plugin/v2/config.rb`.

**Precedence, lowest to highest:**

| # | Layer | Note |
|---|---|---|
| 1 | Box Vagrantfile | inside the box dir; skipped if `vm.ignore_box_vagrantfile` |
| 2 | Home Vagrantfile | `<home>/Vagrantfile` (always default names) |
| 3 | Project Vagrantfile | dropped from `:home` if it is the same file |
| 4 | Sub-machine blocks | `vm.define` procs |
| 5 | Provider override blocks | `config.vm.provider "x" do \|p, override\|` |

**Machine config resolution (`machine_config`):**
- Unknown machine name: `MachineNotFound`. Unknown provider: `ProviderNotFound` (or `...Suggestion` when the lowercase name exists).
- When validating the provider, `usable?(true)` is called; failures wrap as `ProviderNotUsable`.
- `data_dir/box_meta` (JSON) overrides `vm.box` and `vm.box_version`, pinning the machine to its box.
- Iterates: load, find box, add box Vagrantfile, reload, add provider overrides, reload. If box name or version changed, repeat.
- If no box is found, retry with the pre-`box_meta` values. (Line 248 assigns `original_box = initial_version`, which looks like a typo; from reading.)
- Box lookup format = provider option `box_format` or the provider name.

**Merge and finalize:**
- `Config.run(version)` collects `(version, proc)` pairs under a global mutex. Version defaults to `"1"`.
- Results are cached per proc. Older versions are upgraded (V1 to V2) with warnings and errors.
- V2 merge: instantiate every namespace touched on either side, then call each namespace's `merge`. The default copies instance variables, later wins unless `UNSET_VALUE`; `@__*` keys are skipped. Many kernel_v2 classes override `merge` (rules belong to the plugin inventory).
- `finalize!` instantiates all registered namespaces, then finalizes each.
- Unknown keys never fail at load: they return a `DummyConfig` and surface at `validate` (under `"Vagrant"`, or per namespace for unknown fields).
- `validate(machine)` returns `map[namespace][]string`; non-empty raises `ConfigInvalid`.
- Load errors: `VagrantfileSyntaxError`, `VagrantfileNameError`, `VagrantfileLoadError` (path and line).

**Go:** typed config structs with pointer or `Optional[T]` fields replacing `UNSET_VALUE`; an explicit `Merge(other)` then `Finalize()` then `Validate()` per namespace; a registry of namespace factories. Drop `method_missing`, proc caches and V1 (V1 is only needed for old `Vagrant::Config.run` files).

## 3. Machine and MachineState
**Files:** `machine.rb`, `machine_state.rb`, `plugin/v2/provider.rb`.

**MachineState:** `id` (symbol), `short_description`, `long_description`. Only reserved id: `:not_created`. A provider returning a non-`MachineState` raises `MachineStateInvalid`.

**Construction order:** prefixed UI, triggers, `reload` (read `id`), provider instance, `_initialize` (provider capabilities), instantiate communicator if `winrm`, `state`; if `:not_created`, set `id = nil`.

**`id=` with a value:**
1. Write `id` and `creator_uid`.
2. If there is no `index_uuid`: create an index entry (state `"preparing"`, `extra_data.box`), release it, write `index_uuid`.
3. Call `provider.machine_id_changed`.

**`id = nil`:** delete `id`, `creator_uid`, the index entry, then **recursively delete everything in the data dir** (`private_key`, sentinels, etc.). `EACCES` is handled per child.

**`action(name, opts)`:**
- Warn (and rewrite `vagrant_cwd`) if the project directory moved.
- Lock `machine-action-<md5(root_path + vagrantfile_name[0] + local_data_path + name)>`, unless `lock: false` or the name starts with `ssh`. A held lock raises `MachineActionLockedError` (any `EnvironmentLockedError` from inside is remapped too).
- `provider.action(name)` returning nil raises `UnimplementedProviderAction`.
- Emits machine events `action,<name>,start` and `end`.
- Action env: `ui, raw_action_name, action_name=machine_action_<name>, machine, machine_action` plus runner globals.

**`state`:** asks the provider; if `index_uuid` exists and the entry is found, stores `short_description` in the index (get, set, release). So it can raise `MachineLocked`.
**`recover_machine(state)`:** re-inserts a missing entry under the old uuid; called from `with_target_vms` with the state *id*. So the index `state` field may hold either an id or a short description.

**`guest`:** raises `MachineGuestNotReady` unless the communicator is ready; detects lazily.
**`communicate`:** `vm.communicator` or `ssh`; unknown raises `CommunicatorNotFound`.

**`ssh_info` precedence:**
1. `provider.ssh_info` (nil means not ready; nil values removed).
2. Fill gaps from `config.ssh.default.*`.
3. Apply `config.ssh.*`. `keys_only, verify_host_key, compression, dsa_authentication, forward_agent, forward_x11, forward_env, connect_*` override unconditionally; the rest only when set.
4. No key and no password: `ssh.private_key_path`, else the default insecure keys.
5. If `ssh.private_key_path` is unset and `data_dir/private_key` exists, use only that.
6. Expand relative to `root_path`; check or fix permissions.

**Go:** `Machine` struct with `Provider`, `Communicator`, `Guest` interfaces. Make `Load` free of destructive effects and do the cleanup as an explicit reconcile step. Drop `with_ui` and `inspect`.

## 4. MachineIndex (global status)
**File:** `machine_index.rb`. **Location:** `<home>/data/machine-index/`.

```json
{"version":1,"machines":{"<32-hex uuid>":{
  "local_data_path":"", "name":"", "provider":"", "architecture":null, "state":"",
  "vagrantfile_name":null, "vagrantfile_path":"", "updated_at":null,
  "extra_data":{"box":{"name":"","provider":"","architecture":"","version":""}}}}}
```

| Op | Behaviour |
|---|---|
| any read/write | blocking flock on `index.lock`, reload, act, save |
| `get(prefix)` | **prefix match** on uuid, first hit; takes a non-blocking per-entry lock `<uuid>.lock`, else `MachineLocked` |
| `set(entry)` | without id, dedupes on `(name, provider, vagrantfile_path)`, else new uuid; must hold the entry lock |
| `delete(entry)` | requires the lock; releases it |
| `release(entry)` | close and delete `<uuid>.lock` |
| `recover(entry)` | lock, then `set`, if missing |
| `each` | iterates the in-memory snapshot unless `reload` |

- Bad JSON or `version != 1`: `CorruptMachineIndex`. Missing file is empty.
- `Entry#valid?` (prune): path is a directory, the machine is in `active_machines`, it loads, and state is not `:not_created`.
- **Traps:** `updated_at` is never assigned despite the comment; `architecture` is always null (`Machine` never sets `@architecture`); `full_state` is read but never written; the index is not written atomically.
- **Trap:** `with_target_vms` passes machine *names* to `include?`/`get`, so a hex-like name (`db`, `a1`) can match an unrelated uuid prefix.

**Go:** `Index` with `Get/Set/Delete/Release`, returning a lease handle instead of a hidden lock map. Keep the format and lock file names if Ruby and Go must coexist. Write atomically. Require a minimum prefix length or exact-name check.

## 5. Boxes
**Files:** `box.rb`, `box_collection.rb`, `box_metadata.rb`, `action/builtin/box_*.rb`, `handle_box.rb`.

### Box
- Needs `metadata.json` with a `provider` key (`BoxMetadataFileNotFound` / `Corrupted` / `MissingRequiredFields`).
- `destroy!` removes the dir (ENOENT is success). `repackage` = `bsdtar -czf` of all files.
- `in_use?(index)` matches `extra_data.box` on name, provider, architecture, version.
- `has_update?`: needs `metadata_url`; constraint = `"<vm.box_version>, > <current>"`; automatic checks are limited to once per 3600 s via the mtime of `<box dir>/box_update_check`; rejects updates that would drop the provider or downgrade arch to `unknown`.

### BoxCollection
- **Add:** if providers given, check existence (`force` destroys) -> `bsdtar -x --no-same-owner --no-same-permissions -m -S -s '|\\|/|'` into a temp dir -> upgrade V1 boxes (`box.ovf`) -> read provider and verify -> remove any old provider dir -> **move files one by one** -> write `metadata_url`. Not atomic.
- **Layout:** `boxes/<name>/<version>/[<arch>/]<provider>/`. In names, `/` becomes `-VAGRANTSLASH-`; on Windows `:` becomes `-VAGRANTCOLON-`.
- **Find:** highest version satisfying all comma-separated constraints; tries providers in the given order; arch dir first; `:auto` falls back to the flat legacy dir; a nil arch looks only in the flat dir. Invalid constraint raises `BoxVersionInvalid`.
- **All:** sorted by name, provider, version, arch; skips `.`-prefixed and malformed versions (with a warning).
- **Locking:** an in-process monitor only. No cross-process lock.
- `metadata_url` is stored per box *name* and passes through the `authenticate_box_url` hook.
- Upgrade 1.1 to 1.5 moves boxes under version `0`.

### Box metadata (catalog JSON)
`{name, description, versions:[{version, providers:[{name,url,checksum,checksum_type,architecture,default_architecture}]}]}`.
Arch resolution: exact match -> (`:auto` only) entry with `architecture=="unknown"` and `default_architecture` -> (arch nil) the default entry -> the single provider entry that declares no `default_architecture`.
Host arch: `VAGRANT_HOST_ARCHITECTURE`, else `amd64` / `i386` / `arm64`.

### Box add (`box_add.rb`)
- Normalize URLs (local paths become `file://`). `org/name` expands to `<server>/api/v2/vagrant/org/name`, falling back to `<server>/org/name`. Server: `VAGRANT_SERVER_URL`, `vm.box_server_url`, `https://vagrantcloud.com`.
- Metadata detection: local file that parses and is <= 20 MiB, or HTTP HEAD `Content-Type: application/json`.
- Direct add needs a name, forbids a version, and stores version `0`. Multiple URLs are fallbacks (not allowed for metadata).
- Metadata add: name must match; prompts if several providers and none requested.
- Download to `tmp/box<sha1(url)>` with resume; discard partials older than 24 h or with `--clean`; lock `<file>.lock` (`DownloadAlreadyInProgress`). Checksum only when both type and value are given. Temp file deleted unless interrupted.
- `HandleBox` (during `up`): per-box-name in-process mutex, runs box_add, then rebuilds the machine and copies `box`, `config`, `provider_config` onto the existing object.

### Box remove
Requires disambiguation for multiple versions, providers or architectures unless the matching `all_*` flag is set; confirms if a *valid* machine uses the box; then `clean` removes the empty name dir.
**Bugs to avoid (from reading):** `--architecture` arrives as a string but `all` yields symbols, so the match fails; `in_use?` compares stored `"auto"` to a symbol or nil, so default-config machines never match.

**Go:** `BoxStore` with `Add/Find/All/Remove`; a single `Arch` string type; extract to temp then `rename`; add a cross-process lock. Keeping `bsdtar` avoids reimplementing formats, sparse files and path safety; a native extractor must handle all three.

## 6. Registry
**File:** `registry.rb`. String/symbol key to lazy factory with a memoized result; `merge` makes later registrations win.
**Go:** `map[string]func() T` with `sync.OnceValue`. Keep an **ordered** slice of keys: Ruby hashes preserve insertion order and detection, provider listing and hooks depend on it.

## 7. Action middleware
**Files:** `action.rb`, `action/{builder,runner,primary_runner,warden,hook}.rb`, `util/busy.rb`.

### Builder
- An ordered stack of `(middleware, args, kwargs, block)`. `use` of a Builder concatenates its stack. `insert/insert_before/insert_after/replace/delete` address by index, class or class name. (`insert_after` drops kwargs.)
- `to_app(env)`: dup -> per-item triggers and hooks -> action-name hooks and triggers -> `Warden`.

### Warden (execution and rollback)
- All middleware objects are constructed up front, receiving the warden as `app`. A plain callable is wrapped as "call it, then continue".
- Each step: fail with `VagrantInterrupt` if interrupted -> pop next -> push onto the entered stack -> call -> check interrupt again.
- A middleware that does not call `app.call` ends the chain.
- On any exception: set `env["vagrant.error"]`, call `recover(env)` on every entered middleware that has it, most recent first, clear the stack, re-raise. `SystemExit` and out-of-memory skip recovery.
- `Call` runs a sub-chain in a separate runner on a copy of env, lets a block choose the next chain from `env[:result]`, merges env back, and forwards `recover` to the child.

### Runner
- env = globals + lazy globals + options (later wins); `triggers` from the machine, else from root config.
- SIGINT while busy: first sets `env[:interrupted]` (chain stops at the next boundary, then recovers); second aborts immediately.
- Only `PrimaryRunner` applies hook `prepend`/`append` for *action-name* hooks; nested runners apply only `before`/`after`.

### Hooks
- Plugins: `action_hook(name = all_actions) { |hook| hook.before/after/prepend/append }`.
- Invoked by **action name** (`machine_action_up`, `environment_load`, ...) and by **middleware class name** (every `::` suffix, both `A::B` and `a_b` forms).
- Order: per plugin, all-actions hooks then named ones; apply prepend, append, before, after. Repeated `prepend` or `after` on one target end up in **reverse** registration order.
- Hook names run directly by core: `environment_plugins_loaded`, `environment_load`, `environment_unload`, `authenticate_box_url`, `authenticate_box_downloader`, `provisioner_run`.

**Go:**
```go
type Middleware interface{ Call(ctx context.Context, s *State, next Next) error }
type Recoverer interface{ Recover(s *State, cause error) }
type Step struct{ ID string; New func() Middleware } // stable IDs for hooks and triggers
```
Keep an explicit "entered" list for rollback. Replace the untyped env bag with typed fields plus a typed extension map. Use `context.Context` for interrupts, but keep "finish current step, then recover" (and use a non-cancelled context inside `Recover`).

## 8. Built-in actions (`action/builtin`, `action/general`)

| Action | Behaviour to keep |
|---|---|
| `call` | conditional sub-chain (above) |
| `confirm` / `destroy_confirm` | force key skips prompt; `env[:result]`; destroy accepts only y/n |
| `message`, `env_set`, `is_state`, `is_env_set` | tiny control helpers; `message` can print post-chain |
| `delayed` | run the rest of the chain, then the callable (only on success) |
| `lock` | file-lock the downstream chain; reentrant via env key; no in-tree user found |
| `config_validate` | skip only if `config_validate` is falsy; honours `ignore_provider` |
| `box_add`, `box_remove`, `handle_box` | section 5 |
| `handle_box_url` | deprecated alias of `handle_box` |
| `box_check_outdated` | respects `box_check_update` unless forced; sets `box_outdated`; also checks newer local versions; download errors only warn |
| `box_update` | **stub**: does nothing and does not call `app`; no in-tree user. Drop |
| `handle_forwarded_port_collisions` | env lock `fpcollision` (retry 1 s); TCP only; check extra-in-use, port probe (100 ms), 60 s leases in `data/fp-leases`; auto-correct picks the lowest free port in `usable_port_range`; leases released after the chain and on recover |
| `prepare_clone` | child env for `vm.clone`; sets `clone_id`, `clone_machine` |
| `provision` | below |
| `provisioner_cleanup` | call `cleanup` before or after, only where the plugin defines it |
| `has_provisioner` | if the provider lacks a communicator, set `run=never` on provisioners needing one |
| `synced_folders`, `synced_folder_cleanup` | below |
| `disk`, `cleanup_disks` | provider capabilities `configure_disks` / `cleanup_disks`; state in `disk_meta`; warn if unsupported |
| `cloud_init_setup` | MIME user-data plus meta-data, ISO via host cap `create_iso`, attach as DVD; skip by sentinel when `first_boot_only` |
| `cloud_init_wait` | `cloud-init status --wait` once per machine id |
| `graceful_halt` | guest cap `halt`, poll state each second up to `graceful_halt_timeout`; `env[:result]` = reached target; missing cap or unready guest is not an error |
| `wait_for_communicator` | wait `boot_timeout` while watching state; `VMBootBadState`, `VMBootTimeout`; returns early on interrupt |
| `set_hostname` | after the chain, guest cap `change_host_name` if allowed |
| `ssh_exec` / `ssh_run` | section 18 `ssh`; `ssh_run` wraps the command per shell (sh, cmd, powershell base64) and stores the exit status |
| `trigger` | fire, then continue |
| `general/package*` | validate output, tmp dir, include files, info.json, private key plus Vagrantfile snippet, `metadata.json`, `bsdtar -czf`; recover deletes partial output and tmp dir |

**Provision:** `env[:provision_enabled]` is decided before `app.call` using sentinel `action_provision` = `1.5:<machine id>`; `configure` all provisioners before the chain, **run them after** it. `run: never` needs explicit selection by name; `run: always` ignores the sentinel. Ordering: unordered roots -> named `before/after` -> `:each` -> `:all`. Each run goes through hook `provisioner_run`.

**Synced folders:** drop disabled; a given type must be usable; untyped folders get the highest-priority usable implementation (or the `allowed_synced_folder_types` order); `type__opt` keys override `opt`; expand and realpath `hostpath`, create if `create`. `prepare` before the chain, `enable`/`disable` after, then merge into `data_dir/synced_folders` (JSON `{impl:{id:opts}}`, `__vagrantfile` marks config-sourced entries), then guest cap `persist_mount_shared_folder` if present.

## 9. Providers
**Files:** `plugin/v2/provider.rb`, `environment.rb#default_provider`.

```go
type Provider interface {
  Action(name string) (*Chain, bool)
  State(ctx) (MachineState, error)
  SSHInfo(ctx) (*SSHInfo, error)   // nil = not ready
  MachineIDChanged()
  Capabilities() CapabilitySet
}
type ProviderDescriptor struct {
  Name string; Priority int /*default 5*/; Parallel, BoxOptional bool
  Defaultable *bool; BoxFormats []string
  Usable func(raise bool) error; Installed func() bool; New func(*Machine) Provider
}
```
In-tree: virtualbox priority 6, hyperv 4, docker 5 (`parallel`, `box_optional`, `defaultable: false`).

**Default selection** (defaults `force_default=true`, `check_usable=true`):
1. `VAGRANT_DEFAULT_PROVIDER` set and forced: return it, unchecked.
2. Candidates = registered, minus `exclude`, minus `defaultable:false` unless configured, minus not `usable?(false)`; sort by priority descending, then name.
3. Env default if non-forced and in candidates.
4. First configured provider (declaration order) that is also in `VAGRANT_PREFERRED_PROVIDERS`.
5. First configured usable provider.
6. First preferred usable provider.
7. Highest-priority candidate, else `NoDefaultProvider`.

A machine that already has an active provider keeps it; asking for another raises `ActiveMachineWithDifferentProvider`. `up` may install a missing provider through host cap `provider_install_<name>`.

## 10. Guest and host detection, capabilities
**Files:** `capability_host.rb`, `guest.rb`, `host.rb`, `plugin/v2/{guest,host}.rb`.

- Registry: `name -> (class with detect?, parent)`; capabilities `[name][cap] -> module`.
- Autodetect: try entries by **ancestor count, deepest first** (registration order within a depth); first `detect?` wins.
- Explicit name (`vm.guest`, `vagrant.host`) skips detection; unknown is an error.
- Chain = self, parent, grandparent...; a capability resolves to the first in the chain.
- Invocation: `capability(name, args...)` gets the machine (guest) or env (host) prepended.
- Errors: `GuestNotDetected`, `GuestExplicitNotDetected`, `GuestCapabilityNotFound`, `GuestCapabilityInvalid`.
- Providers and synced folders reuse the same mechanism with a one-element chain (synced folder plugins are registered as `(class, priority)`).

**Go:** `Detector{Name, Parent, Detect}` plus `map[host]map[cap]any` with typed accessors (`Capability[T](chain, name)`), or optional interfaces per capability. Drop `CapabilityInvalid` (compile-time).

## 11. Plugins
**Files:** `plugin.rb`, `plugin/manager.rb`, `plugin/state_file.rb`, `plugin/v2/{plugin,manager,components}.rb`, `bundler.rb`, `plugin/v1/*`.

- A plugin registers on `name "..."`. Components: action hooks, commands (name `^[-a-z0-9]+$`, `primary` flag), configs (scopes `top`, `provider`, `provisioner`, `push`), communicators, guests, hosts, providers, provisioners, pushes, synced folders, and capability tables for guest, host, provider, synced folder.
- Core plugins load from `plugins/*/plugin.rb` and `plugins/*/*/plugin.rb` when `vagrant` is required (`lib/vagrant.rb`), before user plugins.
- Other contracts: Provisioner `configure(root_config)/provision/cleanup`; Communicator `match?/ready?/wait_for_ready/download/upload/execute/sudo/test/reset!`; SyncedFolder `usable?/prepare/enable/disable/cleanup`; Push `push`; Host/Guest `detect?`.
- Installed list = system + user + local state files, deep-merged in that order, sorted by name. System plugins cannot be uninstalled.
- Load: `require` entry point or gem name (retry with `-` -> `/`); failure is `PluginLoadError`.
- Env: `VAGRANT_NO_PLUGINS`, `VAGRANT_DISABLE_PLUGIN_INIT`, `VAGRANT_INSTALL_LOCAL_PLUGINS`.
- `plugins.json`: `{"version":"1","installed":{"<name>":{ruby_version,vagrant_version,gem_version,require,sources,installed_gem_version,env_local}}}`; optional `sources`; V0 (array) is upgraded.
- Bundler resolves gems and caches solutions in `bundler/{global,local}.sol` (`{dependencies,checksum,vagrant_version}`). Both go under the **project** `.vagrant/bundler/` when there is one, else `<home>/bundler/`.

**Go:** built-ins register via an explicit ordered `Register(Registrar)` (no `init()` ordering). Third-party plugins need a protocol (out-of-process RPC is the natural fit); Ruby gems cannot be loaded. Drop `bundler.rb`, v1 and solution files.

## 12. Triggers
**Files:** `plugin/v2/trigger.rb`, `action/builtin/trigger.rb`, wiring in `action/builder.rb` and `cli.rb`; config in `plugins/kernel_v2/config/{trigger,vm_trigger}.rb`.

- `before`/`after` lists. Defaults: `type=:action` (also `:command`, `:hook`), `on_error=:halt`, `exit_codes=[0]`. Same-id triggers merge across config layers.
- Fire points:
  - `:command` around CLI command execution (no `after` if it raises).
  - `:action` around a named middleware class.
  - `:hook` around hook and action names.
  - `:all` (minus `ignore`) around the raw machine action, once per env; its `after` is wrapped in `delayed`.
- Note: a per-class `after :action` is inserted **right after** that middleware, so it fires when the middleware passes control on, not when the chain unwinds.
- `only_on`: Regexp matches the machine name. For a String, `o.match(name)` uses the *machine name as the pattern* against the string (so `only_on: "web2"` also matches machine `web`; from reading).
- Execution order per trigger: name, `info`, `warn`, `abort`, `run`, `run_remote`, `ruby`. So `abort` pre-empts the rest.
- `run`: inline on non-Windows is shell-split, no shell; Windows uses PowerShell; script paths are relative to `root_path`. Bad exit code or error: `halt` re-raises, `continue` warns.
- `run_remote`: needs a machine in state `:running`; uses the shell provisioner.
- `abort`: serial = `Process.exit!` (no cleanup or recovery); in a parallel batch = end that thread and exit with the code after the batch.
- Disabled entirely if the `vagrant-triggers` plugin is installed (drop).

**Go:** replace `exit!` and thread-kill with an `AbortError{Code}` that skips remaining work but releases locks.

## 13. CLI, command targeting, batch
**Files:** `cli.rb`, `alias.rb`, `plugin/v2/command.rb`, `batch_action.rb`, `bin/vagrant`.

- `bin`: handles `--version`, `--debug`, `--timestamp`, UI flags; `box list` and `plugin ...` skip the project Vagrantfile and plugins; args after `--` pass through.
- `CLI` loads the Vagrantfile (for triggers) on every command. Unknown subcommand: try aliases (`name = cmd`; `!` prefix = shell exec; `#` comments), else help and exit 1.
- **`with_target_vms`:** names not in the index require a local env (`NoEnvironmentError`); `/regex/` selects by name; a name found in the index resolves through that entry's own environment (stale path deletes the entry); `single_target` falls back to the primary (`MultiVMTargetRequired`); `reverse` for teardown; recover missing index entries; after the block call `state` to refresh the index.
- **Batch:** one batch at a time per env (non-reentrant mutex). Parallel only if allowed, not `VAGRANT_NO_PARALLEL`, more than one action, and **every** provider is `parallel`.
  - Parallel: all run to completion; failures aggregate into `BatchMultiError` (other errors include backtrace).
  - Serial: first error propagates immediately with its original type; the rest do not run.
  - Forked children exit with their own status (Ruby-only; drop).

**Go:** one goroutine per machine, `sync.WaitGroup`, collect errors (do **not** cancel siblings in parallel mode). Serialize UI output; make the machine cache and env locks concurrency-safe.

## 14. Errors and exit codes
**Files:** `errors.rb`, `bin/vagrant`.

- `VagrantError{extra_data, key, namespace="vagrant.errors"}`; message = i18n `namespace.key` interpolated with `extra_data` (`templates/locales/en.yml`). About 260 direct subclasses.
- `status_code` is **1 for all** of them (no override found in `lib/` or `plugins/`).
- Callers branch on class and `extra_data` (for example downloader code 33), so keep both.

| Case | Exit |
|---|---|
| command returns an integer / non-integer | that value / 0 |
| `VagrantError` | 1; prints message and `error-exit` event with the Ruby class name |
| fallback in `bin` for errors without `status_code` | 255 (all `VagrantError`s define it) |
| non-Vagrant exception | re-raised (Ruby default) |
| no or unknown command; Interrupt in a command | 1 |
| SIGINT outside actions, or second SIGINT | abort |
| invalid `VAGRANT_LOG` | 1 |
| auto-install of local plugins (`exit(-1)`) | 255 |
| trigger `abort` | configured code |
| `ssh` / `ssh -c` | child's status (command plugins; not verified here) |

**Go:** `type Error struct{Code string; Data map[string]any; Cause error}` with sentinel codes, an embedded message catalog, and a fixed table of legacy class names (`Vagrant::Errors::X`) for machine-readable compatibility. Only `main` calls `os.Exit`.

## 15. UI and machine-readable output
**Files:** `ui.rb`, `util/{safe_puts,credential_scrubber,logging_formatter}.rb`.

- Methods: `ask, detail, warn, error, info, output, success, report_progress, clear_line, machine, rewriting`.
- Selection: default `Colored`; `Basic` if `--no-color`, `VAGRANT_NO_COLOR`, no colour support or non-TTY; `--color`/`VAGRANT_FORCE_COLOR`; `--machine-readable`; `--no-tty` (NonInteractive). Later in this list wins.
- `Prefixed`: `==> name: ` for info-like calls; `detail`/`ask` replace `==> ` with four spaces (name kept); every line prefixed. Bold except `detail`.
- `error` goes to stderr (or `channel: :error`). `ask` raises `UIExpectsTTY` when non-interactive (`Basic` allows non-TTY stdin on Windows).
- **Machine format:** `unix_ts,target,type,data...`; `,` -> `%!(VAGRANT_COMMA)`, newline -> `\n`, CR -> `\r`. UI calls become type `ui` with data `method,message`.
- Core events: `metadata,provider`, `action,<name>,start|end`, `cli-command`, `error-exit`. Commands add `state*`, `box-*`, `provider-name`, etc.
- Secrets registered via `CredentialScrubber.sensitive` are replaced by `*****` in UI and logs; URL userinfo is scrubbed where `scrub` is used.
- Broken pipe is swallowed.
- Logging: `VAGRANT_LOG`, `VAGRANT_LOG_FILE`, `VAGRANT_LOG_TIMESTAMP` (stderr by default).

**Go:** one `UI` interface; a single writer behind a mutex; prefix as a decorator; `log/slog` for logs. Drop the thread wrappers (Ruby trap-context workaround).

## 16. Locking and concurrency

| Lock | Mechanism | Notes |
|---|---|---|
| env lock `data/lock.<name>.lock` | non-blocking flock; `retry` polls 200 ms | reentrant per `Environment`; file deleted after release |
| `dotlock` | same, retrying | guards open and delete of other lock files |
| names used | `machine-action-<md5>`, `fpcollision`; plugins: `machine-snapshot-stack`, `docker-*`, `compose`, `nfs-export` | |
| `machine-index/index.lock` | blocking flock | plus in-process monitor |
| `machine-index/<uuid>.lock` | non-blocking flock | held across get...release |
| `tmp/box<sha1>.lock` | `FileMutex` non-blocking | `VagrantLocked` |
| BoxCollection | in-process monitor only | |
| HandleBox | in-process mutex per box name | |
| batch | mutex | |

- **Race (from reading):** env lock files are opened under `dotlock` but flocked outside it, so a release can unlink the file in between and two processes each hold "the lock".

**Go:** a `flock` wrapper (`flock` / `LockFileEx`, for example `gofrs/flock`) layered over an in-process mutex keyed by path. Do not delete lock files (or lock-then-verify inode). Windows cannot delete open files.

## 17. On-disk layout

### `VAGRANT_HOME` (default `~/.vagrant.d`)

| Path | Content |
|---|---|
| `setup_version` | `1.5`; `1.1` triggers upgrade; lexically greater is `HomeDirectoryLaterVersion`; anything else `UnknownVersion` |
| `insecure_private_key` | legacy default key |
| `insecure_private_keys/vagrant.key.*` | default keys, mode 0600 |
| `aliases` | `keyword = command` lines |
| `Vagrantfile` | optional user layer |
| `rgloader/loader.rb` | Ruby-only |
| `plugins.json` | user plugins |
| `gems/<ruby ver>/` | plugin gems |
| `bundler/*.sol` | only when no project env |
| `boxes/<name>/metadata_url` | catalog URL, plain text |
| `boxes/<name>/<ver>/[<arch>/]<provider>/` | `metadata.json`, optional `Vagrantfile`, disks, `box_update_check` |
| `data/machine-index/` | `index`, `index.lock`, `<uuid>.lock` |
| `data/lock.<name>.lock` | env locks |
| `data/fp-leases/<ip_with_underscores>_<port>` | epoch seconds; 60 s TTL |
| `data/checkpoint_signature`, `checkpoint_cache` | update check |
| `data/` (plugins) | `vagrant_login_token`, `docker-host/Vagrantfile`, `*_warning` markers |
| `tmp/` | `box<sha1(url)>`, `vagrant-box-add-temp-*`, `vagrant-package-*` |

### `.vagrant/` (project)

| Path | Content |
|---|---|
| `plugins.json`, `plugins/gems/<ruby ver>/`, `bundler/{local,global}.sol` | local plugins |
| `rgloader/loader.rb` | Ruby-only |
| `machines/<name>/<provider>/id` | provider's machine id |
| `.../index_uuid` | 32-hex global index key |
| `.../creator_uid` | process uid |
| `.../vagrant_cwd` | project path at last action |
| `.../private_key` | generated SSH key |
| `.../box_meta` | `{name,version,provider,directory}` (`directory` relative to home; written by `plugins/commands/up`) |
| `.../synced_folders` | JSON (section 8) |
| `.../action_provision` | `1.5:<id>` |
| `.../action_cloud_init` | `<id>` |
| `.../action_cloud_init_iso` | `<sha256>:<path>` |
| `.../disk_meta` | JSON from `configure_disks` |
| plugin-owned | `action_set_name`, `action_configure`, `docker_build_image`, `host_machine_sfid`, `chef_node_name`, `Virtual Hard Disks/`, container marker files |

**V1 upgrade:** a `.vagrant` *file* holding JSON `{"active":{name:id}}` is renamed `.vagrant.v1.<epoch>` and becomes `machines/<name>/virtualbox/id`. Empty file: delete. Bad JSON: `DotfileUpgradeJSONError`.

**Path case:** `fs_real_path` corrects case on case-insensitive filesystems and upcases the Windows drive letter. Index dedupe and lock hashes compare path **strings**, so Go must normalize identically.

## 18. `util/` (51 files)
Keep = port the logic. Stdlib = replace with Go standard library (or `golang.org/x`). Drop = not needed.

| File | Purpose | Verdict |
|---|---|---|
| `ansi_escape_code_remover` | strip ANSI | Keep (regexp) |
| `busy` | stacked SIGINT callbacks | Stdlib (`os/signal`) |
| `caps` | rebuild ISO only if source changed | Keep |
| `checkpoint_client` | version and alert phone-home | Drop |
| `command_deprecation` | deprecation decorator | Drop |
| `counter` | thread-safe counter | Stdlib (`sync/atomic`) |
| `credential_scrubber` | mask secrets | Keep |
| `curl_helper` | parse curl progress and redirects | Drop with curl (keep redirect notice) |
| `deep_merge` | nested map merge | Keep (tiny) |
| `directory` | any file newer than T | Stdlib (`filepath.WalkDir`) |
| `downloader` | curl wrapper: auth from URL, resume, checksums, TLS options, raw extra args; exit 33 retries without resume, `(416)` ignored | Keep interface; `net/http`. `box_extra_download_options` are curl flags: map them or keep curl |
| `env` | run with pre-Bundler env | Drop |
| `experimental` | `VAGRANT_EXPERIMENTAL` flags | Keep (tiny) |
| `file_checksum` | md5/sha1/256/384/512 | Stdlib (`crypto/*`) |
| `file_mode` | octal mode string | Stdlib (`fs.FileMode`) |
| `file_mutex` | flock mutex | Keep (flock library) |
| `guest_hosts` | edit guest `/etc/hosts` | Keep (with guests) |
| `guest_inspection` | detect systemd, netplan, nmcli... | Keep (with guests) |
| `guest_networks` | NetworkManager config | Keep (with guests) |
| `hash_with_indifferent_access` | symbol/string keys | Drop |
| `install_cli_autocomplete` | shell rc blocks | Keep if `autocomplete` is ported |
| `io` | non-blocking pipe read | Drop (goroutines) |
| `ipv4_interfaces` | list IPv4 NICs | Stdlib (`net.Interfaces`) |
| `is_port_open` | 100 ms connect | Stdlib (`net.DialTimeout`) |
| `keypair` | RSA 2048, Ed25519, ECDSA; OpenSSH public key | Stdlib (`crypto/*`, `x/crypto/ssh`) |
| `line_buffer` | line splitting, 5000-char cap, flush on close | Stdlib plus small wrapper |
| `line_ending_helpers` | dos2unix; no user found | Drop |
| `logging_formatter` | scrubbing log formatters | Stdlib (`log/slog` handler) |
| `map_command_options` | map to `--flag value` | Keep (tiny) |
| `mime` | multipart for cloud-init | Stdlib (`mime/multipart`); keep output shape |
| `network_ip` | network address | Stdlib (`net/netip`) |
| `numeric` | size string parsing | Keep |
| `platform` | OS, arch, WSL, Cygwin/MSYS, admin, Hyper-V, path conversion, real path | Keep a trimmed subset (`runtime`); keep WSL and real-path logic |
| `powershell` | locate `pwsh`/`powershell` and run | Keep |
| `presence` | blank check | Drop |
| `retryable` | retry with sleep | Keep (tiny) |
| `safe_chdir` | mutexed chdir | Drop (`cmd.Dir`; never chdir) |
| `safe_env` | guarded ENV mutation | Drop |
| `safe_exec` | exec with fallbacks | Stdlib (`syscall.Exec`; on Windows spawn and forward exit code) |
| `safe_puts` | ignore EPIPE | Drop (handle in UI writer) |
| `scoped_hash_override` | `scope__key` overrides | Keep |
| `shell_quote` | quote for shell | Keep |
| `silence_warnings` | hide Ruby warnings | Drop |
| `ssh` | key permission check; build system `ssh` argv; exec or subprocess; reject PuTTY plink | Keep |
| `stacked_proc_runner` | chain config procs | Drop |
| `string_block_editor` | `# VAGRANT-BEGIN/END:` blocks (NFS exports) | Keep (format must match) |
| `subprocess` | spawn, stream, timeout, detach, env cleanup | Stdlib (`os/exec` with `context`); keep original-env restore for packaged builds |
| `template_renderer` | ERB over `templates/` | Stdlib (`text/template`); templates must be rewritten |
| `uploader` | curl upload | Stdlib (`net/http`) |
| `which` | PATH and PATHEXT lookup, optional original PATH | Stdlib (`exec.LookPath`) plus original-PATH option |
| `windows_path` | 8.3 to long name | Stdlib (`x/sys/windows`) |

**`ssh` argv to reproduce:** `-p`, `-o LogLevel=FATAL` default, `Compression`, `DSAAuthentication`, `IdentitiesOnly` (not in plain mode or Solaris), host-key checking off with `/dev/null` unless `verify_host_key`, `+ssh-rsa` algorithms unless disabled, `-i` per key (`%` escaped via `-o IdentityFile=`), X11, `-F`, `ProxyCommand`, `SendEnv`, `ForwardAgent`, extra args, `user@host` first. `VAGRANT_PREFER_SYSTEM_BIN` other than `0` prefers the original-PATH `ssh`.
**Required external tools:** `bsdtar`, `curl`, `ssh` (warned only when not in the installer).

## 19. Remaining files

| File | Role | Go |
|---|---|---|
| `patches/*` (log4r, net-ssh, rubygems, timeout_error, fake_ftp, builder/mkmf) | Ruby and gem workarounds | Drop all |
| `plugin/v1/*`, `config/v1*` | legacy plugin and config API (used by `plugins/kernel_v1`) | Drop unless V1 Vagrantfiles are supported |
| `bundler.rb` | gem resolution | Drop |
| `version.rb` | reads `version.txt` | build-time `-ldflags` |
| `util.rb`, `plugin.rb`, `config.rb`, `action.rb` | autoload tables and box action stacks | packages |

Also used by Vagrantfiles (`lib/vagrant.rb`): `Vagrant.configure`, `require_version`, `version?`, `has_plugin?`, `require_plugin` (no-op warning).

## 20. Not verified
- kernel_v2 per-namespace merge and validation rules.
- Positions of plugin-registered hooks (for example `StoreBoxMetadata`) within action chains.
- Behaviour of individual command plugins beyond what is cited.
- All "(from reading)" items: confirm with a test against Ruby Vagrant before relying on them.
