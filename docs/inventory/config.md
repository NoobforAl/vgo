# Vagrant configuration inventory (for vgo)

Source: read-only checkout `vagrant/` of HashiCorp Vagrant (MIT). All paths below
are relative to that checkout. Facts come from the Ruby source (docs where
said). "unknown" means not verified.

## 0. How to read this

**Types.** Vagrant config is plain `attr_accessor`s. A type is enforced only where
a validation is listed; otherwise the type shown is what the code expects.

**Unset.** Unset is a sentinel (`UNSET_VALUE`), distinct from `nil`. Explicit
`nil` counts as set and overrides an earlier layer. "->" below means "value
assigned at `finalize!` when still unset".

**Merge codes.**

| Code | Meaning |
|---|---|
| R | Replace if set. Generic `Config#merge` (`lib/vagrant/plugin/v2/config.rb:49-72`): the later object's non-unset instance variables win. Arrays and Hashes are replaced, never deep-merged. |
| R! | R, but the value is preset (not unset) in `initialize`, so a later object overwrites the earlier one **even if it never mentioned the key** |
| other | Custom, described in place |

**Status** (a proposal from this inventory, not an existing decision). Every
"P*n*" key is meant to be parsed, merged, finalized and validated in Phase 2;
*n* is the phase where it takes effect. `B` = box management, which is phase 4 in
`PLAN.md`. `X` = proposed exclusion, reason given.

**Providers.** "any" unless stated.

---

## 1. Loading, layering, top-level calls

### 1.1 Finding files
Sources: `lib/vagrant/environment.rb:91-115, 507-522, 791-803, 1137-1145`.

- Project root: walk up from cwd (`VAGRANT_CWD` overrides) until a Vagrantfile is found.
- Names tried: `Vagrantfile`, then `vagrantfile`. `VAGRANT_VAGRANTFILE` replaces both with one name.
- User file: same names in the Vagrant home directory (`VAGRANT_HOME`, documented default `~/.vagrant.d`).
- Box file: same names in the box directory (`lib/vagrant/vagrantfile.rb:205, 311-318`).
- A Vagrantfile is executed with `Kernel.load` (arbitrary Ruby). `.vagrantplugins` in the root is also `load`ed (`environment.rb:170-173`); vgo: X (arbitrary Ruby).

### 1.2 Layer order (`lib/vagrant/vagrantfile.rb:117-265`)

Environment level (machine list, `config.vagrant`): `[home, root]`.

Per machine, lowest precedence first:

1. **box** Vagrantfile (prepended)
2. **home**
3. **root** (project)
4. **sub-machine**: all `config.vm.define` blocks for this name
5. **provider overrides**: every `config.vm.provider NAME do |v, override|` block for the active provider

