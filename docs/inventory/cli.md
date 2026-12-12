# CLI inventory: Vagrant command line

Source: the read-only reference checkout `vagrant/` (MIT). Paths below are relative to it.
"unknown" means it was not established from the source.

## Phases

1 CLI skeleton; 4 boxes; 5 init/up/status/ssh/halt/destroy with VirtualBox; 6 networking, synced
folders, shell/file provisioners; 7 reload/suspend/resume/snapshot/package/port/global-status;
8 Docker and Hyper-V; 9 WinRM, triggers, push, other provisioners; 10 plugin SDK; 11 libvirt and
macOS; 12 release. Excluded = not planned. Phases are a proposal.

## Command index

"Primary" commands are listed by `vagrant -h`; all are listed by `vagrant list-commands`.
Registration: `plugins/commands/*/plugin.rb`, `plugins/providers/docker/plugin.rb`,
`plugins/synced_folders/rsync/plugin.rb`. No command registration was found for the VirtualBox or
Hyper-V providers. `share` and `connect` have pages in `docs/content/docs/cli/` but are not
registered in this checkout.

| Command | Primary | Synopsis | vgo phase |
|---|---|---|---|
| autocomplete | yes | manages autocomplete installation on host | 12 |
| box | yes | manages boxes: installation, removal, etc. | 4 |
| cap | no | checks and executes capability | 10 |
| cloud | yes | manages everything related to Vagrant Cloud | Excluded |
| destroy | yes | stops and deletes all traces of the vagrant machine | 5 |
| docker-exec | no | attach to an already-running docker container | 8 |
| docker-logs | no | outputs the logs from the Docker container | 8 |
| docker-run | no | run a one-off command in the context of a container | 8 |
| global-status | yes | outputs status Vagrant environments for this user | 7 |
| halt | yes | stops the vagrant machine | 5 |
| help | yes | shows the help for a subcommand | 1 |
| init | yes | initializes a new Vagrant environment by creating a Vagrantfile | 5 |
| list-commands | no | outputs all available Vagrant subcommands | 1 |
| login | yes (empty synopsis) | deprecated alias of `cloud auth login` | Excluded |
| package | yes | packages a running vagrant environment into a box | 7 |
| plugin | yes | manages plugins | 10 |
| port | yes | displays information about guest port mappings | 7 |
| powershell | yes | connects to machine via powershell remoting | 9 |
| provider | no | show provider for this environment | 5 |
| provision | yes | provisions the vagrant machine | 6 |
| push | yes | deploys code in this environment to a configured destination | 9 |
| rdp | yes | connects to machine via RDP | 9 |
| reload | yes | restarts vagrant machine, loads new Vagrantfile configuration | 7 |
| resume | yes | resume a suspended vagrant machine | 7 |
| rsync | no | syncs rsync synced folders | 6 |
| rsync-auto | no | syncs rsync synced folders when files change | 6 |
| snapshot | yes | manages snapshots | 7 |
| ssh | yes | connects to machine via SSH | 5 |
| ssh-config | yes | outputs OpenSSH configuration for the machine | 5 |
| status | yes | outputs status of the vagrant machine | 5 |
| suspend | yes | suspends the machine | 7 |
| up | yes | starts and provisions the vagrant environment | 5 |
| upload | yes | upload to machine via communicator | 6 |
| validate | yes | validates the Vagrantfile | 5 |
| version | yes | prints current and latest Vagrant version | 1 |
| winrm | yes | executes commands on a machine via WinRM | 9 |
| winrm-config | yes | outputs WinRM configuration | 9 |

### Recommendation on cloud and login

