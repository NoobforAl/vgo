# Writing a vgo plugin

A plugin is a program written in Go that adds something to vgo. It can add three
things:

| Kind | What the user gets |
|---|---|
| command | a new command: `vgo <name>` |
| provisioner | a new type for `config.vm.provision` |
| synced folder | a new `type:` for `config.vm.synced_folder` |

One program can add several of them.

**Security.** A plugin runs on your computer with your rights. It can read and
change everything that you can. Install a plugin only if you trust its source.
vgo never installs a plugin because a project file asks for it.

## Create a project

You need Go (https://go.dev/dl/).

```
vgo plugin create hello --type command
```

`--type` is `command`, `provisioner` or `synced-folder`. vgo makes the directory
`hello` with `go.mod`, `main.go`, `main_test.go` and `README.md`. The directory
must be empty or not exist.

A name has lower-case letters, digits, `-` and `_`, and starts with a letter or a
digit. It cannot be the name of something that vgo has already, such as `up`,
`shell` or `rsync`.

If you have the source of vgo on your computer, you can build against it:

```
vgo plugin create hello --type command --sdk ../vgo
```

This writes a `replace` line into `go.mod`. Without `--sdk`, `go mod tidy`
downloads vgo.

## Build, test, install

```
cd hello
go mod tidy
go test ./...
vgo plugin install .
```

`plugin install` builds the project, runs the program once to ask what it
provides, and copies it into the vgo home (`~/.vgo.d/plugins/hello`). You can
also give it a program that is built already: `vgo plugin install ./hello.exe`.

After you change the code, run `vgo plugin install .` again. It replaces the old
version. If the install fails, the old version stays.

```
vgo plugin list
vgo plugin uninstall hello
```

## The program

`main` has one call. vgo starts the program when it needs it, talks to it, and
stops it.

```go
func main() {
	sdk.Serve(sdk.Plugin{
		Name:     "hello",
		Version:  "0.1.0",
		Commands: []sdk.Command{command{}},
	})
}
```

The package is `github.com/NoobforAl/vgo/pkg/sdk`. There is no manifest file:
the plugin describes itself.

`ctx` ends when the user presses Ctrl-C. Stop what you do then.

Messages for the user go through `Output` (and `Error`). vgo hides known secrets
in them. What you print with `fmt.Println` goes to standard error.

## A command

```go
type command struct{}

func (command) Info() sdk.CommandInfo {
	return sdk.CommandInfo{Name: "hello", Synopsis: "says hello to the machines"}
}

func (command) Run(ctx context.Context, env sdk.Env, args []string) (int, error) {
	machines, err := env.Machines(ctx)
	if err != nil {
		return 1, err
	}
	for _, m := range machines {
		if _, err := m.Execute(ctx, sdk.GuestCommand{Line: "uptime", Sudo: true}); err != nil {
			return 1, err
		}
		m.Output("done")
	}
	return 0, nil
}
```

- `args` are the words after `vgo hello`, as the user typed them. Read your own
  options from them, for example with the `flag` package.
- `vgo hello -h` shows the help from `Info` (name, synopsis, flags). vgo does not
  start the plugin for it.
- `env.ProjectDir()` is the directory of the `Vagrantfile`. It is empty outside a
  project.
- `Execute` and `Upload` need a running machine.
- `Execute` returns the exit status of the command in the machine. To see its
  output, set `Stdout` and `Stderr`.

## A provisioner

```go
type provisioner struct{ message string }

func (p *provisioner) Configure(ctx context.Context, settings sdk.Values) error {
	text, ok := settings["message"].(string)
	if !ok {
		return errors.New("message must be a string")
	}
	p.message = text
	return nil
}

func (p *provisioner) Provision(ctx context.Context, m sdk.Machine) error {
	m.Output(p.message)
	return nil
}
```

Add it to the plugin:

```go
Provisioners: []sdk.ProvisionerFactory{
	{Type: "hello", New: func() sdk.Provisioner { return &provisioner{} }},
},
```

The user writes:

```ruby
config.vm.provision "hello", message: "good morning"
```

- `Configure` checks the settings. vgo calls it before it creates or changes a
  machine, so it must change nothing. Refuse settings that you do not know.
- `Provision` runs when the machine is up: `vgo up` or `vgo provision`.
- vgo may start your program more than once. Do not keep data in memory from one
  run to the next.
- A plugin provisioner in the `Vagrantfile` of a box is ignored, with a warning.

## A synced folder

```go
type folder struct{}

func (folder) Usable(ctx context.Context, m sdk.Machine) error { return nil }

func (folder) Enable(ctx context.Context, m sdk.Machine, folders []sdk.Folder) error {
	for _, f := range folders {
		if err := m.Upload(ctx, f.HostPath, f.GuestPath); err != nil {
			return err
		}
	}
	return nil
}
```

Add it to the plugin:

```go
SyncedFolders: []sdk.SyncedFolderFactory{
	{Type: "hello", New: func() sdk.SyncedFolder { return folder{} }},
},
```

The user writes:

```ruby
config.vm.synced_folder "site", "/srv/site", type: "hello", "hello__owner": "vagrant"
```

- A plugin folder is used only when the folder names its `type`.
- `Usable` returns why the type cannot work with this machine, or `nil`.
- `Enable` runs after each boot. It can run again for a machine that has the
  files already, so it must be safe to run twice.
- `HostPath` is a full path on the host.
- Plugin folders work with the VirtualBox and Hyper-V providers, not with Docker.

## Settings from the Vagrantfile

A value has one of these Go types:

| In the Vagrantfile | In Go |
|---|---|
| `"text"`, `:symbol` | `string` |
| `true`, `false` | `bool` |
| `5` | `int64` |
| `1.5` | `float64` |
| `nil` | `nil` |
| `[1, 2]` | `[]any` |
| `{"a" => 1}` | `map[string]any` |

Always check the type of a value before you use it.

**Provisioner.** `config.vm.provision "<type>", key: value` puts `key` into
`settings`. A block works too:

```ruby
config.vm.provision "hello" do |h|
  h.message = "good morning"
end
```

vgo keeps these for itself and does not give them to the plugin: `type`, `run`,
`before`, `after`, `preserve_order`, `communicator_required`, and `id` (the old
way to name a provisioner).

**Synced folder.** Options are written `<type>__<option>`. The plugin gets them in
`Folder.Options` without the prefix: `"hello__owner"` arrives as `"owner"`. Put
the key in quotes if the type has a `-` in its name. Options such as `owner:` or
`mount_options:` without the prefix are refused for a plugin type, because the
plugin would not get them.

## Testing

`sdk.Env` and `sdk.Machine` are interfaces. Your test can give the plugin a fake
machine, so it needs no vgo and no virtual machine. The created project shows
how.

```go
type fakeMachine struct {
	sdk.Machine // the methods that the test does not need
	ran         []string
}

func (m *fakeMachine) Execute(ctx context.Context, c sdk.GuestCommand) (int, error) {
	m.ran = append(m.ran, c.Line)
	return 0, nil
}
```

**Quoting.** A line for `Execute` is run by a shell. Always quote values from the
`Vagrantfile` before you put them into a line. The created projects have a small
`quote` function for this.

## What is not supported

- **Providers.** A plugin cannot add a new kind of virtual machine.
- **Clean-up calls.** vgo does not call your plugin when a machine is destroyed.
- **Vagrant plugins.** Ruby plugins do not work in vgo, and vgo plugins do not
  work in Vagrant.
- **Replacing vgo.** A plugin cannot replace a built-in command or type, and two
  installed plugins cannot provide the same one.
- **`vgo cap`.** vgo has no list of named capabilities.

The plugin protocol has a version. If a new vgo changes it, build the plugin
again with the new `pkg/sdk`.
