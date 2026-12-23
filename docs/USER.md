# vgo user guide

vgo is HashiCorp Vagrant written again in Go. It reads the same kind of project
file, has the same commands and flags, and gives the same exit codes. It does
not run Ruby and does not use Vagrant Cloud.

vgo is young. Read [What has not been tested](#what-has-not-been-tested) before
you trust it with work you care about.

Every command has its own help: `vgo help <command>` or `vgo <command> -h`.
`vgo list-commands` lists all commands.

## Install

On Windows you can use the [installer](#windows-installer), once a release has one.
Otherwise vgo is built from source. You need Go 1.27 or newer (use the newest patch
release).

Get the source code, then in its directory:

```sh
make build            # writes dist/vgo, or dist/vgo.exe on Windows
```

Without `make`: `go build -o dist/ ./cmd/vgo`.

Put `dist/vgo` (or `dist\vgo.exe`) in a directory on your `PATH`. Shell
completion needs this.

Then check the computer:

```sh
vgo doctor            # can this computer run machines? read-only
```

On Windows, `vgo install` can install what is missing with `winget`:

```sh
vgo install --list                 # what it can install, and the licences
vgo install virtualbox --dry-run   # show the command, run nothing
vgo install virtualbox
```

It knows `virtualbox`, `docker` (Docker Desktop), `hyperv` (a Windows feature,
needs administrator rights and a reboot) and `openssh`. It asks before it does
anything, unless you pass `--yes`.

### Windows installer

The `.msi` file installs vgo for you alone and needs no administrator rights.
Take `..._windows_amd64.msi`, or `..._windows_arm64.msi` for a computer with an ARM
processor. Double-click it, or:

```powershell
msiexec /i vgo_1.2.3_windows_amd64.msi        # add /qn for no window at all
```

It asks no questions. vgo goes into `%LocalAppData%\Programs\vgo`, and that folder
is added to your `PATH`. **Open a new terminal** afterwards; open ones keep the old
`PATH`.

The installer is not signed. Windows may say "Windows protected your PC": compare
the file with `checksums.txt` first, then choose More info, Run anyway.
`Get-FileHash file.msi` prints the checksum. Smart App Control may block unsigned
programs completely.

- **Upgrade:** run the newer `.msi`. An older one is refused; uninstall first.
- **Uninstall:** Settings, Apps, Installed apps, vgo. Your boxes and settings in
  `%UserProfile%\.vgo.d` stay. Machines stay too: run `vgo destroy` before, if you
  do not want them.
- If you put vgo on your `PATH` by hand before, remove that entry, or the older
  copy may start.

To build it yourself, on Windows with Go and a .NET SDK (tested with 11):

```sh
make release-snapshot installer
make smoke-installer              # checks the files; INSTALL=1 also installs and removes vgo
```

## Your first project

vgo has no default box server, so you add a box first: from a file, from a URL,
or by name when `VAGRANT_SERVER_URL` is set (see [Boxes](#boxes)).

```sh
vgo box add --name my/box ./virtualbox.box
mkdir hello && cd hello
vgo init my/box       # writes Vagrantfile.hcl
vgo up                # create and start the machine
vgo ssh               # log in; "exit" to leave
vgo status
vgo halt              # stop it
vgo destroy           # delete it (asks first; -f does not ask)
```

`vgo init` asks for the size of the machine (1 CPU and 1024 MB, or more if the
box was made with more) and writes it into the file. `--cpus` and `--memory` set
it without a question. `--minimal` leaves out the help comments. `--output -`
prints the file instead of writing it.

`vgo ssh -c "uname -a"` runs one command. `vgo ssh-config` prints settings for
your own `ssh` program.

Machine commands take a machine name, or a machine ID from `vgo global-status`.
With an ID, they work from any directory.

## The project file: Vagrantfile.hcl or Vagrantfile

vgo reads two formats:

- `Vagrantfile.hcl`: vgo's own format, in [HCL](https://github.com/hashicorp/hcl).
  `vgo init` writes this one.
- `Vagrantfile`: Vagrant's Ruby file. vgo does **not** run Ruby. It reads a
  simple, declarative part of it: `Vagrant.configure`, `config.vm...` settings,
  blocks such as `config.vm.provider "virtualbox" do |vb| ... end`, strings,
  numbers, lists and hashes. Code such as `if`, method calls on objects or
  `ENV[...]` is an error with a line number. This is
  [ADR-005](DECISIONS.md#adr-005-native-parser-for-a-ruby-subset-accepted).

When both files are in one directory, vgo uses `Vagrantfile.hcl` and warns that
it ignores the other. vgo looks for the file in the current directory and then
in each parent directory. `VAGRANT_CWD` starts the search somewhere else, and
`VAGRANT_VAGRANTFILE` names another file.

Run `vgo validate` after each change. It reads the file and shows every error.

An example in HCL:

```hcl
vm {
  box      = "my/box"
  hostname = "web"

  network "forwarded_port" {
    guest   = 80
    host    = 8080
    host_ip = "127.0.0.1"
  }

  network "private_network" {
    ip = "192.168.56.10"
  }

  synced_folder "." {
    target   = "/vagrant"
    disabled = false
  }

  provision "shell" {
    inline     = "echo hello from $(hostname)"
    privileged = false
  }

  provider "virtualbox" {
    memory = 2048
    cpus   = 2
  }
}
```

The same in Ruby:

```ruby
Vagrant.configure("2") do |config|
  config.vm.box = "my/box"
  config.vm.hostname = "web"
  config.vm.network "forwarded_port", guest: 80, host: 8080, host_ip: "127.0.0.1"
  config.vm.network "private_network", ip: "192.168.56.10"
  config.vm.synced_folder ".", "/vagrant", disabled: false
  config.vm.provision "shell", inline: "echo hello from $(hostname)", privileged: false
  config.vm.provider "virtualbox" do |vb|
    vb.memory = 2048
    vb.cpus = 2
  end
end
```

Several machines in HCL: put a `vm { ... }` block for the shared settings at the
top, and a `machine "name" { vm { ... } }` block for each machine.

A setting vgo cannot carry out is an error. vgo does not ignore it.

## Boxes

```sh
vgo box add ./file.box --name my/box       # a file
vgo box add https://example.com/my.box --name my/box
vgo box add my/box                          # by name: needs VAGRANT_SERVER_URL
vgo box list
vgo box outdated
vgo box update
vgo box remove my/box
vgo box prune                               # remove old versions
vgo box repackage my/box virtualbox <version>   # write an installed box to a file
```

`vgo box add --checksum` and `--checksum-type` check what was downloaded.

vgo does not use Vagrant Cloud and has no default server
([ADR-007](DECISIONS.md#adr-007-no-dependence-on-the-hosted-box-registry-accepted)).
To add a box by its short name, set `VAGRANT_SERVER_URL` to a server that serves
Vagrant box catalogues.

A stopped download continues where it stopped. `vgo download list` shows
unfinished downloads, `vgo download resume` continues one, `vgo download clean`
deletes what is left over.

**Only use boxes you trust.** A box carries its own settings. vgo lets a box set
only some things; see
[ADR-034](DECISIONS.md#adr-034-what-a-box-may-set). Triggers and pushes in the
Vagrantfile of a box are ignored, because they would run on your computer.

`vgo package` makes a box from a machine. **That box can hold the private key
of the machine**, so share it with care.

## Providers

A provider is the program that runs the machine.

| Provider | State |
|---|---|
| `virtualbox` | The default. Tested on real VirtualBox with an Alpine box. |
| `docker` | Containers. Tested on real Docker. |
| `hyperv` | Tested with a fake host. **On real Hyper-V, `up` has not finished yet:** the machine booted but got no address. |
| `libvirt` | Linux. Tested with emulated machines (`driver = "qemu"`). **The default driver, `kvm`, has never started a machine.** |

Choose one with `vgo up --provider docker`, or set `VAGRANT_DEFAULT_PROVIDER`.
`VAGRANT_PREFERRED_PROVIDERS` (a list separated by commas) sets the order vgo
tries.

Docker needs no box. An example:

```hcl
vm {
  provider "docker" {
    image = "nginx:alpine"
    ports = ["8080:80"]
  }
}
```

```sh
vgo up --provider docker
vgo docker-logs
vgo docker-exec -- ls /
```

The differences from Vagrant's Docker and Hyper-V providers are in
[ADR-036](DECISIONS.md#adr-036-docker-and-hyper-v-providers). libvirt is in
[ADR-050](DECISIONS.md#adr-050-libvirt-provider-proposed).

### libvirt (Linux)

You need libvirt, QEMU, and rsync for synced folders. On Debian or Ubuntu:

```
sudo apt install libvirt-daemon-system libvirt-clients qemu-system-x86 rsync
sudo usermod -aG libvirt "$USER"    # then sign out and in again
```

`vgo doctor` shows whether libvirt answers. Use a box that has a `libvirt`
variant, then run `vgo up --provider libvirt`.

```ruby
config.vm.provider "libvirt" do |l|
  l.memory = 2048
  l.cpus = 2
end
```

| Setting | Default | Meaning |
|---|---|---|
| `memory`, `cpus` | 512, 1 | Size of the machine; memory in MB |
| `driver` | `kvm` | `qemu` emulates the CPU. It works without KVM and is very slow |
| `uri` | `qemu:///system` | Also `qemu+unix:///system?socket=/path`. `LIBVIRT_DEFAULT_URI` changes the default |
| `storage_pool_name` | `default` | Where the disks go; counts when the machine is made |
| `machine_type` | libvirt's | For example `q35` |
| `cpu_mode` | `host-model` with kvm | Or `host-passthrough`, `maximum` |
| `disk_bus` | `virtio` | Or `sata`, `scsi`, `ide` |
| `nic_model_type` | `virtio` | Or `e1000`, `e1000e`, `rtl8139` |

The machine has its own address; `vgo ssh-config` shows it. There are no forwarded
ports, because you can use that address. With `driver = "qemu"`, raise
`config.vm.boot_timeout`.

To package a machine, turn it off and use `qemu-img convert` on its disk by hand:
`vgo package` does not do it.

### Machine size

Before `vgo up` starts a machine, vgo checks that the computer has enough free
CPUs and memory for all machines of the run. If not, it warns and lets you go on,
use a smaller size for this run, or stop (the default). Without a terminal it
stops; pass `--ignore-resource-check` to go on. vgo also checks the free disk
space; `--ignore-disk-space` skips that. See
[ADR-038](DECISIONS.md#adr-038-machine-size-and-host-check-accepted-requested)
and [ADR-028](DECISIONS.md#adr-028-warn-about-disk-space-before-creating-accepted-requested).

## Networks, folders and provisioners

**Networks.** `forwarded_port`, `private_network` (a fixed address or DHCP) and
`public_network`. `vgo port` shows the forwarded ports of a running machine.

**Synced folders.** On VirtualBox, the project directory is shared at
`/vagrant` with VirtualBox shared folders. Some boxes turn this folder off in
their own settings (the `generic/*` boxes do); set `disabled = false` as in the
example above to get it back. The `rsync` type works too: `vgo rsync` copies
once, `vgo rsync-auto` copies when files change.

**NFS** (Linux and macOS computers, VirtualBox machines). Install the NFS server
of your system first (`nfs-kernel-server` on Debian and Ubuntu, `nfs-utils`
elsewhere; macOS has it). The machine needs a private network:

```ruby
config.vm.network "private_network", ip: "192.168.56.10"
config.vm.synced_folder ".", "/vagrant", type: "nfs"
```

vgo adds a block for the machine to `/etc/exports`. It shows the lines first, and
sudo may ask for your password. `vgo destroy` removes the block. If mounting
fails, look at the firewall of your computer first.

**SMB** (Windows and macOS computers). On Windows, run vgo from a terminal opened
with "Run as administrator" for the first `up` and for `destroy`:

```ruby
config.vm.synced_folder ".", "/vagrant", type: "smb"
```

vgo asks for the name and password of an account of your computer. The machine
logs in with them, so it gets to know the password: use an account made only for
this with a box you do not trust. `smb_username` and `smb_password` answer the
question, but do not write a password into a file you share. `smb_host` names the
address of your computer when vgo does not find it.

**Provisioners.** `shell`, `file`, `docker`, `podman`, `ansible_local` and
`ansible` (`ansible` needs Ansible on your computer, so it does not work on
Windows). `vgo provision` runs them again on a running machine;
`vgo up --provision-with shell` runs only some. `container` is not supported; use
`docker` or `podman`.

**Chef, Puppet, Salt and CFEngine** run inside Linux machines
(`chef_solo`, `chef_zero`, `chef_client`, `chef_apply`, `puppet`,
`puppet_server`, `salt`, `cfengine`). The settings are those of Vagrant.

```hcl
provision "chef_solo" {
  product  = "cinc"               # the free build of Chef
  run_list = ["recipe[web]"]      # from ./cookbooks
  json     = { port = 8080 }
}

provision "puppet" {              # manifests/default.pp
  module_path = "modules"
  facter      = { role = "web" }
}

provision "salt" {
  masterless    = true
  minion_config = "salt/minion"
  run_highstate = true
  pillar        = { port = 8080 }
}

provision "cfengine" {
  mode     = "single_run"
  run_file = "motd.cf"
}
```

- Chef's own packages need a licence ID (`license_id`) and an accepted licence
  (`binary_env = "CHEF_LICENSE=accept"`). `product = "cinc"` needs neither.
- Puppet is not installed for you. Install it with a shell provisioner first,
  such as `apt-get install -y puppet-agent` on Debian.
- `sensitive = true` keeps the values of JSON, facts and pillar out of the output.
- `vgo reload` is needed after you add a provisioner that shares folders.
- In HCL write `run_list = ["recipe[a]", "role[b]"]` for `add_recipe` and
  `add_role`, and `["vm", "/path"]` for `[:vm, "/path"]`.

**Triggers.** `config.trigger.before` and `config.trigger.after` run commands on
your computer or in the machine. See
[ADR-039](DECISIONS.md#adr-039-triggers-accepted).

**Push.** `vgo push` sends the project with `local-exec`, FTP or SFTP, or Heroku.
See [ADR-041](DECISIONS.md#adr-041-push-accepted).

**Other.** Extra disks, cloud-init, snapshots (`vgo snapshot save|restore|list|
delete|push|pop`), `reload`, `suspend` and `resume` work on VirtualBox. See
[ADR-035](DECISIONS.md#adr-035-lifecycle-snapshots-packaging-and-disks).

**Linked clones.** With VirtualBox, machines from the same box can share its disk.
They are made in seconds and store only what they change:

```hcl
vm {
  provider "virtualbox" {
    linked_clone = true
  }
}
```

The first `up` imports the box as a "master" machine, with `_vgo_master_` in its name.
**Do not start, change or delete it while machines made from it exist.** `vgo destroy`
never deletes it. To get its space back, destroy all those machines and then delete it
in VirtualBox. See
[ADR-051](DECISIONS.md#adr-051-linked-clones-on-virtualbox-accepted-requested).

Details of networks, folders and provisioning are in
[ADR-033](DECISIONS.md#adr-033-networks-synced-folders-and-provisioning-behaviour)
and [ADR-040](DECISIONS.md#adr-040-docker-podman-and-ansible-provisioners-accepted).

## Which systems can run in a machine

vgo asks the machine which system it runs. `config.vm.guest` names it when that
fails. Linux distributions, FreeBSD, DragonFly, OpenBSD, NetBSD, macOS, Solaris,
OmniOS, SmartOS, Haiku, ESXi and OpenWrt are known. What a system cannot do is an
error, not left out.

- **No bash in the machine** (most BSDs, OpenWrt, Tiny Core): set
  `config.ssh.shell = "sh"`.
- **No sudo**: set `config.ssh.sudo_command`, for example `"doas -n %c"`. A
  provisioner needs `privileged: false` where you log in as root without sudo.
- **BSD and the project folder**: boxes for BSD often turn the default folder
  off. OpenBSD and NetBSD cannot mount VirtualBox folders; use `type: "rsync"`.
  FreeBSD can with the guest additions, but a box may set
  `functional_vboxsf = false`; set it to `true` in the provider block.
- **NixOS**: the box must import `./vagrant-hostname.nix` and
  `./vagrant-network.nix` in `/etc/nixos/configuration.nix`. vgo rebuilds the
  system when one of them changes.

## Windows machines

Windows guests on VirtualBox use WinRM: `vgo winrm`, `vgo winrm-config`,
`vgo powershell`, `vgo rdp` and PowerShell provisioning. **This has been tested
only against fakes, never against a real Windows machine.** With
`winrm.transport = "plaintext"` nothing is encrypted. WinSSH is not built. See
[ADR-042](DECISIONS.md#adr-042-windows-guests-over-winrm-accepted).

## Plugins

You can add commands, provisioners, synced folder types and providers, written in Go.
Vagrant's Ruby plugins do not work.

```sh
vgo plugin create hello --type command
cd hello
go mod tidy
vgo plugin install .
vgo hello
vgo plugin list
vgo plugin uninstall hello
```

To use the provider of a plugin, name it in the project:

```ruby
config.vm.provider "myvm" do |p|
  p.image = "my-image"
end
```

Then `vgo up` uses it. `vgo up --provider=myvm` works too. The plugin says
which settings there are. Destroy its machines before you uninstall the plugin:
vgo cannot reach them without it.

A plugin is a program that runs on your computer with your rights. Install only
what you trust. How to write one: [PLUGINS.md](PLUGINS.md).

## Shell completion

vgo completes commands, flags and names in bash, zsh, fish and PowerShell. The list
comes from vgo itself each time you press Tab, so it always matches the
installed vgo, plugin commands included.

```sh
vgo autocomplete install                  # every shell whose profile exists
vgo autocomplete install --powershell     # only PowerShell; creates the profile if needed
vgo autocomplete install --bash --zsh     # -b and -z also work, as in Vagrant
vgo autocomplete uninstall                # remove it again
vgo autocomplete script powershell        # print the script, change nothing
```

Then start a new shell. `vgo` must be on your `PATH`.

What `install` does:

- It adds a few lines to your shell profile, between
  `# >>>> vgo command completion (start)` and
  `# <<<< vgo command completion (end)`. Those lines run
  `vgo autocomplete script <shell>`.
- Running it again changes nothing. `uninstall` removes only that block, so the
  profile is left exactly as it was before.
- It never touches Vagrant's own completion block.
- Profiles: bash `~/.bashrc` (or `~/.bash_profile` if there is no `.bashrc`),
  zsh `$ZDOTDIR/.zshrc` or `~/.zshrc`, fish `~/.config/fish/config.fish`.
  For PowerShell, vgo asks PowerShell 7 (`pwsh`) and Windows PowerShell where
  their profile is (`$PROFILE.CurrentUserAllHosts`), so a Documents folder in
  OneDrive works.
- Without a flag, only profiles that already exist are changed. If there is
  none, it says so and exits with status 1.
- Windows PowerShell does not run profile scripts while its execution policy is
  `Restricted`, the default on Windows. vgo then warns and leaves that profile
  alone. `Set-ExecutionPolicy -Scope CurrentUser RemoteSigned` changes the
  policy; PowerShell 7 already uses `RemoteSigned`.
- A profile whose vgo block was changed by hand (a start line without an end
  line, or two blocks) is not changed, and the command fails.

What is completed: commands and aliases, subcommands, their options, and

- machine names for the commands that take a machine, such as `vgo ssh`
- installed boxes for `vgo box remove`, `repackage`, `update --box`,
  `prune --name`, `vgo verify box` and `vgo init`
- installed plugins for `vgo plugin uninstall`
- push names for `vgo push`, and tools for `vgo install`
- values with a small set, such as `--provider` and `plugin create --type`
- file names where a file is wanted

Pressing Tab runs the `vgo` on your `PATH`, which only reads files: it starts no
provider, plugin or download. Outside a project, or if the Vagrantfile has an
error, no names are offered. Names with control characters and names that start
with `-` are left out. `vgo snapshot restore` and `delete` offer snapshot names for
VirtualBox machines only: the other providers would have to be started for them.

Vagrant has only `autocomplete install`, for bash and zsh. `uninstall`, `script`,
fish and PowerShell are vgo additions. Vagrant's profile lines point at files in
its install directory; vgo's run `vgo` instead.

## Environment variables

| Variable | What it does |
|---|---|
| `VGO_HOME` | vgo's own directory (boxes, machine index, plugins). Default `~/.vgo.d` |
| `VAGRANT_HOME` | Used for the same when `VGO_HOME` is not set |
| `VGO_DOTFILE_PATH`, `VAGRANT_DOTFILE_PATH` | The project state directory. Default `.vgo` |
| `VAGRANT_CWD` | Where to look for the project file |
| `VAGRANT_VAGRANTFILE` | The name of the project file |
| `VAGRANT_DEFAULT_PROVIDER` | The provider when none is given. Default `virtualbox` |
| `VAGRANT_PREFERRED_PROVIDERS` | The providers to try first, separated by commas |
| `VAGRANT_SERVER_URL` | The box server for names such as `my/box` |
| `VAGRANT_HOST_ARCHITECTURE` | The architecture to ask a box server for |
| `VAGRANT_BOX_UPDATE_CHECK_DISABLE` | Do not check for newer boxes on `up` |
| `VAGRANT_DEFAULT_TEMPLATE` | The template `vgo init` uses |
| `VAGRANT_ALIAS_FILE` | The aliases file. Default `aliases` in the vgo home |
| `VAGRANT_LOG` | Log level: `debug`, `info`, `warn`, `error` |
| `VAGRANT_LOG_FILE` | Write the log to this file (at `info` if no level is set) |
| `VAGRANT_LOG_TIMESTAMP` | Add times to log lines |
| `VAGRANT_NO_COLOR`, `VAGRANT_FORCE_COLOR` | Turn color off or on |
| `VGO_NO_PROGRESS` | No progress bars |
| `VAGRANT_NO_PARALLEL` | Never work on several machines at once |
| `VAGRANT_DISABLE_VBOXSYMLINKCREATE` | No symbolic links in VirtualBox shared folders |
| `VAGRANT_PREFERRED_POWERSHELL` | `powershell` makes triggers use Windows PowerShell before `pwsh` |

If a command seems to hang, run it with `--debug-timestamp`. The log then shows when
each step and each run of `VBoxManage` starts and ends, and every change of the
machine's state while vgo waits for it. vgo stops waiting for VirtualBox to start a
machine after 10 minutes.

Global flags work with every command: `--debug`, `--log-file <path>`,
`--timestamp`, `--machine-readable`, `--no-color`, `--color`, `--no-tty`,
`--no-progress`. The value of a `VAGRANT_`, `VGO_` or `ATLAS_` variable whose
name has `TOKEN`, `PASSWORD`, `SECRET` or `KEY` in it is hidden in output and
logs.

## vgo and Vagrant on one computer

vgo keeps its own state: `~/.vgo.d` and `.vgo/` in each project. It never reads
or changes Vagrant's `~/.vagrant.d` or `.vagrant/`. So machines and boxes of
Vagrant are not seen by vgo, and the other way round. If you set `VAGRANT_HOME`
for Vagrant, set `VGO_HOME` too. See
[ADR-009](DECISIONS.md#adr-009-own-state-never-vagrants-accepted).

## Where vgo differs from Vagrant

The full list, with the reasons, is in [DECISIONS.md](DECISIONS.md). The main
points:

- No Ruby: a Ruby `Vagrantfile` is read, never run
  ([ADR-005](DECISIONS.md#adr-005-native-parser-for-a-ruby-subset-accepted); a
  [design note](RUBY.md) proposes how it could be run);
  HCL is the main format
  ([ADR-004](DECISIONS.md#adr-004-hcl2-is-the-primary-configuration-format-accepted),
  [ADR-017](DECISIONS.md#adr-017-init-writes-hcl-accepted)).
- No Vagrant Cloud: `cloud` and `login` are not supported, and there is no
  default box server
  ([ADR-007](DECISIONS.md#adr-007-no-dependence-on-the-hosted-box-registry-accepted)).
  `cap` is not supported either.
- Own state directories
  ([ADR-009](DECISIONS.md#adr-009-own-state-never-vagrants-accepted)).
- Plugins are Go programs, not Ruby gems
  ([ADR-037](DECISIONS.md#adr-037-plugins-json-rpc-three-kinds-accepted),
  [ADR-047](DECISIONS.md#adr-047-provider-plugins-accepted)).
- Hazards in Vagrant's behaviour are fixed, not copied
  ([ADR-012](DECISIONS.md#adr-012-copy-behaviour-fix-hazards-accepted)); for
  example a setting vgo cannot carry out is an error.
- Behaviour of the core, boxes, machines and SSH:
  [ADR-029](DECISIONS.md#adr-029-core-behaviour-accepted),
  [ADR-031](DECISIONS.md#adr-031-box-behaviour-accepted),
  [ADR-032](DECISIONS.md#adr-032-machines-and-ssh-behaviour-accepted).
- Commands vgo adds: `doctor`, `install`, `verify`, `download`
  ([ADR-020](DECISIONS.md#adr-020-resumable-download-manager-accepted-requested),
  [ADR-021](DECISIONS.md#adr-021-doctor-and-verify-accepted-requested),
  [ADR-022](DECISIONS.md#adr-022-install-for-required-tools-accepted-requested)).

## What is not implemented yet

vgo has to support every feature of real Vagrant, but some are missing.
[notimplemented.go](../internal/cli/notimplemented.go) lists them. If you use one, vgo
says which it is, cleans up, and then ends with a Go panic and status 2.

## What has not been tested

These parts are written and have tests with fakes, but have not run for real on
the author's computer.

- Hyper-V: a real machine was made, booted and removed, but `up` never finished: the
  machine got no IPv4 address.
- Windows guests (WinRM, PowerShell remoting, RDP): never against real Windows.
- Guests: Alpine, Debian 12 and FreeBSD 14 ran as real machines. About twenty other
  Linux systems ran in containers only. OpenBSD, NetBSD, DragonFly, macOS, Solaris,
  Haiku, ESXi, Flatcar, NixOS, PLD, Mint and Trisquel ran only against fakes.
- libvirt with KVM, and on a normal Linux installation.
- SMB: making the share on Windows or macOS. NFS: macOS computers, NFS 4, and a
  VirtualBox machine (it was tested against a real server in a container).
- `rsync` folders from Windows or macOS (tested from Linux).
- Chef's own packages, and installing Chef, Salt or CFEngine on anything but Debian.
- Reaching the guest from the host over the private network (a firewall blocked
  the check; guest to guest works).
- `ansible` on the host with Galaxy or vault; `push` to a real server or Heroku.
- The installer on a computer with an ARM processor.
- Anything on macOS or on an arm64 computer.
- Plugins with Hyper-V machines.
- Shell completion: bash 3.2, and any shell on macOS.
