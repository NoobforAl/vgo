# vgo architecture

Status: **proposed, awaiting approval**. No code exists yet.

Source facts behind this design are in [inventory/](inventory/); decisions and
open questions are in [DECISIONS.md](DECISIONS.md). Go signatures below are
sketches that show boundaries, not final APIs.

## 1. Goals and limits

- A native Go program that behaves like Vagrant for the user: same commands,
  flags, exit codes, machine-readable output and box format.
- Reads `Vagrantfile.hcl` and a declarative subset of Ruby Vagrantfiles.
- Keeps its own state. It does not share or take over Vagrant's state.
- Does not run Ruby, load Ruby plugins, or depend on any hosted service.

## 2. System view

```mermaid
flowchart TD
  main["cmd/vgo"] --> cli["internal/cli<br/>router, global flags, UI choice"]
  cli --> cmd["internal/command/*"]
  cmd --> core["internal/core<br/>Environment, Machine, targeting, batch"]
  core --> config["internal/config"]
  core --> action["internal/action<br/>pipeline engine"]
  core --> box["internal/box"]
  core --> state["internal/state<br/>layout, locks, index"]
  core --> reg["internal/plugin<br/>registry"]
  prov["provider/*"] --> reg
  comm["communicator/*"] --> reg
  guest["guest/*, host/*"] --> reg
  extra["provisioner/*, syncedfolder/*, push/*"] --> reg
  ext["plugins (pkg/sdk)"] -. "JSON over stdin/stdout" .-> host["internal/pluginhost"]
```

Dependencies point from the outside in. `core` knows providers, communicators,
guests and hosts only through interfaces that `core` itself declares. Built-ins
are wired together in one place (`cmd/vgo`).

Vagrant has three upward or circular links that vgo breaks:

| In Vagrant | In vgo |
|---|---|
| Provider and Machine reference each other | A provider gets a narrow `MachineContext` (ID, data dir, config, UI), not `*Machine` |
| The global index builds a whole `Environment` to check an entry | Index is plain data; pruning lives in `core` |
| Core triggers call the shell provisioner directly | `core` declares a `ScriptRunner` interface that providers implement with their provisioning |

## 3. Packages

A package is created only when the phase that needs it starts.

| Package | Responsibility | Phase |
|---|---|---|
| `cmd/vgo` | Wire built-ins, run the CLI, the only `os.Exit` | 1 |
| `internal/cli` | Command router, global and command flags, help, aliases | 1 |
| `internal/command/<name>` | One command each: parse, call `core`, present | 1+ |
| `internal/ui` | Coloured, basic, non-interactive and machine-readable output; prompts | 1 |
| `internal/apperr` | Typed errors, message catalogue, exit codes | 1 |
| `internal/platform` | OS, architecture, paths, terminal, admin checks; injected, never global | 1 |
| `internal/process` | Run external programs behind a `Runner` interface | 1 |
| `internal/config` | Model, merge, finalize, validate | 2 |
| `internal/config/source` | The neutral tree both front ends produce | 2 |
| `internal/config/load` | Find the files of a project and resolve them | 2 |
| `internal/config/hclfile` | `Vagrantfile.hcl` front end | 2 |
| `internal/config/rubyfile` | Lexer and parser for the Ruby subset | 2 |
| `internal/version` | RubyGems-style versions and requirements | 2 |
| `internal/core` | Environment, Machine, targeting, default provider, batch | 3 |
| `internal/action` | Middleware pipeline, rollback, hooks | 3 |
| `internal/state` | Directory layout, atomic writes, locks, machine index, ownership guard | 3 |
| `internal/plugin` | Ordered registry of components | 3 |
| `internal/box` | Box store, catalog metadata, download, extract, package | 4 |
| `internal/provider/virtualbox` | VirtualBox driver and actions | 5 |
| `internal/communicator/ssh` | SSH communicator and key insertion | 5 |
| `internal/guest` | Guest detection and capabilities | 5 |
| `internal/host` | Host capabilities; not needed yet | 6 |
| `internal/keys` | Embedded public insecure keys | 5 |
| `internal/syncedfolder`, `internal/provisioner` | Folder implementations and provisioners | 6 |
| `internal/provider/{docker,hyperv}` | Further providers | 8 |
| `internal/trigger`, `internal/push` | Triggers and push strategies | 9 |
| `internal/communicator/winrm` | Windows guests (ADR-042); `winssh` is not built | 9 |
| `internal/logging` | `slog` handler writing Vagrant's log line format | 1 |
| `internal/secrets` | Mask secrets in output and logs | 1 |
| `internal/doctor` | Read-only environment checks | 1 |
| `internal/install` | Install VirtualBox, Docker, Hyper-V on request | 1 |
| `internal/download` | Resumable, retrying downloads | 4 |
| `internal/verify` | Check project, state, boxes and files | 3, 4 |
| `pkg/sdk` | The only public API: external plugins | 3 (interfaces), 10 (protocol) |
| `internal/pluginproto` | Messages between vgo and a plugin | 10 |
| `internal/pluginhost` | Start a plugin and talk to it | 10 |
| `internal/pluginstore` | Installed plugins in the vgo home | 10 |
| `internal/scaffold` | `plugin create` project templates | 10 |
| `internal/provider/libvirt` | Runs `virsh`; nothing to port (ADR-050) | 11 |
| `internal/provider/external` | Providers of plugins (ADR-047) | 10 |
| `tools/installer` | Windows installer (ADR-043) | 14 |
| macOS virtualisation | Not started; nothing to port | 11 |

