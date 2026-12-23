# vgo

A personal project: HashiCorp Vagrant reimplemented in Go. To use it, read the
[user guide](docs/USER.md).

**Status: early.** vgo runs Linux boxes on VirtualBox, with private and public
networks, shared folders, extra disks, cloud-init, snapshots and `shell` and
`file` provisioners, and containers on Docker. Alpine, Debian and FreeBSD have been
tried as real machines, other Linux systems in containers only.

There is also a Hyper-V provider, but **it has not passed a test on real Hyper-V yet**, and
a libvirt provider for Linux, which ran with emulated machines but **never with
KVM**. NFS and SMB folders work in part; [docs/USER.md](docs/USER.md) says what has
not been tested.

Windows guests on VirtualBox over WinRM (`winrm`, `winrm-config`, `powershell`,
`rdp`, PowerShell provisioning) are written and tested against fakes, but **have
never run against real Windows**. With `winrm.transport = "plaintext"` nothing
is encrypted. See ADR-042 in [docs/DECISIONS.md](docs/DECISIONS.md).

- `init`, `up`, `status`, `ssh`, `ssh-config`, `halt`, `destroy`, `provider`
- `reload`, `suspend`, `resume`, `snapshot`, `port`, `global-status`; most also
  take a machine ID from `global-status`, from any directory
- `package`: makes a box from a machine. **The box can hold the private key of
  the machine**, so share it with care
- `provision`, `upload`, `rsync`, `rsync-auto`
- `docker-exec`, `docker-logs`, `docker-run`
- `box add|list|outdated|prune|remove|repackage|update`
- `download list|resume|clean`: stopped downloads continue where they were
- `validate`: reads `Vagrantfile.hcl` and simple Ruby `Vagrantfile`s
- `verify project|state|box|file`
- `doctor`, `install` (Windows)
- `help`, `list-commands`, `version`, aliases, log files
- `autocomplete install|uninstall|script`: completion for bash, zsh, fish and
  PowerShell

Settings it cannot carry out are errors, and other commands say they are not
ready. vgo has no default box server: set `VAGRANT_SERVER_URL` to add a box by
its short name.

```bash
make build            # dist/vgo (dist/vgo.exe on Windows)
./dist/vgo doctor     # can this machine run virtual machines?
./dist/vgo validate   # check the Vagrantfile of this project
./dist/vgo box add --name my/box ./virtualbox.box
./dist/vgo init my/box
./dist/vgo up
./dist/vgo ssh
make help             # all developer commands
make installer        # Windows: the .msi files, after make release-snapshot
```

To make a release, push a tag such as `v1.2.3` on a commit whose CI run passed. GitHub
then builds the archives and the Windows installers and puts them into a draft
release, which you publish by hand.

Some boxes turn the `/vagrant` folder off in their own settings (the `generic/*`
boxes do). To share the project directory with them, say so in
`Vagrantfile.hcl`:

```hcl
vm {
  box = "my/box"

  synced_folder "." {
    target   = "/vagrant"
    disabled = false
  }
}
```

Without `make`: `go build -o dist/ ./cmd/vgo`. Needs Go 1.27 or newer; build with
the newest patch release, which has the security fixes.

**Only use boxes you trust.** A box carries its own settings, which can share your
folders with the machine or change it (see ADR-034 in
[docs/DECISIONS.md](docs/DECISIONS.md)).

## Machine size

`vgo init` offers 1 CPU and 1024 MB, or more if the box was made with more, and
writes it into `Vagrantfile.hcl`. Before `vgo up` starts a machine, vgo checks
that the computer has that much free. If not, it warns and lets you continue,
use a smaller size or cancel. Without a terminal it stops; pass
`--ignore-resource-check` to go on.

## Triggers, provisioners and push

`config.trigger.before` and `after` run commands on your computer or in the
machine. Besides `shell` and `file`, the provisioners `docker`, `podman`,
`ansible_local`, `ansible`, Chef, Puppet, Salt and CFEngine work (`ansible` needs
Ansible on your computer, which does not run on Windows). `vgo push` sends the project with `local-exec`,
FTP or SFTP, or Heroku. Triggers and pushes in the Vagrantfile of a box are
ignored: they would run on your computer.

## Plugins

You can write your own commands, provisioners, synced folder types and providers in Go.
Ruby plugins of Vagrant do not work.

```sh
vgo plugin create hello --type command
cd hello
go mod tidy
vgo plugin install .
vgo hello
```

A plugin is a program that runs on your computer with your rights, so install
only what you trust. See [docs/PLUGINS.md](docs/PLUGINS.md).

| Document | Contents |
|---|---|
| [docs/USER.md](docs/USER.md) | User guide: install, first project, boxes, providers, completion, variables |
| [docs/PLUGINS.md](docs/PLUGINS.md) | How to write and install plugins |
| [internal/cli/notimplemented.go](internal/cli/notimplemented.go) | Features of Vagrant that are not implemented yet |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | Design |
| [docs/PARITY.md](docs/PARITY.md) | Vagrant component to Go package map and status |
| [docs/DECISIONS.md](docs/DECISIONS.md) | Decision records and open questions |
| [docs/DEPENDENCIES.md](docs/DEPENDENCIES.md) | Dependencies and tools |
| [docs/inventory/](docs/inventory/) | CLI, environment variables, configuration, tests, repository areas |

## Licence

MIT, see [LICENSE](LICENSE). Parts are derived from HashiCorp Vagrant, also MIT:
see [NOTICE](NOTICE) and [LICENSE.vagrant](LICENSE.vagrant). Hosted services such
as Vagrant Cloud are not covered by either licence.
