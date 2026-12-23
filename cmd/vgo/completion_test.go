package main

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/autocomplete"
	"github.com/NoobforAl/vgo/internal/command/box"
	"github.com/NoobforAl/vgo/internal/command/doctor"
	"github.com/NoobforAl/vgo/internal/command/download"
	"github.com/NoobforAl/vgo/internal/command/install"
	plugincmd "github.com/NoobforAl/vgo/internal/command/plugin"
	"github.com/NoobforAl/vgo/internal/command/push"
	"github.com/NoobforAl/vgo/internal/command/validate"
	"github.com/NoobforAl/vgo/internal/command/verify"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/plugin"
	"github.com/NoobforAl/vgo/internal/pluginstore"
	"github.com/NoobforAl/vgo/internal/process/processtest"
	"github.com/NoobforAl/vgo/internal/ui/uitest"
)

// The subcommands as a usage text lists them.
var listed = regexp.MustCompile(`(?m)^     ([a-z-]+)`)

// What cli.Completion says must be true of the commands: every subcommand is
// there, and every option it names. Asking for it must do nothing else.
func TestCompletionMatchesTheCommands(t *testing.T) {
	registry := &plugin.Registry{}
	runner := &processtest.Fake{}
	home := t.TempDir()
	host := platform.Platform{
		LookupEnv:   func(string) (string, bool) { return "", false },
		UserHomeDir: func() (string, error) { return home, nil },
	}
	plugins := pluginstore.New(pluginstore.Options{Platform: host, Runner: runner})
	app := cli.NewApp(append(machineCommands(registry),
		doctor.Command(), install.Command(), validate.Command(), verify.Command(),
		download.Command(), box.Command(), plugincmd.Command(registry, plugins), push.Command(),
		autocomplete.Command(autocomplete.Sources{}))...)

	for _, c := range app.Commands() {
		if c.Run == nil {
			if c.Unsupported == "" {
				t.Errorf("%s does not run: is it missing in this test?", c.Name)
			}
			continue
		}
		if c.Completion == nil {
			t.Errorf("%s has no completion", c.Name)
			continue
		}
		ui := &uitest.Recorder{}
		inv := cli.Invocation{UI: ui, Platform: host, Runner: runner}
		check := func(sub string, about cli.Completion) {
			options := cli.Options(context.Background(), inv, c, sub)
			if options == nil {
				if c.Name != "help" {
					t.Errorf("%s %s does not give its options", c.Name, sub)
				}
				return
			}
			for name, values := range about.Flags {
				f := options.Lookup(name)
				if f == nil || f.NoOptDefVal != "" {
					t.Errorf("%s %s has no option --%s with a value", c.Name, sub, name)
					continue
				}
				// A new type of plugin must be added in both places.
				if c.Name == "plugin" && name == "type" {
					_, types, _ := strings.Cut(f.Usage, ": ")
					for kind := range strings.FieldsSeq(strings.NewReplacer(",", " ", " or ", " ").Replace(types)) {
						if !slices.Contains(values.Fixed, kind) {
							t.Errorf("--type %s is not completed", kind)
						}
					}
				}
			}
			for _, name := range about.Without {
				if options.Lookup(name) == nil {
					t.Errorf("%s %s has no option --%s", c.Name, sub, name)
				}
			}
		}
		if len(c.Completion.Subs) == 0 {
			check("", *c.Completion)
		}
		var subs []string
		for _, s := range c.Completion.Subs {
			check(s.Name, s.Completion)
			subs = append(subs, s.Name)
		}
		if ui.Text() != "" || len(runner.Calls()) != 0 {
			t.Errorf("asking %s for its options printed %q and ran %v", c.Name, ui.Text(), runner.Calls())
		}
		if c.Name == "help" {
			continue
		}

		inv.Args = []string{"-h"}
		if _, err := c.Run(context.Background(), &inv); err != nil {
			t.Fatal(err)
		}
		var want []string
		if strings.Contains(ui.Text(), "ubcommands:") {
			for _, m := range listed.FindAllStringSubmatch(ui.Text(), -1) {
				want = append(want, m[1])
			}
		}
		slices.Sort(want)
		slices.Sort(subs)
		if !slices.Equal(subs, want) {
			t.Errorf("%s has the subcommands %q, completion says %q", c.Name, want, subs)
		}
	}
}