Two names from the original target tree are not used: `internal/util` (the spec
also forbids catch-all packages) and `internal/cloud` (the hosted service is
excluded; catalog access belongs to `internal/box`).

## 4. Core interfaces

### Provider

Vagrant's provider answers `action(name)` with a middleware chain. vgo keeps that
model, because commands, hooks and triggers all address actions by name, and adds
small optional interfaces for features that only some providers have.

```go
type Provider interface {
    Action(name ActionName) (action.Chain, bool) // false: not supported
    State(ctx context.Context) (State, error)
    SSHInfo(ctx context.Context) (*SSHInfo, error) // nil: not ready yet
    MachineIDChanged()
}

// Optional. A missing interface is reported to the user as unsupported.
type Snapshotter interface {
    Snapshots(ctx context.Context) ([]string, error)
}
type PortLister interface {
    ForwardedPorts(ctx context.Context) ([]Port, error)
}
type DiskConfigurer interface {
    ConfigureDisks(ctx context.Context, d []config.Disk) (DiskState, error)
}

type ProviderDescriptor struct {
    Name        string
    Priority    int  // virtualbox 6, docker 5, hyperv 4
    Parallel    bool // only docker
    BoxOptional bool // docker
    Defaultable bool // false for docker
    BoxFormats  []string
    Usable      func(context.Context) error
    New         func(MachineContext) (Provider, error)
}
```

Nothing in this interface assumes a hypervisor, a box, port forwarding or
SSH through NAT, so Docker (no box), Hyper-V (guest IP, no forwarding),
libvirt and macOS virtualisation fit it.

Default provider selection keeps Vagrant's order: `VAGRANT_DEFAULT_PROVIDER`;
usable defaultable candidates by priority then name; configured providers that are
also in `VAGRANT_PREFERRED_PROVIDERS`; first configured usable; first preferred
usable; highest priority. A machine that already exists keeps its provider.

### Communicator, guest, host

```go
type Communicator interface {
    Ready(ctx context.Context) (bool, error)
    WaitReady(ctx context.Context) error
    Execute(ctx context.Context, c Command) (Result, error) // Command.Sudo, output sinks
    Upload(ctx context.Context, from, to string) error
    Download(ctx context.Context, from, to string) error
    Reset() error
    Close() error
}

type Detector struct {
    Name, Parent string
    Detect       func(ctx context.Context, probe Probe) (bool, error)
}
```

Detection tries the deepest parent chain first and takes the first match. A
capability is looked up on the detected entry, then up its parents. Capabilities
are registered by `(guest or host, capability name)`, independent of the package
that provides them, because provisioners add capabilities to guests they do not
own. Each capability has a typed Go signature.

### Other seams

`Provisioner` (configure, provision, cleanup), `SyncedFolder` (usable, prepare,
enable, disable, cleanup, with a priority), `Push`, `UI`, `process.Runner`,
`Clock`. Interfaces are declared by the consumer and stay small.

