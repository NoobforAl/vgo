package plugincmd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/config/load"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/pluginhost"
	"github.com/NoobforAl/vgo/internal/pluginproto"
	"github.com/NoobforAl/vgo/internal/pluginstore"
	"github.com/NoobforAl/vgo/pkg/sdk"
)

// runner is what running a plugin command needs.
type runner struct {
	store    *pluginstore.Store
	registry core.Registry
	connect  project.Connector
	detect   project.GuestDetector
}

// Register adds the commands of the installed plugins to app. It reads their
// records and starts no plugin: one is started when its command runs. A command
// that vgo has already is never replaced. The warnings say what was left out.
func Register(app *cli.App, store *pluginstore.Store, registry core.Registry,
	connect project.Connector, detect project.GuestDetector,
) (warnings []string) {
	plugins, warnings, err := store.List()
	if err != nil {
		return []string{err.Error()}
	}
	r := runner{store: store, registry: registry, connect: connect, detect: detect}
	for _, p := range plugins {
		for _, c := range p.Commands {
			if !app.Add(r.command(p, c)) {
				warnings = append(warnings, fmt.Sprintf(
					"The command %q of the plugin %q is left out: there is a command of that name already.",
					c.Name, p.Name))
			}
		}
	}
	return warnings
}

// command is the entry of one plugin command in the table of vgo.
func (r runner) command(p pluginstore.Plugin, c pluginproto.Command) cli.Command {
	return cli.Command{
		Name:     c.Name,
		Synopsis: oneLine(c.Synopsis),
		Primary:  true,
		Run: func(ctx context.Context, inv *cli.Invocation) (int, error) {
			// The help comes from the record, so that asking for it runs nothing.
			if wantsHelp(inv.Args) {
				inv.UI.Output(help(p, c))
				return 0, nil
			}
			return r.run(ctx, inv, p, c.Name)
		},
	}
}

// wantsHelp reports whether "-h" or "--help" comes before any "--".
func wantsHelp(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "--":
			return false
		case "-h", "--help":
			return true
		}
	}
	return false
}

// help is the usage of a plugin command, as its record describes it.
func help(p pluginstore.Plugin, c pluginproto.Command) string {
	var out strings.Builder
	out.WriteString("Usage: vgo " + c.Name + " [<args>]")
	if synopsis := oneLine(c.Synopsis); synopsis != "" {
		out.WriteString("\n\n" + synopsis)
	}
	var names []string
	width := 0
	for _, f := range c.Flags {
		name := "    --" + oneLine(f.Name)
		if f.Short != "" {
			name = "-" + oneLine(f.Short) + ", --" + oneLine(f.Name)
		}
		if f.TakesValue {
			name += " <value>"
		}
		names = append(names, name)
		width = max(width, len(name))
	}
	if len(names) > 0 {
		out.WriteString("\n\nOptions:\n")
		for i, f := range c.Flags {
			out.WriteString("\n" + strings.TrimRight(fmt.Sprintf("    %-*s   %s", width, names[i], oneLine(f.Usage)), " "))
		}
	}
	return out.String() + fmt.Sprintf("\n\nThis command comes from the plugin %q %s", p.Name, oneLine(p.Version))
}

// run starts the plugin and runs its command.
func (r runner) run(ctx context.Context, inv *cli.Invocation, p pluginstore.Plugin,
	name string,
) (status int, err error) {
	e := &env{runner: r, inv: inv, finder: project.NewFinder(inv, r.registry)}
	local, err := e.finder.Local()
	switch {
	// Outside a project a command still runs; asking for the machines fails.
	case errors.Is(err, load.ErrNoEnvironment):
	case err != nil:
		return 1, err //nolint:wrapcheck // already a message for the user
	default:
		e.dir = local.Loaded.Root
	}

	client, err := r.store.Start(ctx, p, func(line string) { inv.UI.Error(line) })
	if err != nil {
		return 1, err //nolint:wrapcheck // already names the plugin
	}
	defer func() {
		closeErr := errors.Join(client.Close(), e.close())
		if err == nil && closeErr != nil {
			status, err = 1, fmt.Errorf("plugin %q: %w", p.Name, closeErr)
		}
	}()

	status, err = client.RunCommand(ctx, e, name, inv.Args)
	if err == nil {
		return status, nil
	}
	// What vgo told the plugin, such as that a machine is not running, is shown
	// as vgo shows it elsewhere when the plugin passes it on.
	if own := e.cause(err); own != nil {
		return 1, own
	}
	return 1, fmt.Errorf("plugin %q: %w", p.Name, err)
}

// env is what a running plugin command sees of vgo.
type env struct {
	runner
	inv    *cli.Invocation
	finder *project.Finder
	dir    string

	mu       sync.Mutex
	machines []*pluginhost.Machine
	listed   bool
	failures []error // what vgo answered the plugin with
}

var _ sdk.Env = (*env)(nil)

// Output shows a line of the plugin. The UI masks secrets.
func (e *env) Output(msg string) { e.inv.UI.Info(msg) }

// Error shows a line of the plugin on standard error.
func (e *env) Error(msg string) { e.inv.UI.Error(msg) }

// ProjectDir is the directory of the project, or empty outside one.
func (e *env) ProjectDir() string { return e.dir }

// Machines returns the machines of the project. None is connected to until the
// plugin needs its guest.
func (e *env) Machines(ctx context.Context) ([]sdk.Machine, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.listed {
		selected, err := e.finder.Select(ctx, nil, core.TargetOptions{})
		if err != nil {
			e.failures = append(e.failures, err)
			return nil, err //nolint:wrapcheck // already a message for the user
		}
		for _, m := range selected.Machines {
			e.machines = append(e.machines, &pluginhost.Machine{
				MachineName:  m.Name(),
				ProviderName: m.ProviderName(),
				Say:          m.UI().Info,
				Connect: func(ctx context.Context) (core.Communicator, error) {
					c, err := e.dial(ctx, m)
					if err != nil {
						e.failed(err)
					}
					return c, err
				},
			})
		}
		e.listed = true
	}
	out := make([]sdk.Machine, 0, len(e.machines))
	for _, m := range e.machines {
		out = append(out, m)
	}
	return out, nil
}

// dial returns the communicator of a machine that is running.
func (e *env) dial(ctx context.Context, m *core.Machine) (core.Communicator, error) {
	st, err := m.State(ctx)
	switch {
	case err != nil:
		return nil, err //nolint:wrapcheck // already names the machine
	case st.ID == core.StateNotCreated:
		return nil, project.ErrVMNotCreated
	case st.ID != project.Running:
		return nil, project.ErrVMNotRunning
	}
	c, err := project.Connect(e.inv, m, e.connect)
	if err != nil {
		return nil, err //nolint:wrapcheck // already names the machine
	}
	// Plugins write commands for a shell, so the system has to be known.
	if _, err := e.detect(ctx, c, m.Config().VM.Guest.V); err != nil {
		return nil, errors.Join(
			fmt.Errorf("detect the guest system of machine %q: %w", m.Name(), err), c.Close())
	}
	return c, nil
}

func (e *env) failed(err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.failures = append(e.failures, err)
}

// cause returns the error of vgo that the plugin answered with, or nil if its
// words are its own.
func (e *env) cause(answer error) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, own := range e.failures {
		if strings.Contains(answer.Error(), own.Error()) {
			return own
		}
	}
	return nil
}

// close ends the connections that were made.
func (e *env) close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	var errs []error
	for _, m := range e.machines {
		errs = append(errs, m.Close())
	}
	return errors.Join(errs...)
}