Do not implement `cloud *` or `login`. The task brief states HCP Vagrant / Vagrant Cloud is being
shut down (not verified in the source; the checkout only documents the 2024 retirement of the old
Vagrant Cloud application in favour of HCP Vagrant Registry). In vgo, register `cloud` and `login`
as stubs that print a removal notice and exit 1. Keep phase 4 `box add` working with local files,
direct URLs, local metadata JSON, and a user-configurable catalog server (`VAGRANT_SERVER_URL`,
`config.vm.box_server_url`). Do not hard-code `https://vagrantcloud.com` as something that must
exist.

## Entry point and global flags (`bin/vagrant`, `lib/vagrant/cli.rb`)

Everything after the first `--` is set aside before global flag processing and re-appended with the
`--`. Global flags are matched anywhere before `--` (before or after the command name).

| Flag | Short | Default | Effect |
|---|---|---|---|
| `--version` | `-v` | off | Print `Vagrant X.Y.Z`, exit 0, before anything else loads |
| `--help` | `-h` | off | Before the command: top-level help, exit 0. After it: command help |
| `--debug` | none | off | Sets `VAGRANT_LOG=debug` |
| `--timestamp` | none | off | Sets `VAGRANT_LOG_TIMESTAMP=1` |
| `--debug-timestamp` | none | off | Both of the above |
| `--color` / `--no-color` | none | auto | See UI selection |
| `--machine-readable` | none | off | Machine-readable UI |
| `--no-tty` | none | off | Non-interactive UI |

UI selection, in order (later steps override earlier ones):

1. `--no-color` or `VAGRANT_NO_COLOR`: Basic. Else no terminal colour support: Basic. Else stdout
   not a TTY (and not Cygwin): Basic.
2. `--color` or `VAGRANT_FORCE_COLOR`: Colored.
3. `--machine-readable`: MachineReadable.
4. `--no-tty`: NonInteractive (so it beats `--machine-readable`).
5. Otherwise Colored.

`--[no-]color`, `--machine-readable`, `-v/--version`, `--debug`, `--timestamp`,
`--debug-timestamp` and `--no-tty` are also added to every command's option parser
(`Vagrant::OptionParser`), so they appear in each help text.

Other entry-point behaviour:

- `box list` and `plugin ...` set `VAGRANT_NO_PLUGINS=1`. `box list` does not read the project
  Vagrantfile; neither does `plugin` unless `--local` or `VAGRANT_LOCAL_PLUGINS_LOAD`. Every
  `plugin` subcommand except `list` also sets `VAGRANT_DISABLE_PLUGIN_INIT=1`.
- Outside the official installer, a warning is shown if `bsdtar`, `curl` or `ssh` is missing.
- A warning is shown when `VAGRANT_EXPERIMENTAL` is enabled.
- The CLI loads the Vagrantfile to read triggers, and fires `before`/`after` command-type triggers
  around each built-in command (not around aliases). Trigger support: phase 9.
- A version/alert check (Checkpoint) starts in the background on every command and is displayed
  before the command runs. Recommendation: Excluded in vgo.

Option parsing (`lib/vagrant/plugin/v2/command.rb`): each command uses Ruby `OptionParser` with
`POSIXLY_CORRECT` cleared, so options and positional arguments may be interleaved. `-h/--help`
prints help and the command returns (exit 0). Invalid, ambiguous or argument-less options raise
`CLIInvalidOptions` with the help text (exit 1). Long-option abbreviation is standard Ruby
`OptionParser` behaviour (stdlib, not in the repo); Go flag libraries do not do it by default.

## Exit codes

| Code | When |
|---|---|
| 0 | Success; `-h`; `-v`; a command whose `execute` returns a non-integer |
| 1 | Any `VagrantError` (the only `status_code` defined is 1, `lib/vagrant/errors.rb`); no command or unknown command (help is printed); invalid options or usage; `Interrupt`; SIGINT (`abort`) |
| 2 | `destroy` when some but not all confirmations were declined |
| 255 | `VagrantError` without `status_code` (fallback in `bin/vagrant`); `exit(-1)` after installing Vagrantfile-declared plugins |
| n | `ssh -c` returns the remote status; interactive `ssh` returns the ssh client status; trigger `abort` exits with its configured code |