## 5. Action pipeline

Provider actions are **two-phase middleware**, not a list of steps: work after
`next` runs in reverse order. VirtualBox `up` depends on this. After boot, the
order is hostname, IPv6 route fix, guest networks, NFS addresses, synced folders,
then provisioners.

```go
type Next func(ctx context.Context) error

type Middleware interface {
    Call(ctx context.Context, s *Run, next Next) error
}
type Recoverer interface {
    Recover(ctx context.Context, s *Run, cause error)
}
type Step struct {
    ID  string // stable; hooks and triggers target it
    New func() Middleware
}
```

- On error or interrupt, `Recover` runs on every step that was entered, newest
  first, including steps that had finished. It receives a context that is not
  cancelled.
- The first Ctrl-C stops at the next step boundary and recovers. A second aborts.
- A branch (`Call`) runs a sub-chain and lets its result choose what follows.
- `Run` has typed fields plus a typed extension map, replacing Vagrant's untyped
  environment hash.
- Hooks and triggers can target an action name or a step ID. vgo publishes a
  table mapping Vagrant class names to step IDs.

```mermaid
sequenceDiagram
  participant C as up
  participant M as Machine
  participant P as pipeline
  participant V as VirtualBox
  participant S as SSH
  C->>M: action "up" (machine lock held)
  M->>P: run chain
  P->>V: box, validate, import, configure, startvm
  P->>S: wait until ready, replace insecure key
  S-->>P: ready
  P->>S: unwind: hostname, networks, folders, provisioners
  P-->>M: done, or Recover in reverse
  M->>M: refresh state and index
```

## 6. Configuration

Two front ends produce one model. Layers can mix formats (a box may carry a Ruby
file while the project is HCL).

```mermaid
flowchart LR
  h["*.hcl"] --> L["layers"]
  r["Ruby subset"] --> L
  L --> M["merge: box, home, project,<br/>sub-machine"]
  M --> O["provider override pass"]
  O --> F["finalize: defaults,<br/>implicit entries"]
  F --> V["validate"]
```

Rules, all taken from Vagrant unless a decision says otherwise:

- Three states per value: unset, explicit null, set.
- There is **no single merge rule**. Scalars replace. Triggers, customizations,
  disks, cloud-init and pushes append. Networks replace whole entries by derived
  ID. Synced folders merge option by option. Provisioners merge by name and may
  move. Each namespace implements `Merge`, `Finalize`, `Validate`.
- Definition order is data: machines, networks, folders, provisioners, triggers.
- Finalize runs once, after all layers.
- A box or override layer that changes `vm.box` or `vm.box_version` causes the box
  layer to be looked up again.
- Unknown keys are errors reported with file and line. Blocks for unknown
  providers are accepted and ignored, as Vagrant does, with a warning.
- A recognised but unimplemented option is an error saying so, never ignored.

### `Vagrantfile.hcl`

```hcl
vagrant {
  required_version = ">= 2.4"
}

vm {
  box      = "local/alpine"
  hostname = "web"

  network "forwarded_port" {
    guest = 80
    host  = 8080
  }

  synced_folder "." {
    target   = "/vagrant"
    disabled = true
  }

  provider "virtualbox" {
    memory = 512
    cpus   = 1
  }

  provision "shell" "setup" {
    inline = "echo ready"
  }
}

machine "db" {
  primary = true

  vm {
    box = "local/alpine"
  }
}
```

Provider overrides are an `override { ... }` block inside `provider`. The first
version has no functions, loops or variables; see the open questions.

### Ruby subset

The parser reads `Vagrant.configure("2")` blocks, `Vagrant.require_version`,
literal values, literal assignments and known calls, `define`, `provider`,
`provision`, `disk`, `cloud_init`, `trigger` and `push` blocks, heredocs without
interpolation, and top-level `$name = <literal>`. Everything else is an error that
names the construct and line. It also recognises, exactly, the v1 file that
`vagrant package` writes into boxes. It never executes anything. Details:
[inventory/config.md](inventory/config.md) section 7.

In a sample of 223 documentation examples, about 10% need Ruby beyond literals.
The share in real projects is unknown and probably higher.

## 7. State and locking