Details:
- If home and root are the same file, home is dropped (`config/loader.rb:107-117`).
- Within one file, several `Vagrant.configure` blocks merge in order of appearance (`config.rb:38-61`).
- The box file is used only if the box is found locally (by name, version, architecture, and the provider's box formats). `config.vm.ignore_box_vagrantfile` skips it.
- If the box layer or an override layer changes `vm.box` or `vm.box_version`, lookup and load are repeated (recursive, `vagrantfile.rb:229-235`). If no box is found, it retries with the initial values (`244-250`).
- An existing machine looks up the box recorded in `<data_dir>/box_meta` (`186-193`).
- Each merged result is finalized once after all layers; finalize never runs between layers.
- Overrides are taken only from provider blocks with exactly two parameters (`vm.rb:378-380`). They load after sub-machine config, so an override beats a sub-machine setting.

### 1.3 v1 and v2
Sources: `config.rb:21-30`, `config/loader.rb:157-183`, `plugins/kernel_v1/`.

- `Vagrant.configure("1")`, `Vagrant.configure` with `"2"`, and `Vagrant::Config.run` (which defaults to `"1"`) are accepted. A v1 block is loaded with v1 classes, upgraded to v2, then merged like any layer. Upgrade produces warnings/errors.
- v1 mapping: `vm.forward_port g,h` -> `network :forwarded_port` (with `virtualbox__adapter`, `virtualbox__protocol`); `share_folder name,guest,host` -> `synced_folder` (id `v-root` becomes `vagrant-root`); `vm.network :hostonly/:bridged` -> `private_network`/`public_network`; `vm.host_name` -> `vm.hostname`; `vm.auto_port_range` -> `usable_port_range`; `vm.boot_mode` -> `virtualbox.gui`; `vm.customize` -> `virtualbox.customize` (warns); `define` keeps `config_version "1"`; also `ssh`, `nfs`, `package`, `vagrant.host`.
- **vgo: X for general v1** (legacy 1.0 syntax), **but one v1 file must be recognised**: `vagrant package` writes this into boxes (`templates/package_Vagrantfile.erb`, used by the VirtualBox and Hyper-V package actions):

```ruby
Vagrant::Config.run do |config|
  # ...comment...
  config.vm.base_mac = "080027XXXXXX"
end

# Load include vagrant file if it exists after the auto-generated
# so it can override any of the settings
include_vagrantfile = File.expand_path("../include/_Vagrantfile", __FILE__)
load include_vagrantfile if File.exist?(include_vagrantfile)
```

It contains v1 syntax, a local variable, `File.expand_path`, `load` and a modifier `if`. A strict v2 subset parser rejects it, so such boxes would not load. P2: match this template exactly (and parse `include/_Vagrantfile` with the normal parser). How many public boxes ship other Ruby: unknown.

### 1.4 Multi-machine
Sources: `vm.rb:439-456, 575, 1037-1043`, `vm_subvm.rb`, `vagrantfile.rb:271-307`, `plugins/commands/up/command.rb:65-76`, `plugin/v2/command.rb:185-232`.

| Item | Behaviour |
|---|---|
| `config.vm.define name, opts do \|m\|` | name -> symbol. Redefinition: blocks appended, options merged (later wins). Block is optional. |
| no `define` at all | finalize defines machine `default` |
| machine order | first-definition order |
| name validation | must not contain `[ ] { } /` |
| `primary:` | With one machine, it is primary. Else first machine with truthy `primary`; else none. More than one primary is **not** rejected (docs say only one allowed). |
| `autostart:` | default true. `vagrant up` with no names starts autostart machines; if `autostart` is given and all are false, nothing starts. |
| `config_version:` | default `"2"` |
| single-target commands | with several machines and no name: primary, else error |
| CLI `/regex/` names | match machine names |
| ordering | top-level config (e.g. provisioners) comes before sub-machine config, whatever the file order: A, define{B}, C runs A, C, B |

Status: P2 (parse/merge), P5 (behaviour). The nested block takes all of `config.*`.

### 1.5 Top-level calls and environment

| Construct | Behaviour | Source | Status |
|---|---|---|---|
| `Vagrant.require_version(*reqs)` | RubyGems requirement strings; raises at load time if unmet. Runs in any layer file. | `lib/vagrant.rb:304-317` | P2. vgo must decide which version number it compares against (open). |
| `Vagrant.version?(*reqs)` | boolean, used in `if` | `vagrant.rb:287-290` | X (needs conditionals) |
| `Vagrant.has_plugin?(name, ver=nil)` | boolean, used in `if` | `vagrant.rb:229-240` | X (same) |
| `Vagrant.require_plugin` | deprecated, prints warning only | `vagrant.rb:275-279` | accept, warn |
| `ENV[...]` | plain Ruby | - | X |

Config-affecting env vars: `VAGRANT_CWD`, `VAGRANT_VAGRANTFILE`, `VAGRANT_HOME`, `VAGRANT_DOTFILE_PATH`, `VAGRANT_DEFAULT_PROVIDER`, `VAGRANT_PREFERRED_PROVIDERS`, `VAGRANT_BOX_UPDATE_CHECK_DISABLE`, `VAGRANT_DISABLE_VBOXSYMLINKCREATE`, `ATLAS_TOKEN`.

### 1.6 Unknown keys and validation timing
- Unknown namespace or attribute never fails at load. A `DummyConfig` absorbs it and the error appears at validation ("bad field"/"bad key") (`v2/root.rb:28-43, 91-95`; `plugin/v2/config.rb:76-101`).
- Validation is per machine, in the `ConfigValidate` action and `vagrant validate` (`--ignore-provider` skips provider validation).
- A `provider` block for a provider whose plugin is absent is **silently ignored** (`vm.rb:625-626`). An unknown provisioner type is a validation error; an unknown push strategy gets a dummy config.

---

## 2. `config.vm.*`
Source: `plugins/kernel_v2/config/vm.rb` (init 65-112, merge 121-261, finalize 509-691, validate 743-1058).

### 2.1 Scalar keys

| Key | Type | Default (unset ->) | Validation | Merge | Providers | Status |
|---|---|---|---|---|---|---|
| `box` | string | nil | required unless `clone` or provider `box_optional` (docker); not empty; exclusive with `clone` | R | any | B |
| `box_version` | string (comma-separated constraints) | nil | each part a valid RubyGems requirement | R | any | B |
| `box_url` | string or array | nil; else wrapped in array | - | R | any | B |
| `box_server_url` | string | nil (no initializer) | - | R | any | B |
| `box_architecture` | string or `:auto` | `:auto` (non-nil non-auto -> string) | - | R | any | B |
| `box_check_update` | bool | true unless `VAGRANT_BOX_UPDATE_CHECK_DISABLE` is non-blank | - | R | any | B |
| `ignore_box_vagrantfile` | bool | false | - | R | any | P2 |
| `box_download_ca_cert` | path | nil | file exists (relative to root) | R | any | B |
| `box_download_ca_path` | path | nil | directory exists | R | any | B |
| `box_download_checksum` | string | `""` (also if nil) | must be blank when type unset, non-blank when type set | R | any | B |
| `box_download_checksum_type` | string/symbol | nil; else symbol | see above | R | any | B |
| `box_download_client_cert` | path | nil | - | R | any | B |
| `box_download_disable_ssl_revoke_best_effort` | bool | false | - | R | any | B |
| `box_download_insecure` | bool | false | - | R | any | B |
| `box_download_location_trusted` | bool | false | - | R | any | B |
| `box_download_options` | hash | `{}` | must be hash; every truthy value must convert to a `--key` option | R | any | B |
| `box_extra_download_options` | array, read-only | computed from `box_download_options` | - | computed | any | B |
| `base_mac` | string | nil | - | R | VirtualBox/Hyper-V boxes | P5, P7 |
| `base_address` | string | nil | - | R | consumer unknown | P5 |
| `clone` | string (undocumented here) | nil | exclusive with `box` | R | unknown | X (clone-from-box not in scope; revisit) |
| `boot_timeout` | int seconds | 300 | - | R | any | P5 |
| `graceful_halt_timeout` | int seconds | 60 | - | R | any | P5 |
| `communicator` | symbol | nil -> treated as `:ssh` at runtime (`machine.rb` `communicate`) | must be a registered communicator (at use) | R | any | P5 (`ssh`), P9 (`winrm`, `winssh`) |
| `guest` | symbol | nil (autodetect) | - | R | any | P5 |
| `hostname` (alias `host_name`) | string | nil; else `to_s` | `^[a-z0-9][-.a-z0-9]*$`, case-insensitive | R | any | P6 |
| `allow_hosts_modification` | bool | true | must be bool | R | any | P6 |
| `allow_fstab_modification` | bool | resolved in **validate**: false if any used synced-folder impl says so, else true | must be bool | R | any | P6 |
| `allowed_synced_folder_types` | symbol/array | nil; else array of symbols. Restricts and orders the default type | - | R | any | P6 |
| `cloud_init_first_boot_only` | bool | true (`!!value`) | - | R | VirtualBox, Hyper-V | P5 |
| `post_up_message` | string | `""` | - | R | any | P5 |
| `usable_port_range` | range | `2200..2250` | - | R | any | P6 |

### 2.2 `config.vm.network TYPE, **opts` (`vm.rb:328-360`)

Common: `type` -> symbol; `protocol` defaults to `"tcp"` on **every** network; `id` defaults to `"#{host_ip}#{protocol}#{host}"` for forwarded ports and a random UUID otherwise. Stored under key `"<type>-<id>"`.

**Merge:** the same key twice inside one file: option hashes merged. Across layers: `Hash#merge`, the later entry **replaces the whole option set** (no option-level merge), keeping the original position. So forwarded ports override by host_ip+protocol+host or by `id`; private/public networks accumulate unless an explicit `id` is reused.

**Implicit entries added at finalize** (`vm.rb:578-604`), only if that id is absent: `ssh` (guest 22 -> host 2222, host_ip 127.0.0.1, auto_correct true); with `communicator = :winrm` also `winrm` (5985 -> 55985) and `winrm-ssl` (5986 -> 55986). A user entry with the same id replaces the default entirely (no inherited `host_ip`/`auto_correct`).

Validation: type is one of `forwarded_port`, `private_network`, `public_network`; at most one network has `hostname:` and it needs `ip`.

**forwarded_port**

| Option | Type | Default | Validation / notes |
|---|---|---|---|
| `guest`, `host` | int (`to_i` at finalize) | none | both required; 1..65535; host unique per host_ip+protocol |
| `host_ip`, `guest_ip` | string | nil | |
| `protocol` | string | `tcp` | non-tcp skips collision detection |
| `auto_correct` | bool | false (true on implicit entries) | on collision pick from `usable_port_range`, else error |
| `id` | string | see above | |
| `disabled` | bool | false | |
| `virtualbox__adapter` (`adapter`) | int | 1 | VirtualBox |

Sources: `handle_forwarded_port_collisions.rb:94-175`, `virtualbox/model/forwarded_port.rb:50-61`. Status P6.

**private_network / public_network, VirtualBox** (`virtualbox/action/network.rb`). `virtualbox__<k>` overrides `<k>`.

| Option | Applies | Default | Notes |
|---|---|---|---|
| `adapter` | both | next free slot | error when none left |
| `type` | private | inferred `static`/`static6` from `ip`, else `static`; `dhcp` | when `type` is given and not dhcp, `ip` is required |
| `ip` | both | dhcp private: matching host-only adapter's IP or `192.168.56.1`; public: absent means DHCP | ending `.1`/`:1` warns (non-dhcp private); validated against allowed host-only ranges |
| `netmask` | both | `255.255.255.0` (IPv6: 64) | |
| `adapter_ip` | private | network address \| 1 | |
| `dhcp_ip`, `dhcp_lower`, `dhcp_upper` | private dhcp | \|2, \|3, last usable | |
| `name` | private | nil | host-only interface name; error if not found |
| `auto_config` | both | true | configure inside guest |
| `mac`, `nic_type` | both | nil | |
| `virtualbox__intnet` | private only | nil | true -> `"intnet"`, or a name; validation error on other types |
| `bridge` | public | nil (prompt if more than one) | string or array |
| `use_dhcp_assigned_default_route` | public dhcp | false | |
| `hostname` | any | false | see validation above |

Status P6.

**Hyper-V:** only `bridge` (switch name or id) is read from public/private networks (`hyperv/action/configure.rb:17-63`); with no match it picks the only switch or prompts. Status P8.

**Docker** (`docker/action/prepare_networks.rb`, `connect_networks.rb`): `type` (`dhcp`), `ip`, `ip6`, `alias`, `subnet`, `netmask` (24/64), `name` (existing network), `bridge` (public; creates macvlan), `docker_network__<flag>` (passed to `docker network create`, e.g. `gateway`, `ip_range`, `internal`). Status P8.

### 2.3 `config.vm.synced_folder host, guest=nil, **opts` (`vm.rb:275-310`)

Entry name = `name:` if given, else the raw guest string. `guestpath` has one trailing `/` removed; backslashes in `host` become `/` on Windows; `disabled` is set to false on every call unless given; `nfs: true` -> `type: :nfs`.

**Merge:** per entry name, **option-level** hash merge (inside a file and across layers). Because `disabled`, `hostpath`, `guestpath` are always written, a later call re-enables a disabled folder unless it repeats `disabled: true`.

**Implicit entry:** `"." -> /vagrant` added at finalize unless some entry has literal hostpath `"."` or an entry is named `/vagrant`.

**Type when unset:** highest-priority usable implementation: virtualbox 10, docker 10, smb 7, nfs 5, rsync 5; restricted by `allowed_synced_folder_types` (`mixin_synced_folders.rb:16-45`). `<type>__<opt>` overrides `<opt>` for the chosen type.

Validation (skipped for disabled): guest path absolute (or `x:` prefix); no duplicate guest paths; guest path or name required; host dir exists unless `create`; NFS rejects `owner`/`group` unless `nfs__quiet`; `mount_options` is an array; `type` registered. On WSL, host paths outside DrvFs are errors for some types.

| Option | Type | Default | Impl | Status |
|---|---|---|---|---|
| `type` | symbol | see above | all | P6 |
| `disabled` | bool | false | all | P6 |
| `create` | bool | false | all | P6 |
| `id` | string | entry name | all | P6 |
| `owner`, `group` | string/int | SSH user | vbox, smb, rsync | P6 |
| `mount_options` | array | impl-specific | vbox, nfs, smb | P6 |
| `hostpath_exact` | bool | false (path is expanded) | all | P6 |
| `automount` | bool | false | virtualbox | P6 |
| `SharedFoldersEnableSymlinksCreate` | bool | true (false if env var set) | virtualbox | P6 |
| `transient` | bool | managed by Vagrant (v1 legacy) | virtualbox | X (internal) |
| `rsync__args` | array | `--verbose --archive --delete -z --copy-links` (plus chmod/perm/owner flags added) | rsync | P6 |
| `rsync__exclude` | string/array | `.vagrant/` always added | rsync | P6 |
| `rsync__auto` | bool | true | rsync (`rsync-auto`) | P6 |
| `rsync__chown` | bool | unset means chown (exact test: unknown) | rsync | P6 |
| `rsync__rsync_ownership` | bool | false | rsync | P6 |
| `rsync__rsync_path` | string | guest capability | rsync | P6 |
| `rsync__verbose` | bool | off; **presence** of the key enables output | rsync | P6 |
| `nfs_version` | int/string | 3 | nfs | P6 |
| `nfs_udp` | bool | true unless version 4; udp with v4 rejected | nfs | P6 |
| `nfs_export` | bool | true | nfs | P6 |
| `map_uid`, `map_gid` | id, `:auto`, nil | `config.nfs.*` | nfs | P6 |
| `linux__nfs_options`, `bsd__nfs_options` | array | host-specific (unknown) | nfs hosts | P6 (linux), X for BSD unless BSD host supported |
| `nfs__quiet` | bool | false | nfs | P6 |
| `smb_username`, `smb_password`, `smb_host` | string | prompted / auto | smb | P6 |
| `smb_id` | string | generated | smb | P6 |
| `docker_consistency` | string | nil | docker | P8 |
| `ignore` | bool | false | docker | P8 |

Related namespaces: `config.nfs` (`synced_folders/nfs/config.rb`): `functional` true, `map_uid` `:auto`, `map_gid` `:auto`, `verify_installed` true; R; P6. `config.smb` (`smb/config.rb`): `functional` true; R; P6. Hyper-V registers no synced folder type (uses smb/others).

### 2.4 `config.vm.provider NAME do |v, override| end` (`vm.rb:365-382, 615-662`)

- Blocks are collected per name; **concatenated** across layers. At finalize each block runs on a fresh provider config and the results are merged in order with that class's `merge`.
- Consequence: any attribute preset to a collection is replaced by **each later block, even an untouched one** (R!). See 8.
- Order of first `provider` calls is the preference list for default-provider selection (`environment.rb:330-460`): `VAGRANT_DEFAULT_PROVIDER` (forced) > usable and preferred and listed > usable and listed > preferred > priority (virtualbox 6, docker 5 but only if listed, hyperv 4). `--provider` and existing machines take precedence (in the command layer).
- Short form `provider :virtualbox` without block only affects preference.

### 2.5 `config.vm.provision` (`vm.rb:384-427`, `vm_provisioner.rb`)

Forms: `provision "shell", opts` (unnamed; type = first argument) or `provision "name", type: "shell", opts`. Block form passes the provisioner config. `config.vm.provision "x"` + later same name in the same object reuses it (type/before/after of the first call stick).

| Option | Type | Default | Validation |
|---|---|---|---|
| name (1st arg with `type:`) | symbol | nil (id is random) | |
| `type` | symbol | 1st arg | must be a known provisioner |
| `run` | `"once"`, `"always"`, `"never"` | nil = once | not validated |
| `before`, `after` | provisioner name (string), `:each`, `:all` | nil | not both; name must exist; target must not itself have before/after |
| `preserve_order` | bool | false | |
| `communicator_required` | bool | true | bool |
| `id` | deprecated, replaces name | | warns |

**Merge** across layers (`vm.rb:218-240`): matched by name only. Configs merge with the type's `merge` (R plus exceptions); `run` = later || earlier; `before`/`after`/others from the later. The merged item moves to the **later** position unless the later definition has `preserve_order: true`. Unnamed ones only append.

Execution order (`mixin_provisioners.rb:71-138`): plain ones in order, then name-based before/after inserted, then `:each` around every one, then `:all` at the ends. `never` runs only when named by `--provision-with`; `once` is skipped if the machine's sentinel exists (`provision.rb:44-128`). Status P6.

### 2.6 `config.vm.disk TYPE, **opts` (`vm.rb:463-483`, `disk.rb`)

Providers: VirtualBox and Hyper-V capabilities; VirtualBox P5, Hyper-V P8. Docs mark this area as VirtualBox/Hyper-V/VMware.

| Option | Type | Default | Validation |
|---|---|---|---|
| type (arg) | `:disk`, `:dvd`, `:floppy` | `:disk` | one of these; floppy unsupported on VirtualBox |
| `name` | string | primary: `vagrant_primary`, else nil. Characters outside `[A-Za-z0-9_-]` -> `_` | required; unique |
| `size` | int bytes or `"<n>KB\|MB\|GB\|TB"` | nil | required for `:disk`. 1024-based. Non-matching string -> nil. A digit string without unit appears to crash (`numeric.rb:36-53`) |
| `file` | path | nil | string, exists (checked against process cwd); required for dvd; unique |
| `primary` | bool | false | at most one primary `:disk`; not on dvd |
| `disk_ext` | string | set in validate: VirtualBox `vdi` (vdi, vmdk, vhd); Hyper-V `vhdx` (vhd, vhdx) | provider list; downcased |
| `provider__opt: v` or `provider: {..}` | hash | `{}` | warns if no entry for active provider. Hyper-V passes its hash to disk creation (`BlockSizeBytes` accepts sizes); full key list unknown. VirtualBox reads it; effect unknown |

**Merge:** effectively **append only**. The code tries to match by `id`, but `id` is a new random UUID per declaration, so a later layer cannot override a disk; reusing a name is a validation error.

### 2.7 `config.vm.cloud_init TYPE=nil, **opts` (`vm.rb:490-503`, `cloud_init.rb`)

Block form gets the config object. Providers: VirtualBox P5, Hyper-V P8.

| Option | Default | Validation |
|---|---|---|
| type (arg) | `:user_data` | only `:user_data` |
| `content_type` | nil | required: one of `text/cloud-boothook`, `text/cloud-config`, `text/cloud-config-archive`, `text/jinja2`, `text/part-handler`, `text/upstart-job`, `text/x-include-once-url`, `text/x-include-url`, `text/x-shellscript` |
| `path` | nil | string, file exists; exclusive with `inline` |
| `inline` | nil | string |
| `content_disposition_filename` | nil | |

**Merge:** append only (same random-id situation as disks).

---

## 3. Communicators

### 3.1 `config.ssh.*` (`kernel_v2/config/ssh.rb`, `ssh_connect.rb`)

All R. `config.ssh.default` is a second `SSHConnectConfig` (fallback values), merged recursively. Status P5 unless noted.

Resolution at use (`machine.rb:449-530`): provider's `ssh_info` -> `ssh.default.*` fills gaps -> explicit `ssh.*` overrides (`keys_only`, `verify_host_key`, `compression`, `dsa_authentication`, forwarding and retry settings always override). Key: explicit `private_key_path`, else `<data_dir>/private_key`, else default insecure keys (no password).

| Key | Type | Default | Validation |
|---|---|---|---|
| `host` | string | nil | |
| `port` | int | nil (`default.port` = `guest_port`) | |
| `guest_port` | int | 22 | |
| `username` | string | nil (`default.username` = `vagrant`) | |
| `password` | string | nil | |
| `remote_user` | string | `username`, else nil | |
| `private_key_path` | string/array | nil; else array | each file exists |
| `config` | path | nil | exists |
| `insert_key` | bool | true | |
| `keys_only` | bool | true | |
| `key_type` | symbol/string | `:auto` | `auto` or a supported keypair type |
| `verify_host_key` | bool/symbol | `:never` (true -> `:accepts_new_or_local_tunnel`, false -> `:never`, `:very` -> `:accept_new`, `:secure` -> `:always`) | |
| `paranoid` | deprecated | false; if truthy overrides `verify_host_key` | warns |
| `compression` | bool | true | |
| `dsa_authentication` | bool | true | |
| `disable_deprecated_algorithms` | bool | false | |
| `extra_args` | string/array | nil | |
| `connect_timeout` | int s | 15 (`to_i`) | int >= 1 |
| `connect_retries` | int | 5 | int >= 0 |
| `connect_retry_delay` | number s | 2 | number >= 0 |
| `forward_agent`, `forward_x11` | bool | false | |
| `forward_env` | false or array | false | |
| `keep_alive` | bool | true | |
| `proxy_command`, `ssh_command` | string | nil | |
| `pty` | bool | false | |
| `shell` | string | `bash -l` | |
| `sudo_command` | string | `sudo -E -H %c` | |
| `export_command_template` | string | `export %ENV_KEY%="%ENV_VALUE%"` | |

### 3.2 `config.winrm.*` (`communicators/winrm/config.rb`), all R, P9

| Key | Default | Validation |
|---|---|---|
| `username`, `password` | `vagrant` | not nil |
| `host` | nil | |
| `port`, `guest_port` | 5985, or 5986 if transport `:ssl` | not nil |
| `transport` | `:negotiate` (docs also `:ssl`, `:plaintext`) | |
| `max_tries` | 20 | not nil |
| `retry_delay` | 2 | not nil |
| `timeout` | 1800 | not nil |
| `execution_time_limit` | `PT2H` | not nil |
| `ssl_peer_verification` | true | bool |
| `basic_auth_only` | false | bool |
| `codepage` | nil | |

### 3.3 `config.winssh.*` (`communicators/winssh/config.rb`), P9

Inherits every `config.ssh` key (including `default`) with different defaults: `shell` `powershell`; `sudo_command` `%c`; `export_command_template` `$env:%ENV_KEY%="%ENV_VALUE%"`; adds `upload_directory` `C:/Windows/Temp`. `forward_x11` and `pty` accessors are removed. R.

---

## 4. Other namespaces

### 4.1 `config.vagrant.*` (`kernel_v2/config/vagrant.rb`), all R

| Key | Type | Default | Validation | Status |
|---|---|---|---|---|
| `host` | symbol | `:detect` | - | P5 |
| `sensitive` | string/array | nil (values are scrubbed from output) | string or array | P2 |
| `plugins` | string, array or hash `{name => {sources, version, entry_point}}` | `{}` | only those sub-keys | X as Ruby gems (vgo cannot load them); accept and warn; revisit with vgo plugins |

`plugins` is also read before normal use: all machines' configs are loaded and their `plugins` deep-merged (`environment.rb:994-1005`).

### 4.2 Smaller namespaces

| Key | Default | Source | Status |
|---|---|---|---|
| `config.package.name` | nil | `kernel_v2/config/package.rb` | P7 |
| `config.windows.set_work_network` (not nil) | false | `guests/windows/config.rb` | P9 |
| `config.rdp.port`, `search_port`, `username` | 3389, 3389, nil | `commands/rdp/config.rb` | P9 (proposed, with Windows) |
| `config.solaris.suexec_cmd`, `device` (`halt_*` deprecated) | `sudo`, `e1000g` | `guests/solaris/config.rb` | X: guest not in listed phases |
| `config.solaris11.*` | `sudo`, `net` | `guests/solaris11/config.rb` | X: same |
| `config.smartos.suexec_cmd`, `device` | `pfexec`, `e1000g`; **R!** | `guests/smartos/config.rb` | X: same |

### 4.3 Triggers: `config.trigger.before|after(*actions, hash?) do |t|` (`kernel_v2/config/trigger.rb`, `vm_trigger.rb`, `plugin/v2/trigger.rb`). P9

Actions: names (arrays/splat flattened) or `:all`; each gets its own trigger. A trailing hash is the config if no block, else extra options applied after the block. Neither -> error. **Merge: append** (random ids). Sub-machine triggers are added to global ones. The whole namespace is not registered if the `vagrant-triggers` gem is installed.

| Option | Type | Default | Validation |
|---|---|---|---|
| `name`, `info`, `warn` | string | nil | string |
| `on_error` | `:halt`, `:continue` | `:halt` | one of |
| `ignore` | symbol/array | `[]` | only used with `:all` |
| `only_on` | string/regex/array | nil (all guests) | none. String quirk: `only_on_string.match(machine_name)`, i.e. the **machine name is the pattern** |
| `run` | hash of shell options (`inline`, `path`, `args`, ...) | nil; `privileged` false, `powershell_args` `""` | shell validation; warns if `privileged` true or args set |
| `run_remote` | hash of shell options | nil (shell defaults) | shell validation; needs a running guest |
| `exit_codes` | int/array | `[0]` | ints |
| `abort` | int/true | nil (`true` -> 1) | int |
| `type` | `:action`, `:command`, `:hook` | **`:action`** | one of; unknown command only warns |
| `ruby do \|env, machine\|` or `ruby: proc{}` | Ruby | nil | must be a Proc. **X: needs Ruby** |

`:command` fires around CLI subcommands (`cli.rb:66-68`); `:action` around machine actions (`action/builder.rb:322-339`); `:hook` around named hooks (`297-309`). Targets that are Ruby class names (`:"Vagrant::Action::Builtin::GracefulHalt"`) and hook names depend on Vagrant internals: **X**. Plain action names (`:up`, `:destroy`, ...) and `:command` are P9.

### 4.4 Push: `config.push.define NAME, strategy: s do |p| end` (`kernel_v2/config/push.rb`). P9

`strategy` defaults to the name. **Merge:** definitions per name are concatenated; blocks merge in order; a **different strategy discards** the accumulated config.

| Strategy | Keys (default) | Validation | Merge | Status |
|---|---|---|---|---|
| `ftp` (`pushes/ftp/config.rb`) | `host`, `username`, `password` (nil), `passive` (true), `secure` (false), `destination` (`/`), `dir` (`.`), `include`/`exclude` | host, username, destination, dir non-blank | include/exclude unioned | P9 |
| `heroku` | `app` (nil), `dir` (`.`), `git_bin` (`git`), `remote` (`heroku`) | dir, git_bin, remote non-blank | R | P9 |
| `local-exec` | `script`, `inline`, `args` (nil) | exactly one of script/inline; args string/int/array | R | P9 |
| `noop` | none | - | - | X: test stub |
| `atlas` | `address`, `token` (env `ATLAS_TOKEN`), `app`, `dir` (`.`), `vcs` (true), `uploader_path`, `include`/`exclude` | token, app, dir | include/exclude unioned | X: hosted Atlas service, absent from `docs/push` |

---

## 5. Provider configs

### 5.1 VirtualBox (`providers/virtualbox/config.rb`). P5

| Key | Default | Validation | Merge |
|---|---|---|---|
| `gui` | false | | R |
| `name` | nil | | R |
| `linked_clone` | false | | R |
| `linked_clone_snapshot` | nil | | R |
| `check_guest_additions` | true | | R |
| `functional_vboxsf` | true | | R |
| `auto_nat_dns_proxy` | true | | R |
| `default_nic_type` | nil | | R |
| `destroy_unused_network_interfaces` | false | | R |
| `customize([event,] cmd_array)` | event `pre-boot` | event in `pre-import`, `pre-boot`, `post-boot`, `post-comm`; no `:id` in pre-import | **concatenated** |
| `memory=`, `cpus=` | write-only | | appends a `pre-boot` `modifyvm` customization (so later wins by execution order) |
| `network_adapter(slot, type, **opts)` | `{1 => nat}` | | **R!**: only the last provider block's adapter table survives |

Network validation: `virtualbox__intnet` only on private networks. `:id` in command arrays is a placeholder symbol.

### 5.2 Hyper-V (`providers/hyperv/config.rb`). P8

| Key | Default | Validation | Merge |
|---|---|---|---|
| `ip_address_timeout` | 120 | | R |
| `memory`, `maxmemory`, `cpus`, `vmname`, `vlan_id`, `mac` | nil | | R |
| `linked_clone` | false, OR-ed with `differencing_disk` | | R |
| `differencing_disk` | deprecated alias | warns | R |
| `auto_start_action` | `Nothing` | `Nothing`, `StartIfRunning`, `Start` | R |
| `auto_stop_action` | `ShutDown` | `ShutDown`, `TurnOff`, `Save` | R |
| `enable_virtualization_extensions` | false | | R |
| `enable_automatic_checkpoints` | false (`!!`) | | R |
| `enable_checkpoints` | true; forced true if automatic checkpoints | | R |
| `enable_enhanced_session_mode` | false | | R |
| `vm_integration_services` | `{}` | hash with bool values | **R!** |

### 5.3 Docker (`providers/docker/config.rb`). P8. `box_optional`; not selected by default unless listed

| Key | Default | Validation | Merge |
|---|---|---|---|
| `image` | nil | exactly one of image, build_dir, git_repo | setting one of the three clears the others |
| `build_dir` | nil | directory | same |
| `git_repo` | nil | git URL pattern | same |
| `dockerfile` | nil | | R |
| `build_args` | `[]` | | **R!** |
| `cmd` | `[]` | | R |
| `create_args` | `[]` | array | R |
| `env` | `{}` | | hash merge |
| `expose` | `[]` | | concatenated, uniq |
| `link("name:alias")` | `[]` | `a:b` form | concatenated |
| `ports` | `[]` | | R |
| `volumes` | `[]` | | **R!** |
| `name` | nil | | R |
| `has_ssh` | false | | R |
| `privileged` | false | | R |
| `pull` | false | | R |
| `remains_running` | true | | R |
| `stop_timeout` | 1 | | R |
| `compose` | false | not with `force_host_vm` | R |
| `compose_configuration` | `{}` (keys stringified) | hash | **R!** |
| `force_host_vm` | true only on hosts other than Linux, macOS, Windows | | R |
| `vagrant_machine` | nil (symbol) | | R |
| `vagrant_vagrantfile` | nil | file exists | R |
| `host_vm_build_dir_options` | nil | | R |
| `auth_server` | nil | | R |
| `email`, `username`, `password` | `""` | | R |

`vagrant_machine`/`vagrant_vagrantfile`/`force_host_vm` (proxy host VM): proposed X unless Phase 8 wants host VMs.

---

## 6. Provisioners

Config `merge` is R unless noted; applies only when a named provisioner is redefined.

### 6.1 shell (`provisioners/shell/config.rb`). P6

| Key | Default | Validation |
|---|---|---|
| `inline` | nil | exactly one of inline/path unless `reset` or `reboot`; both is an error |
| `path` | nil | local file must exist (or http/https/ftp URL); encoding check |
| `args` | nil; elements -> strings | string, int, or array of those |
| `env` | `{}` | hash |
| `privileged` | true | |
| `upload_path` | nil | |
| `binary`, `keep_color`, `sensitive`, `reboot`, `reset` | false | |
| `name` | nil (also used as provisioner name for selection) | |
| `md5`, `sha1`, `sha256`, `sha384`, `sha512` | nil | |
| `powershell_args` | `-ExecutionPolicy Bypass` | |
| `powershell_elevated_interactive` | false | requires `privileged` |

### 6.2 file (`provisioners/file/config.rb`). P6
`source` (required, exists on host), `destination` (required). No finalize.

### 6.3 docker / podman / container (`provisioners/container/config.rb`). P9

| Method / key | Default | Merge |
|---|---|---|
| `images=`, `pull_images(*names)` | empty set | union |
| `build_image(path, args:)` | `[]` | concatenated |
| `run(name, image:, args:, cmd:, ...)` | `image` = name, `auto_assign_name` true, `daemonize` true, `restart` `always` | per container name, hash merge |
| `post_install_provision(name, ...)` | nil (cannot be its own type) | R! |
| `kubic` (podman only) | false | R |

### 6.4 ansible, ansible_local (`provisioners/ansible/config/*.rb`). P9

Common: `playbook` (required), `become` (false unless exactly `true`), `become_user`, `compatibility_mode` (`auto`, `1.8`, `2.0`; preset `auto`, **R!**), `config_file`, `extra_vars` (hash, or file string -> `@file`), `galaxy_role_file`, `galaxy_roles_path`, `galaxy_command` (`ansible-galaxy install --role-file=%{role_file} --roles-path=%{roles_path} --force`), `groups` (`{}`), `host_vars` (`{}`), `inventory_path`, `limit`, `playbook_command` (`ansible-playbook`), `raw_arguments` (string -> array), `skip_tags`, `start_at_task`, `tags`, `vault_password_file`, `verbose` (false), `version` (`""`). Deprecated: `sudo`, `sudo_user`. Unlisted defaults are nil.

`ansible` only (all preset, **R!**): `ask_become_pass` (false; deprecated `ask_sudo_pass`), `ask_vault_pass` (false), `force_remote_user` (true), `host_key_checking` (false); `raw_ssh_args` (nil; string -> array).

`ansible_local` only: `install` (true), `install_mode` (`:default`, `:pip`, `:pip_args_only`; others -> default), `pip_args` (`""`), `pip_install_cmd` (`""`), `provisioning_path` (`/vagrant`), `tmp_path` (`/tmp/vagrant-ansible`).

### 6.5 chef_solo, chef_zero, chef_client, chef_apply (`provisioners/chef/config/*.rb`). P9

All: `binary_path`, `binary_env`, `installer_download_path` (nil), `product` (`chef`), `install` (true; -> symbol), `log_level` (`:info`, non-blank), `channel` (`stable`), `version` (`:latest`), `omnibus_url` (`https://omnitruck.chef.io`).

Runners (solo, zero, client): `arguments`, `custom_config_path` (file exists), `encrypted_data_bag_secret_key_path`, `environment`, `formatter`, `http_proxy[_user|_pass]`, `https_proxy[_user|_pass]`, `no_proxy`, `node_name`, `provisioning_path`, `file_cache_path`, `file_backup_path` (nil), `attempts` (1), `verbose_logging` (false), `enable_reporting` (true), `json` (`{}`, **shallow merged**), `run_list` / `add_recipe` / `add_role` (**concatenated**).

- chef_solo: `cookbooks_path` ([host `cookbooks` unless `recipe_url`] + vm `cookbooks`), `data_bags_path`, `environments_path`, `nodes_path`, `roles_path` (`[]`), `recipe_url`, `synced_folder_type` (nil), `legacy_mode` (false). Cookbooks required; host environment dirs exist; `environment` needs `environments_path`.
- chef_zero: same path keys (no `recipe_url`/`legacy_mode`); `cookbooks_path` and `nodes_path` required, at least one nodes path exists.
- chef_client: `chef_server_url` (required), `validation_key_path` (required), `validation_client_name` (`chef-validator`), `client_key_path`, `delete_client`, `delete_node` (false).
- chef_apply: `recipe` (required), `upload_path` (`/tmp/vagrant-chef-apply`).

### 6.6 puppet, puppet_server (`provisioners/puppet/config/*.rb`). P9

- puppet: `manifests_path`, `environment_path` (non-array -> `[:host, p]`; if both unset, manifests = `[:host,"manifests"]`), `manifest_file` (`default.pp` in manifest mode), `environment` (`""`, or `production` in environment mode), `environment_variables` (`{}`), `binary_path`, `hiera_config_path`, `module_path`, `synced_folder_type`, `synced_folder_args`, `working_directory`, `structured_facts` (nil), `temp_dir` (`/tmp/vagrant-puppet`), `options` (`[]`, **R!**), `facter` (`{}`, hash merge), deprecated `nfs=`. Host paths must exist.
- puppet_server: `puppet_server` (`puppet`), `puppet_node`, `binary_path`, `client_cert_path`, `client_private_key_path` (nil; cert and key together, files exist, require `puppet_node`), `options` (`[]`, **R!**), `facter` (hash merge).

### 6.7 salt (`provisioners/salt/config.rb`). P9

Keys: `minion_config`, `minion_json_config`, `minion_key`, `minion_pub`, `master_config`, `master_json_config`, `master_key`, `master_pub`, `grains_config`, `run_highstate`, `run_overstate`, `orchestrations`, `always_install`, `bootstrap_script`, `bootstrap_options`, `verbose`, `seed_master`, `pillar_data` / `pillar(hash)` (`{}`; deep merge **only between calls in one block**), `colorize`, `log_level`, `masterless` (false), `minion_id`, `master_id`, `salt_call_args`, `salt_args`, `temp_config_dir`, `install_type`, `install_args`, `install_master`, `install_syndic`, `no_minion`, `version`, `python_version`, `run_service`.
Defaults: nil except as shown; several real defaults are applied in the provisioner, **not inventoried**.
Validation: config files exist; keys in pairs; `install_master && !no_minion && !seed_master && run_highstate` is an error; `*_args` arrays; `python_version` digits; `version` needs `install_type` (non-winrm).

### 6.8 cfengine (`provisioners/cfengine/config.rb`). P9
`am_policy_hub` false; `mode` `:bootstrap` (or `:single_run`); `policy_server_address` nil (bootstrap needs it or `am_policy_hub`); `classes` nil (array); `files_path` nil (dir); `run_file` nil (file); `install` true (symbolized); `extra_agent_args` nil; `force_bootstrap` false; `upload_path` `/tmp/vagrant-cfengine-file`; `deb_repo_file`, `deb_repo_line`, `yum_repo_file`, `yum_repo_url`, `repo_gpg_key_url` (cfengine.com defaults); `package_name` `cfengine-community`.

---

## 7. Ruby subset the Go parser should accept

Required:
- comments (including `# -*- mode: ruby -*-`, `# vi: set ft=ruby :`)
- `Vagrant.configure("2") do |config| ... end`, repeated; any parameter name
- `Vagrant.require_version "...", "..."`
- the box template in 1.3
- literals: quoted strings without interpolation, ints, floats, `true`, `false`, `nil`, symbols (also `:"a::b"`), arrays, hashes (`{a: 1}`, `{"a" => 1}`), ranges (`usable_port_range`), trailing commas, multi-line calls
- assignment `config.a.b = lit`; calls with or without parentheses and keyword arguments (both `key: v` and `:key => v`)
- blocks: `vm.define`, `vm.provider` (one or two parameters), `vm.provision`, `vm.disk`, `vm.cloud_init`, `trigger.before/after`, `push.define`
- methods inside blocks: `customize`, `network_adapter`, `link`, `run`, `build_image`, `pull_images`, `add_recipe`, `add_role`, `pillar`, `include`/`exclude`, `post_install_provision`
- `provider` blocks for unknown providers: accept and discard. Their bodies may use forms outside the subset, e.g. `v.vmx["memsize"] = "1024"` (`providers/vmware/configuration.mdx:106`)

Recommended extension (beyond "literal assignments"; needs a decision): heredocs without interpolation, and a top-level `$name = <literal>` referenced later. Both are common shell-provisioner style in the docs.

Must reject (error naming the construct). Examples from the docs:

```ruby
# provisioning/shell.mdx:123  (top-level global + heredoc)
$script = <<-SCRIPT
echo I am provisioning...
SCRIPT
config.vm.provision "shell", inline: $script

# vagrantfile/tips.mdx:30, disks/usage.mdx:65, provisioning/ansible.mdx:92  (loop + interpolation)
(1..3).each do |i|
  config.vm.define "node-#{i}" do |node| ... end
end

# provisioning/ansible.mdx:103-111  (constant, conditional)
N = 3
if machine_id == N

# triggers/configuration.mdx:127
if Vagrant.version?(">= 2.3.0")

# providers/virtualbox/configuration.mdx:82
v.linked_clone = true if Gem::Version.new(Vagrant::VERSION) >= Gem::Version.new('1.8.0')

# vagrantfile/vagrant_settings.mdx:65
config.vagrant.sensitive = ["MySecretPassword", ENV["MY_TOKEN"]]

# provisioning/chef_apply.mdx:91
chef.recipe = File.read("/path/to/my/recipe.rb")

# triggers/configuration.mdx:65, triggers/usage.mdx:131  (Ruby code)
trigger.ruby do |env,machine| ... end
ruby: proc{|env,machine| puts `VBoxManage showvminfo #{machine.id}`}
```

**Frequency in docs.** A regex scan of `docs/content` (plugin development pages excluded) found 223 config-like Ruby blocks in 58 files, 129 containing `Vagrant.configure`. 23 blocks (about 10%) use at least one non-literal construct. By construct (blocks overlap): heredoc 9, interpolation 7, loops 4, top-level/local/constant assignment 4, conditionals 2, `ENV` 2, Ruby trigger blocks 2, `File.` 1, `Gem`/`Vagrant::VERSION` 1, `def`/`require`/`case`/`has_plugin?` 0. These are regex heuristics over tidy documentation examples (a few hits are false positives, e.g. backticks inside a shell string). The rate in real-world Vagrantfiles is **unknown** and likely higher.

---

## 8. Points that affect the vgo design

1. **No single merge rule.** Scalars replace; some collections append (triggers, customize, disks, cloud_init, providers, pushes); networks replace whole entries by derived id; synced folders merge per option; provisioners merge by name and may move.
2. **R! resets**: a later object silently resets VirtualBox `network_adapter`, Docker `volumes`/`build_args`/`compose_configuration`, Hyper-V `vm_integration_services`, Puppet `options`, Ansible booleans, `compatibility_mode`, `smartos.*`. Decide per item: copy the behaviour or fix it, and record it.
3. **Explicit nil/false is not unset.** The Go model needs a tri-state (unset, null, value), in HCL too.
4. **Disks and cloud_init cannot be overridden** by a later layer; only duplicate-name errors.
5. **Order is data**: provisioners, triggers, networks, synced folders and machines keep definition order. HCL blocks must preserve it, and a way to express `preserve_order` and layered override is needed.
6. **Implicit entries** (ssh/winrm forwarded ports, `/vagrant`, machine `default`) are added after merge.
7. **Layering crosses formats**: box and home files may be Ruby while the project is HCL, so both front ends must produce the same pre-finalize model. Precedence when `Vagrantfile` and `Vagrantfile.hcl` both exist is undecided.
8. **Provider overrides** are a second-pass layer; box name/version set by them triggers a box reload.
9. **Box Vagrantfiles** from `vagrant package` are not in the v2 subset (1.3).

## 9. Not covered

- Community plugin namespaces (e.g. VMware, libvirt provider options): not in this repository.
- Runtime defaults applied outside config classes: salt provisioner, guest/host capability defaults (NFS export options, mount options), Docker driver flags.
- `docker run` options of the container provisioner beyond those listed; full Hyper-V and VirtualBox per-disk option keys.
- Chef/Puppet/Ansible validations of paths performed by the provisioners themselves.
- `config/version_base` v1 loader merge internals.
- Validation messages (locale strings in `templates/locales/`) were not catalogued.