Non-Vagrant exceptions are re-raised (Ruby's default, a stack trace).

`box`, `plugin`, `autocomplete` (and `cloud`) with a missing or unknown subcommand print help and
exit 0. `snapshot` in the same case raises a usage error and exits 1.

## Aliases (`lib/vagrant/alias.rb`)

- File: `$VAGRANT_ALIAS_FILE` if set, else `<home>/aliases`. Missing file is fine.
- Line format `keyword = command`, split on the first `=`, both sides trimmed. Lines starting `#`
  are comments. A keyword containing whitespace raises `AliasInvalidError`. Lines without a value
  are ignored.
- Aliases are consulted only when no built-in command has that name (built-ins cannot be shadowed).
- `!cmd` runs `cmd` plus the user's arguments (space-joined) through the shell and replaces the
  process. Otherwise the value is split on whitespace (no quoting), the user's arguments are
  appended and the CLI is run again. No recursion guard was found.
- Global flags inside an alias value are not processed by `bin/vagrant`.
- Phase 1.

## Multi-machine behaviour (`Command#with_target_vms`)

- No names: all machines in Vagrantfile definition order. `up` differs: see `up`.
- `/pattern/`: Ruby regex matched (unanchored) against Vagrantfile machine names, in definition
  order. No match: `VMNoMatchError`.
- Plain name: looked up first in the global machine index by **ID prefix**, then as a Vagrantfile
  name. An unknown name raises `VMNotFoundError`. Quirk: `find_by_prefix`
  (`lib/vagrant/machine_index.rb`) has no minimum length, so a machine name that is also a prefix
  of some index ID resolves to that global entry.
- Several arguments are processed in the order given; duplicates are not removed.
- A local environment (Vagrantfile found walking up from the cwd) is required unless every
  argument matches a global index ID; otherwise `NoEnvironmentError`.
- Single-target commands (`ssh`, `port`, `provider`, `upload`, `rdp`, `powershell`, `winrm`,
  `package`, `docker-exec -t`, `docker-run -t`): if the selection is not exactly one machine, the
  **primary** machine is used instead (even if several were named). Primary = the only machine, or
  the first with `primary: true`; none: `MultiVMTargetRequired`.
- Reverse definition order: `halt`, `destroy`.
- Provider per machine: the active machine's provider (`.vagrant/machines/<name>/<provider>/id`),
  else the default provider. `--provider` that conflicts with an active one raises
  `ActiveMachineWithDifferentProvider`.
- Parallelism: only `up`, `destroy` and `docker-logs` batch. It runs in parallel only if more than
  one action, `VAGRANT_NO_PARALLEL` is unset, and every machine's provider declares `parallel`
  (of the built-ins only Docker does). Errors are collected into `BatchMultiError`.

Default provider order (`Environment#default_provider`): `VAGRANT_DEFAULT_PROVIDER`; then, among
usable providers, the first Vagrantfile-configured one that is in `VAGRANT_PREFERRED_PROVIDERS`;
first usable configured one; first usable preferred one; highest priority usable
(virtualbox 6, default 5, hyperv 4; Docker is not defaultable); else `NoDefaultProvider`.

## Interactive prompts

MachineReadable and NonInteractive UIs raise `UIExpectsTTY` (exit 1) on any prompt. The Basic and
Colored UIs raise it when stdin is not a TTY, except on Windows.

| Prompt | Trigger | Skip with |
|---|---|---|
| Destroy confirmation `[y/N]`, repeats until y/Y/n/N | `destroy` | `-f` |
| Remove a box still in use (only `y`/`Y` proceeds) | `box remove`, `box prune` | `-f` |
| Choose provider by number | `box add` of metadata with several providers | `--provider` |
| Choose bridge interface by number | VirtualBox public network, several interfaces, none matching config | `bridge:` |
| Docker bridge interface, gateway, IP range | Docker public network | Vagrantfile options (names unknown) |
| Choose Hyper-V switch | Hyper-V first `up` with several switches | a configured switch |
| SMB username and password (hidden) | SMB synced folder without credentials | folder options |
| `plugin expunge` confirm `[N]`, reinstall `[N]` (5 attempts) | `plugin expunge` | `--force`, `--reinstall` |
| Install project plugins `[N]` | loading a Vagrantfile with uninstalled `config.vagrant.plugins` | `VAGRANT_INSTALL_LOCAL_PLUGINS` |
| Home directory upgrade from layout 1.1 | old `VAGRANT_HOME` | `VAGRANT_UPGRADE_SILENT_1_5` |
| Cloud username, password, token description, 2FA; `y` confirmations for delete/release/revoke/publish | `cloud` | token; `--force` |

## Machine-readable output (`lib/vagrant/ui.rb`)

Line: `unix_utc_timestamp,target,type,data...`. In data, `,` becomes `%!(VAGRANT_COMMA)`, newline
`\n`, carriage return `\r`. Normal messages become `ui,<detail|warn|error|info|output|success>,msg`.

| Type | Data | Target | Emitted by |
|---|---|---|---|
| ui | level, message (includes the `==> name:` prefix) | UI prefix (machine name, or e.g. `box`), else empty | all output |
| error-exit | error class, message | empty | any fatal `VagrantError` |
| metadata | `provider`, name | machine | each machine load |
| metadata | `machine-count`, n | empty | global-status |
| action | action name, `start`/`end` | machine | each machine action |
| cli-command | name | empty | top-level help, list-commands |
| provider-name | name | machine | status, provider, global-status |
| state | state ID | machine | status, global-status |
| state-human-short, state-human-long | text | machine | status |
| machine-id (first 7 chars), machine-home | value | machine name | global-status |
| forwarded_port | guest, host | machine | port (full listing only) |
| ssh-config | text | machine | ssh-config |
| winrm-config | text | machine | winrm-config |
| box-name, box-provider, box-version | value | empty | box list, box prune |
| box-architecture | value or `n/a` | empty | box list |
| box-info | key, value | empty | box list |
| plugin-name | name | empty | plugin list |
| plugin-version, plugin-version-constraint, plugin-custom-entrypoint | value | plugin name | plugin list |
| version-installed, version-latest | version | empty | version |

The published docs list only a subset. Ruby error class names appear in `error-exit`; vgo needs a
decision on whether to mimic them.

## Commands

Notation: `[x]` optional. "Targets" means the selection rules above. All commands accept `-h`.

### Project and machine lifecycle

#### `init [name [url]]` (phase 5)

`name` defaults to `base`.

| Flag | Short | Default |
|---|---|---|
| `--box-version VERSION` | | none |
| `--force` (overwrite) | `-f` | false |
| `--minimal` (ignored with `--template`) | `-m` | false |
| `--output FILE` (`-` = stdout) | | `Vagrantfile` in cwd |
| `--template FILE` (`.erb` suffix stripped) | | `$VAGRANT_DEFAULT_TEMPLATE`, else built-in |

Existing output without `-f`: error.

#### `up [name|id]...` (phase 5)

| Flag | Default |
|---|---|
| `--[no-]provision` | run once (sentinel respected) |
| `--provision-with x,y,z` (type or name) | all; implies `--provision` |
| `--[no-]destroy-on-error` | true |
| `--[no-]parallel` | true |
| `--provider PROVIDER` | see default provider |
| `--[no-]install-provider` | true |

No short forms. With no names, machines with `autostart: false` are skipped; if that leaves none,
"no machines" is printed and it exits 0. Prints each machine's `post_up_message`. An explicit
`--[no-]provision` or `--provision-with` ignores the provisioned sentinel. If no `--provision-with`
value matches a provisioner name, every value must be a known provisioner type, else
`ProvisionerFlagInvalid`.
Observation: as written, the provider auto-install guard compares machine name symbols with name
strings, so `install_provider` appears to be switched off whenever a machine is targeted
(not run to confirm).

#### `destroy [name|id]...` (phase 5)

| Flag | Short | Default |
|---|---|---|
| `--force` (no confirmation) | `-f` | false |
| `--[no-]parallel` (without `-f`: warns, sleeps 5 s, then forces) | | off |
| `--graceful` (graceful shutdown) | `-g` | false (forced power off) |

Reverse order. Exit 0 none declined, 1 all declined, 2 some declined.

#### `halt [name|id]...` (phase 5)

`-f/--force` (default false): power off. Reverse order.

#### `reload [name|id]...` (phase 7)

`--[no-]provision`, `--provision-with x,y,z`, `-f/--force` (force halt). Prints `post_up_message`.

#### `provision [name|id]...` (phase 6)

`--provision-with x,y,z` (type or name). No other flags.

#### `suspend [name|id]...` (phase 7)

`-a/--all-global`: suspend every machine in the global index; names with `-a` are an error.

#### `resume [name|id]...` (phase 7)

`--[no-]provision`, `--provision-with x,y,z`.

#### `status [name|id]...` (phase 5)

No flags. Columns: name padded to max(25, longest), state, `(provider)`. One machine: long state
description follows; several: a generic listing message.

#### `global-status` (phase 7)

`--prune`: drop entries whose directory is gone, or whose machine is no longer active or is not
created. Columns `id` (7 chars), `name`, `provider`, `state`, `directory`, in index order. Reads
the cached index; does not query providers (except with `--prune`).

#### `validate` (phase 5)

`-p/--ignore-provider`: validate with providers mocked and a temporary local data directory.
Validates all machines; takes no names.

#### `package [name|id]` (phase 7)

| Flag | Default |
|---|---|
| `--base NAME` (VirtualBox VM not managed by Vagrant) | none |
| `--output NAME` | decided by the package action (not in this command) |
| `--include FILE,FILE..` | none |
| `--info FILE` (info.json) | none |
| `--vagrantfile FILE` | none |

Single target.

#### `port [name|id]` (phase 7)

`--guest PORT`: print only the host port. Single target. Exit 1 if the provider cannot report
forwarded ports or the guest port is not mapped. Listing format `<guest> (guest) => <host> (host)`.

#### `provider [name|id]` (phase 5)

`--install` (install the provider through a host capability), `--usable` (print name; exit 0 usable,
1 not). Single target.

### SSH and file transfer

#### `ssh [name|id] [-- extra ssh args]` (phase 5)

| Flag | Short | Default |
|---|---|---|
| `--command COMMAND` | `-c` | none (interactive) |
| `--plain` (no Vagrant authentication) | `-p` | false |
| `--[no-]tty` (with `-c`) | `-t` | true |

Single target. Interactive mode replaces the process with the ssh client.

#### `ssh-config [name|id]...` (phase 5)

`--host NAME` (default: machine name). Prints one OpenSSH block per machine
(`templates/commands/ssh_config/config.erb`). Not ready: `SSHNotReady`.

#### `upload <source> [destination] [name|id]` (phase 6)

| Flag | Short | Default |
|---|---|---|
| `--temporary` (guest temp path) | `-t` | false |
| `--compress` | `-c` | false |
| `--compression-type=TYPE` (`tgz`, `zip`; implies `-c`) | `-C` | zip for Windows guests, else tgz |

With two arguments the second is a machine name if it matches an active machine, else the
destination. Destination defaults to the source basename. Single target.

#### `rsync [name|id]...` (phase 6)

`--[no-]rsync-chown`. Exit 1 if any machine's communicator is not ready.

#### `rsync-auto [name|id]...` (phase 6)

`--[no-]poll`, `--[no-]rsync-chown`. Syncs once, then watches until interrupted. Exit 1 if there
are no paths to watch. Skips not-created machines and folders with `auto: false`.

### Snapshots (phase 7)

Providers without the `snapshot_list` capability raise `SnapshotNotSupported`.

| Subcommand | Arguments | Flags and defaults |
|---|---|---|
| `snapshot save` | `[name|id] <snapshot>` | `-f/--force` replace (false) |
| `snapshot restore` | `[name|id] <snapshot>` | `--[no-]provision`, `--provision-with`, `--no-start` (start) |
| `snapshot delete` | `[name|id] <snapshot>` | none |
| `snapshot list` | `[name|id]` | none |
| `snapshot push` | `[name|id]` | none; creates `push_<unixtime>_<rand>` |
| `snapshot pop` | `[name|id]` | `--[no-]provision`, `--provision-with`, `--no-delete` (delete), `--no-start` (start) |

Without a machine name they act on all machines. `save` on an existing snapshot without `-f`:
`SnapshotConflictFailed`. `restore`/`delete` of a missing one: `SnapshotNotFound`. `pop` picks the
last `push_*` in reverse lexical order. `push`/`pop` take a per-environment lock.

### Boxes (phase 4)

Download flags shared by `add`, `outdated`, `update`: `--insecure`, `--cacert FILE`,
`--capath DIR`, `--cert FILE`.

| Subcommand | Arguments | Flags and defaults |
|---|---|---|
| `box add` | `<name, url or path>` or `<name> <url>` | `-c/--clean`, `-f/--force`, `--location-trusted`, `-a/--architecture ARCH` (auto), `--provider`, `--box-version`, `--checksum`, `--checksum-type` (md5, sha1, sha256 per help), `--name BOX`, download flags |
| `box list` | none | `-i/--box-info` |
| `box outdated` | `[name|id]...` | `--global` (all boxes), `-f/--force` (force check), download flags |
| `box prune` | none | `-p/--provider`, `-n/--dry-run`, `--name NAME`, `-f/--force`, `-k/--keep-active-boxes` (with `-f`) |
| `box remove` | `<name> [provider]` (2nd deprecated) | `-f/--force`, `-a/--architecture`, `--provider`, `--box-version`, `--all`, `--all-providers`, `--all-architectures` |
| `box repackage` | `<name> <provider> <version>` | none; output is `config.package.name` or `package.box` in cwd |
| `box update` | `[name|id]...` | `--box BOX` (a box instead of machines), `--architecture`, `--provider`, `-f/--force`, download flags |

`box update --box` errors if several providers or architectures exist and none is given.

### Plugins (phase 10)

vgo cannot load Ruby gems, so these keep the names but need new semantics.

| Subcommand | Arguments | Flags |
|---|---|---|
| `plugin install` | `<name>...` (none allowed with `--local`: installs Vagrantfile plugins after 3 s) | `--entry-point`, `--plugin-clean-sources`, `--plugin-source` (repeatable), `--plugin-version`, `--local`, `--verbose` |
| `plugin uninstall` | `<name>...` (at least one) | `--local` |
| `plugin update` | `[name]...` | `--local` |
| `plugin list` | none | `--local` |
| `plugin repair` | none | `--local` |
| `plugin expunge` | none | `--force`, `--local`, `--local-only`, `--global-only`, `--reinstall` |
| `plugin license` | `<name> <license-file>` | none |

All flags default to off.

### Windows guests and remoting (phase 9)

| Command | Arguments | Flags and notes |
|---|---|---|
| `winrm` | `[name|id]` | `-c/--command` (repeatable), `-e/--elevated`, `-s/--shell powershell|cmd` (powershell). Requires the winrm communicator. Exit 1 on a failed command. No interactive mode |
| `winrm-config` | `[name|id]...` | `--host NAME` |
| `powershell` | `[name|id] [-- extra args]` | `-c/--command`, `-e/--elevated` (requires `-c`). Single target; host must support it; temporarily edits TrustedHosts |
| `rdp` | `[name|id] [-- extra args]` | Single target; host needs an RDP client. Config `config.rdp.port`/`search_port` default 3389 |

### `push [strategy]` (phase 9)

No flags. Without a strategy, exactly one must be defined. Errors: none defined, ambiguous, unknown.
Push plugins present: atlas, ftp, heroku, local-exec, noop (`plugins/pushes/`). Recommend excluding
`atlas` (hosted service).

### Docker commands (phase 8)

| Command | Arguments | Flags (defaults) |
|---|---|---|
| `docker-exec` | `[name] -- <command> [args]` (`--` required) | `--[no-]detach` (false), `-i/--[no-]interactive` (false), `-t/--[no-]tty` (false), `-u/--user`, `--[no-]prefix` (true) |
| `docker-logs` | `[name]...` | `--[no-]follow` (false), `--[no-]prefix` (true). Exit 1 if nothing could be logged |
| `docker-run` | `[name] -- <command>` (`--` required, else exit 1) | `--[no-]detach` (false), `-t/--[no-]tty` (false), `-r/--[no-]rm` (true) |

### Information and utility

| Command | Arguments | Notes | Phase |
|---|---|---|---|
| `help [command]` | | Same as `<command> -h` | 1 |
| `list-commands` | none | All commands, sorted | 1 |
| `version` | none | Installed version, and latest from Checkpoint if available. vgo: installed only | 1 |
| `autocomplete install [shell]...` | positional args rejected despite the usage line | `-b/--bash`, `-z/--zsh`; neither = both | 12 |
| `cap TYPE NAME [args]` | TYPE `host`, `guest`, `provider` | `--check` (exit 0 has it, 1 not), `-t/--target-guest=TARGET` | 10 |

### Cloud and login (Excluded: service shutdown)

`login` takes the flags of `cloud auth login` and prints a deprecation warning.

| Subcommand | Arguments | Flags |
|---|---|---|
| `cloud auth login` | none | `-c/--check`, `-d/--description`, `-t/--token`, `-u/--username` |
| `cloud auth logout` | none | |
| `cloud auth whoami` | `[token]` | |
| `cloud box create` | `org/box` | `-d`, `-s/--short-description`, `-p/--[no-]private` |
| `cloud box delete` | `org/box` | `-f/--[no-]force` |
| `cloud box show` | `org/box` | `--architectures`, `--versions`, `--providers`, `--[no-]auth` |
| `cloud box update` | `org/box` | `-d`, `-s`, `-p/--[no-]private` (at least one) |
| `cloud search` | `query` | `-a`, `-j/--json`, `-p` (declared for both `--page` and `--provider`), `-s/--short`, `-o/--order`, `-l/--limit` (25), `--sort-by`, `--[no-]auth` |
| `cloud publish` | `org/box version provider [file]` | `-a`, `--url`, `-d`, `--version-description`, `-f`, `-p`, `-r/--[no-]release`, `-s`, `-c/--checksum`, `-C/--checksum-type`, `--[no-]direct-upload`, `--[no-]default-architecture` |
| `cloud provider create` | `org/box provider version [url]` | `-a`, `-c`, `-C`, `--[no-]default-architecture` |
| `cloud provider delete` | `org/box provider version [arch]` | `-f/--[no-]force` |
| `cloud provider update` | `org/box provider version arch [url]` | `-a`, `-c`, `-C`, `--[no-]default-architecture` |
| `cloud provider upload` | `org/box provider version arch file` | `-D/--[no-]direct` |
| `cloud version create`, `update` | `org/box version` | `-d/--description` |
| `cloud version delete`, `release`, `revoke` | `org/box version` | `-f/--[no-]force` |

`cloud list` exists as a file but its registration in `cloud/root.rb` is commented out.