```
~/.vgo.d/                          <project>/.vgo/
  vgo-state.json   (marker)          vgo-state.json
  boxes/<name>/<ver>/[arch/]<prov>/  machines/<name>/<provider>/
  data/machine-index/                  id, index_uuid, creator_uid,
  data/locks/                          vagrant_cwd, private_key, box_meta,
  data/fp-leases/                      synced_folders, action_provision, ...
  tmp/
```

**Location.** Home: `VGO_HOME`, else `VAGRANT_HOME`, else `~/.vgo.d`. Project:
`VGO_DOTFILE_PATH`, else `VAGRANT_DOTFILE_PATH`, else `.vgo`.

**Ownership guard**, checked on the resolved path on every run before any write:

1. Absent or empty directory: create the marker, then use it.
2. A regular file: refuse.
3. Contains `setup_version` or `rgloader/loader.rb`: refuse, marker or not.
4. Not empty and no marker: refuse.

The error names the directory and the variable that pointed there.

**Changes from Vagrant**, all for safety:

- Every state file is written to a temporary file and renamed.
- Loading a machine writes nothing. Vagrant wipes the data directory when a
  provider says "not created"; vgo does that only in an explicit reconcile step
  inside a locked action.
- Locks are OS file locks over an in-process mutex, safe across goroutines, and
  lock files are never deleted.
- The box store has a cross-process lock, and adding a box is atomic (extract,
  verify, rename).
- Index lookup tries the exact name first; an ID prefix needs at least 7
  characters.

## 8. Targeting and parallel runs

Names, `/regex/`, primary machine, autostart and reverse order for teardown
follow Vagrant. A batch runs in parallel only if the command allows it,
`VAGRANT_NO_PARALLEL` is unset and every provider is parallel. Parallel runs let
all machines finish and report every failure; serial runs stop at the first. UI
output goes through one writer behind a mutex, prefixed per machine.

## 9. Plugins

Built-ins register through an explicit, ordered `Register(registrar)` call. No
`init()` side effects, because order affects detection, listing and hooks.

External plugins are separate processes (ADR-037). vgo talks to one in JSON-RPC
2.0 (`sourcegraph/jsonrpc2`), one message per line, over the plugin's standard
input and output; either side may call the other. The protocol has a version,
and vgo refuses another one. What a plugin prints goes to its standard error,
which vgo shows to the user. A crash or hang in a plugin must not corrupt state.
Ruby gem plugins cannot be supported, and vgo plugins do not work in Vagrant.

`pkg/sdk` is the only public package:

```go
type Plugin struct {
    Name, Version string
    Commands      []Command
    Provisioners  []ProvisionerFactory
    SyncedFolders []SyncedFolderFactory
}

type Command interface {
    Info() CommandInfo // name, synopsis, flags
    Run(ctx context.Context, env Env, args []string) (exitCode int, err error)
}

type Provisioner interface {
    Configure(ctx context.Context, settings Values) error
    Provision(ctx context.Context, m Machine) error // m runs guest commands
}

type SyncedFolder interface {
    Usable(ctx context.Context, m Machine) error
    Enable(ctx context.Context, m Machine, folders []Folder) error
}

func Serve(p Plugin) // the whole main() of a plugin
```

Providers are not part of it, and vgo calls no clean-up of a plugin.

The plugin describes itself, so a project needs no manifest. `plugin install`
runs it once, asks, and writes the answer to
`<vgo home>/plugins/<name>/vgo-plugin.json` next to the program. vgo reads these
records without starting anything, and starts a plugin only when a command, a
provisioner or a synced folder type of it is used. A plugin cannot replace
anything built in, and no two installed plugins provide the same thing.

An install is made in a temporary directory inside `plugins` and moved into place
in one step under a lock, so a failed install leaves the old plugin as it was.

| Command (`plugins` is an alias of `plugin`) | Does |
|---|---|
| `plugin list` | Built-in providers and installed plugins, with versions and what each provides |
| `plugin create <name> --type command\|provisioner\|synced-folder [--sdk <path>]` | Write a ready-to-build Go project: `go.mod`, `main.go`, a test, README. Refuses a non-empty directory |
| `plugin install <dir\|program>` | Build if it is source, ask the plugin what it provides, register |
| `plugin uninstall <name>` | Remove |

