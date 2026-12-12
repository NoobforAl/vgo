// SPDX-License-Identifier: MIT

package packagecmd

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/plugin"
	"github.com/NoobforAl/vgo/internal/ui"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

// ran records what the providers were asked to package.
type ran struct {
	machines []string
	bases    []string
	requests []core.PackageRequest
	// baseRun stands for the work of "--base".
	baseRun func(ctx context.Context) error
}

type packager struct {
	core.Provider
	m   core.MachineContext
	ran *ran
}

func (p packager) Action(name action.Name) (action.Chain, bool) {
	if name != "package" {
		return p.Provider.Action(name)
	}
	return action.Chain{{ID: "test.package", New: func() action.Middleware { return step(p) }}}, true
}

type step packager

func (s step) Call(ctx context.Context, r *action.Run, next action.Next) error {
	req, ok := core.PackageKey.Get(r)
	if !ok {
		return errors.New("no request")
	}
	s.ran.machines = append(s.ran.machines, s.m.Name())
	s.ran.requests = append(s.ran.requests, req)
	return next(ctx)
}

func setup(t *testing.T, vagrantfile string) (*harness.Harness, *ran, cli.Command) {
	t.Helper()
	h := harness.New(t, vagrantfile)
	got := &ran{}
	registry := &plugin.Registry{}
	machines := h.World.Descriptor("fake")
	inner := machines.New
	machines.New = func(m core.MachineContext) (core.Provider, error) {
		p, err := inner(m)
		return packager{p, m, got}, err
	}
	base := core.ProviderDescriptor{
		Name:   "virtualbox",
		Usable: machines.Usable,
		New:    machines.New,
		PackageBase: func(ctx context.Context, name string, req core.PackageRequest, _ ui.UI) error {
			got.bases = append(got.bases, name)
			got.requests = append(got.requests, req)
			if got.baseRun != nil {
				return got.baseRun(ctx)
			}
			return nil
		},
	}
	for _, d := range []core.ProviderDescriptor{machines, base} {
		if err := registry.RegisterProvider(d); err != nil {
			t.Fatal(err)
		}
	}
	return h, got, Command(registry)
}

func TestPackageTakesEveryFlag(t *testing.T) {
	h, got, cmd := setup(t, harness.Single)
	outside := filepath.Join(t.TempDir(), "far.txt")
	h.OK(cmd, "--output", "out/my.box", "--include", "a.txt,dir/b.txt", "--include", outside,
		"--info", "info.json", "--vagrantfile", "Vagrantfile.box")
	in := func(name string) string { return filepath.Join(h.Root, filepath.FromSlash(name)) }
	want := core.PackageRequest{
		Output: in("out/my.box"), Info: in("info.json"), Vagrantfile: in("Vagrantfile.box"),
		Include: []core.PackageFile{
			{Source: in("a.txt"), Dest: "a.txt"},
			{Source: in("dir/b.txt"), Dest: filepath.FromSlash("dir/b.txt")},
			{Source: outside, Dest: "far.txt"},
		},
	}
	if len(got.requests) != 1 || !reflect.DeepEqual(got.requests[0], want) {
		t.Errorf("requests = %+v, want %+v", got.requests, want)
	}
}

func TestPackageDefaultsAndPicksOneMachine(t *testing.T) {
	h, got, cmd := setup(t, harness.Multi)
	h.OK(cmd)
	h.OK(cmd, "web1")
	if want := []string{"db", "web1"}; !reflect.DeepEqual(got.machines, want) {
		t.Errorf("packaged %v, want %v", got.machines, want)
	}
	want := core.PackageRequest{Output: filepath.Join(h.Root, "package.box")}
	if !reflect.DeepEqual(got.requests[0], want) {
		t.Errorf("request = %+v", got.requests[0])
	}
}

func TestPackageBaseNeedsNoProject(t *testing.T) {
	h, got, cmd := setup(t, "")
	h.OK(cmd, "--base", "made by hand")
	if !reflect.DeepEqual(got.bases, []string{"made by hand"}) || len(got.machines) != 0 {
		t.Errorf("bases %v, machines %v", got.bases, got.machines)
	}
}

func TestPackageBaseStopsOnInterrupt(t *testing.T) {
	h, got, cmd := setup(t, "")
	got.baseRun = func(ctx context.Context) error {
		close(h.Interrupt)
		<-ctx.Done()
		return ctx.Err()
	}
	if _, err := h.Run(cmd, "--base", "x"); !errors.Is(err, action.ErrInterrupted) {
		t.Errorf("error = %v", err)
	}
}

func TestPackageRefusesWhatItWouldIgnore(t *testing.T) {
	h, got, cmd := setup(t, harness.Multi)
	for _, args := range [][]string{
		{"web1", "web2"}, {"--base", "x", "web1"}, {"--base", ""}, {"--output", ""}, {"--include", ""},
		{"--include", "a,"}, {"--info="}, {"--vagrantfile="}, {"--nope"},
	} {
		if _, err := h.Run(cmd, args...); !errors.Is(err, cli.ErrInvalidOptions) {
			t.Errorf("%q: %v", args, err)
		}
	}
	if len(got.requests) != 0 {
		t.Errorf("packaged: %v", got.requests)
	}
}