A plugin runs with your user's rights. vgo says so on install and never installs
one because a project file asks for it. How to write one: [PLUGINS.md](PLUGINS.md).

## 10. Cross-platform

- The development host is Windows 11. Linux and macOS must compile from Phase 1
  (cross-compile check) even before they are tested.
- OS differences sit behind `platform.Platform` and build-tagged files.
- Paths are normalised once (absolute, real case, upper-case drive letter),
  because lock and index keys compare path strings.
- Windows cannot replace a process image or delete an open file: run children and
  forward the exit code.
- `vgo ssh` runs the system `ssh`, as Vagrant does; the communicator uses
  `x/crypto/ssh`.
- External tools: `VBoxManage`, `ssh`, PowerShell, `rsync`, and `docker` only for
  raw flags and Compose: other Docker work uses its Go library (ADR-030). Box
  extraction and downloads are native Go, so `bsdtar` and `curl` are not needed.

## 11. Errors and output

```go
type Error struct {
    Code  Code           // stable, testable
    Data  map[string]any // message placeholders
    Cause error
}
```

- Domain errors exit 1. `ssh` returns the child's status. A trigger `abort` exits
  with its code after releasing locks.
- Messages live in an embedded catalogue ported from `templates/locales/en.yml`,
  rewritten where they mention Ruby, gems or Vagrant Cloud.
- Machine-readable output keeps the `timestamp,target,type,data` format, its
  escaping, and the `Vagrant::Errors::X` names in `error-exit`.
- Logging is described in section 14.

## 12. Security

- Ruby config files are parsed, never executed. Shell provisioners and triggers
  still run commands, including on the host, so an untrusted project is still
  untrusted.
- Box archives are untrusted: reject absolute paths, `..`, and links that leave
  the target; check checksums when given.
- The bundled insecure keys are public. vgo replaces them on first boot by
  default, as Vagrant does.
- SSH host keys are not verified by default, matching Vagrant for local VMs.
- Scrub registered secrets and URL credentials from output and logs.
- Hold private keys and passwords with memguard, only as long as needed, so they
  are less likely to show in a memory dump or swap. It is not a full guarantee:
  see ADR-026 for the limits.

## 13. Testing

| Level | What | How |
|---|---|---|
| Unit | Config merge, version rules, parsers, pipeline rollback | Table tests; fuzz the Ruby and HCL front ends, box metadata and archive extraction |
| Driver | `VBoxManage`, `docker`, PowerShell | Scripted `process.Runner` that fails on unexpected calls; fixtures in `testdata/` |
| SSH | Communicator | An in-process SSH server, not mocks of `x/crypto/ssh` |
| HTTP | Downloads, catalog | `httptest` |
| Golden | Guest network files, `ssh-config`, machine-readable output, help text | `testdata/` |
| Integration | Real VirtualBox lifecycle | Build tag; opt-in; runs the built binary |

Platform, clock, ports and environment variables are injected, so Windows, Linux
and macOS paths are tested on any host. Tests assert error codes, not message
text. Real `VBoxManage` output still needs recording: Vagrant's tests do not cover
its failures, state parsing or version parsing.

## 14. Logging

`log/slog` with a handler that writes the same lines as Vagrant:

```
 INFO vagrant::environment: Environment initialized        default
2026-12-12 14:00:00 [ INFO] Environment initialized        with timestamps
```

| Control | Effect |
|---|---|
| `VAGRANT_LOG=<level>`, `--debug` | Turn logging on; `trace` to `fatal` |
| `VAGRANT_LOG_FILE=<path>`, `--log-file <path>` (new) | Write to a file instead of stderr |
| `VAGRANT_LOG_TIMESTAMP`, `--timestamp` | Timestamp format above |

Logger names keep the `vagrant::` prefix so existing log filters still match.
Files are appended to, never truncated, and secrets are scrubbed. Vagrant applies
the timestamp format to stderr only (from reading); vgo applies it to files too.
The default line comes from the `log4r` library, which is not in the reference:
confirm it against a real Vagrant log before freezing it.

## 15. Downloads

`internal/download` is used for boxes, catalog files and installers it fetches
itself.

- A partial file is kept after any failure or Ctrl-C, with a small metadata file
  (scrubbed URL, `ETag`, `Last-Modified`, size, expected checksum).
- The next run of the same download continues it with `Range` and `If-Range`. If
  the server cannot resume or the file changed, it restarts and says so. Without a
  validator or a checksum it also restarts, to avoid splicing two files.
- Network errors, 5xx and 429 are retried (5 attempts, growing delay with jitter,
  `Retry-After` respected). Other 4xx errors are not.
- One writer per file (lock), progress display, checksum before the final rename.

| Command | Does |
|---|---|
| `download list` | Unfinished downloads and how far they got |
| `download resume [id]` | Continue one; the latest if no `id` |
| `download clean` | Delete partial files |

Differences from Vagrant: partials are kept 7 days instead of 24 hours, and
retries are automatic. `box add --clean` still starts over. Segmented parallel
download is not planned for the first version.

### Progress display

For the first setup and every later download or multi-step action (ADR-025).

```text
==> default: [2/5] Downloading box 'local/alpine'
    ████████████░░░░░░░░  61%  48.2/79.0 MiB  6.1 MiB/s  eta 5s
```

- Block characters with an ASCII fallback; a spinner when the size is unknown.
- One line redrawn in place, on standard error, so standard output stays clean.
- `--no-color` removes the colour and keeps the bar. `--no-progress` or
  `VGO_NO_PROGRESS` turns the bar off and keeps plain start and finish lines.
- Off automatically when standard error is not a terminal, and with
  `--machine-readable` or `--no-tty`.
- Part of `internal/ui`, using the standard library and `x/term` only.

### Disk space check

Before `box add` and before `up` creates a machine or disk (ADR-028). `init` also
warns when the drive is nearly full.

```text
Warning: machine "default" may need up to 1.0 TiB, but D: has 212 GiB free.
The virtual disk grows as it is used, so it can start now and fill the drive later.
  1) Continue anyway
  2) Cancel (default)
```

- The need is the box, its unpacked copy and the disks in the configuration,
  compared with the free space where each of them is stored.
- Without a terminal there is nobody to ask: the command stops, unless
  `--ignore-disk-space` is given.

## 16. doctor, verify, install

**`vgo doctor`** reads the machine and changes nothing. It reports `ok`, `warn`
or `fail` with a suggested fix: CPU virtualisation, VirtualBox and its version,
Hyper-V (and its effect on VirtualBox), Docker CLI and daemon, `ssh`, `rsync`,
PowerShell, free disk space, the home directory and its ownership guard, the
project config if there is one, and Go (only for plugin authors). It exits 1 if
any check fails.

**`vgo verify`** checks that files are what they should be. It is also read-only,
and exits 1 on any mismatch.

| Command | Checks |
|---|---|
| `verify project` | Config parses and validates, referenced local files exist, `.vgo` layout |
| `verify state` | Ownership marker, machine directories, index consistency |
| `verify box [name]` | Layout, `metadata.json`, and each file against the checksums recorded at `box add` |
| `verify file <path> --checksum <type>:<value>` | One file against a checksum |

`validate` keeps Vagrant's meaning (config only).

**`vgo install <tool>`** installs a missing tool when you ask.

| Tool | Windows (first) | Notes shown before installing |
|---|---|---|
| `virtualbox` | `winget`, `Oracle.VirtualBox` | GPL-3.0. The Extension Pack is never installed: it has a separate licence |
| `docker` | `winget`, `Docker.DockerDesktop` | Proprietary; larger companies need a paid subscription |
| `hyperv` | Enable the Windows optional feature | Needs administrator and a reboot; not on Home editions; can slow VirtualBox |
| `openssh` | Enable the Windows optional feature | |

- The exact command is shown and confirmed first. `--yes` skips the question;
  licences are accepted only with `--accept-license`.
- Administrator rights are requested through the normal Windows prompt. vgo never
  stores a password and never reboots the machine.
- Nothing is installed as a side effect. `up` reports what is missing and names
  the `install` command.
- Linux and macOS first report "not supported yet" with manual steps.

## 17. Compatibility promise

These change only with a version bump, a migration note and updated golden tests:
log line format, machine-readable output, exit codes, state and box layout (the
ownership marker carries a schema version), and the plugin protocol (additions
only within a major version).
