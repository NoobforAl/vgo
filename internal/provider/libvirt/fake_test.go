package libvirt

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/NoobforAl/vgo/internal/process"
)

type fakeDomain struct {
	uuid, name, text string
	state            string // as virsh says it
	saved            bool
	snapshots        []string
	// ran are the snapshots of a running machine.
	ran map[string]bool
}

type fakeNetwork struct {
	name, text string
	active     bool
}

// fakeLibvirt stands for virsh and the libvirt behind it. It refuses a command
// or option that virsh does not have, or that vgo should not use.
type fakeLibvirt struct {
	mu       sync.Mutex
	domains  []*fakeDomain
	networks []*fakeNetwork
	volumes  map[string]volume // by pool and name: "default/x"
	content  map[string]string // of uploaded volumes
	calls    []string
	notes    []string

	// fail makes a command end with this message.
	fail    map[string]string
	noVirsh bool
	noKVM   bool
	noPool  bool
	stopped bool // the pool is not active
	free    uint64
	noLease bool
}

func newFake() *fakeLibvirt {
	return &fakeLibvirt{
		volumes: map[string]volume{}, content: map[string]string{}, fail: map[string]string{}, free: 1 << 40,
	}
}

func (f *fakeLibvirt) note(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notes = append(f.notes, text)
}

func (f *fakeLibvirt) LookPath(name string) (string, error) {
	if f.noVirsh || name != virshName {
		return "", errors.New("not found")
	}
	return "/usr/bin/virsh", nil
}

func (f *fakeLibvirt) Run(ctx context.Context, c process.Command) (process.Result, error) {
	if err := ctx.Err(); err != nil {
		return process.Result{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !c.NoTerminal || !slices.Contains(c.Env, "LC_ALL=C") {
		return process.Result{}, errors.New("virsh could ask at the terminal, or answer in another language")
	}
	if len(c.Args) < 4 || c.Args[0] != "--quiet" || c.Args[1] != "--connect" {
		return process.Result{}, fmt.Errorf("unexpected arguments %q", c.Args)
	}
	name := c.Args[3]
	options, flags := map[string]string{}, map[string]bool{}
	for _, a := range c.Args[4:] {
		a, ok := strings.CutPrefix(a, "--")
		if !ok {
			return process.Result{}, fmt.Errorf("%s: %q is not written as an option", name, a)
		}
		if key, value, ok := strings.Cut(a, "="); ok {
			options[key] = value
		} else {
			flags[a] = true
		}
	}
	input := ""
	if c.Stdin != nil {
		data, err := io.ReadAll(c.Stdin)
		if err != nil {
			return process.Result{}, err
		}
		input = string(data)
	}
	f.calls = append(f.calls, strings.Join(c.Args[3:], " "))
	if message, ok := f.fail[name]; ok {
		return process.Result{ExitCode: 1, Stderr: []byte("error: " + message + "\n")}, nil
	}
	out, err := f.do(name, options, flags, input)
	if err != nil {
		return process.Result{ExitCode: 1, Stderr: []byte("error: " + err.Error() + "\n")}, nil
	}
	return process.Result{Stdout: []byte(out)}, nil
}

func (f *fakeLibvirt) domain(uuid string) *fakeDomain {
	for _, d := range f.domains {
		if d.uuid == uuid {
			return d
		}
	}
	return nil
}

func (f *fakeLibvirt) network(name string) *fakeNetwork {
	for _, n := range f.networks {
		if n.name == name {
			return n
		}
	}
	return nil
}

func list[T any](all []T, name func(T) string) string {
	var out strings.Builder
	for _, x := range all {
		out.WriteString(name(x) + "\n")
	}
	// virsh ends its lists with an empty line.
	return out.String() + "\n"
}

func (f *fakeLibvirt) do(name string, o map[string]string, flags map[string]bool, input string) (string, error) {
	switch {
	case name == "uri":
		return "qemu:///system\n", nil
	case name == "domcapabilities":
		if o["virttype"] == "kvm" && f.noKVM {
			return "", errors.New("the accel 'kvm' is not supported")
		}
		return "<domainCapabilities/>", nil
	case strings.HasPrefix(name, "net-"):
		return f.net(name, o, flags, input)
	case strings.HasPrefix(name, "pool-"), strings.HasPrefix(name, "vol-"):
		return f.storage(name, o, input)
	case name == "list":
		return list(f.domains, func(d *fakeDomain) string { return d.uuid }), nil
	case name == "define":
		var view domainView
		if err := xml.Unmarshal([]byte(input), &view); err != nil {
			return "", err
		}
		for _, i := range view.Interfaces {
			if f.network(i.Source.Network) == nil {
				return "", fmt.Errorf("no network %q", i.Source.Network)
			}
		}
		if d := f.domain(view.UUID); d != nil {
			if d.state != "shut off" || d.saved {
				return "", errors.New("the machine is not off")
			}
			d.text = input
		} else {
			f.domains = append(f.domains, &fakeDomain{
				uuid: view.UUID, name: view.Name, text: input, state: "shut off", ran: map[string]bool{},
			})
		}
		f.notes = append(f.notes, "define")
		return "", nil
	}
	d := f.domain(o["domain"])
	if d == nil {
		return "", errors.New("failed to get domain")
	}
	expect := func(states ...string) error {
		if !slices.Contains(states, d.state) {
			return fmt.Errorf("cannot %s a machine that is %s", name, d.state)
		}
		f.notes = append(f.notes, name)
		return nil
	}
	switch name {
	case "dumpxml":
		return d.text, nil
	case "dominfo":
		saved := "no"
		if d.saved {
			saved = "yes"
		}
		return fmt.Sprintf("Id:             -\nUUID:           %s\nState:          %s\nManaged save:   %s\n\n", d.uuid, d.state, saved), nil
	case "start":
		if err := expect("shut off"); err != nil {
			return "", err
		}
		var view domainView
		if err := xml.Unmarshal([]byte(d.text), &view); err != nil {
			return "", err
		}
		for _, i := range view.Interfaces {
			if n := f.network(i.Source.Network); n == nil || !n.active {
				return "", fmt.Errorf("network %q is not active", i.Source.Network)
			}
		}
		d.state, d.saved = "running", false
	case "destroy":
		if err := expect("running", "paused", "crashed"); err != nil {
			return "", err
		}
		d.state = "shut off"
	case "resume":
		if err := expect("paused"); err != nil {
			return "", err
		}
		d.state = "running"
	case "managedsave":
		if err := expect("running", "paused"); err != nil {
			return "", err
		}
		d.state, d.saved = "shut off", true
	case "managedsave-remove":
		if err := expect("shut off"); err != nil {
			return "", err
		}
		d.saved = false
	case "undefine":
		if err := expect("shut off"); err != nil {
			return "", err
		}
		if d.saved && !flags["managed-save"] || len(d.snapshots) > 0 && !flags["snapshots-metadata"] {
			return "", errors.New("the machine has a saved state or snapshots")
		}
		f.domains = slices.DeleteFunc(f.domains, func(x *fakeDomain) bool { return x == d })
	case "snapshot-list":
		return list(d.snapshots, func(s string) string { return s }), nil
	case "snapshot-create-as":
		f.notes = append(f.notes, name)
		d.snapshots = append(d.snapshots, o["name"])
		d.ran[o["name"]] = d.state == "running"
	case "snapshot-revert", "snapshot-delete":
		i := slices.Index(d.snapshots, o["snapshotname"])
		if i < 0 {
			return "", errors.New("no such snapshot")
		}
		f.notes = append(f.notes, name)
		if name == "snapshot-delete" {
			d.snapshots = slices.Delete(d.snapshots, i, i+1)
		} else if d.state = "shut off"; d.ran[o["snapshotname"]] {
			d.state = "running"
		}
	default:
		return "", fmt.Errorf("unknown command %q", name)
	}
	return "", nil
}

func (f *fakeLibvirt) net(name string, o map[string]string, flags map[string]bool, input string) (string, error) {
	if name == "net-list" {
		all := slices.DeleteFunc(slices.Clone(f.networks), func(n *fakeNetwork) bool { return !n.active && !flags["all"] })
		return list(all, func(n *fakeNetwork) string { return n.name }), nil
	}
	if name == "net-define" {
		var n network
		if err := xml.Unmarshal([]byte(input), &n); err != nil {
			return "", err
		}
		f.networks = append(f.networks, &fakeNetwork{name: n.Name, text: input})
		return "", nil
	}
	n := f.network(o["network"])
	if n == nil {
		return "", errors.New("no such network")
	}
	switch name {
	case "net-dumpxml":
		return n.text, nil
	case "net-start":
		n.active = true
	case "net-destroy":
		n.active = false
	case "net-undefine":
		f.networks = slices.DeleteFunc(f.networks, func(x *fakeNetwork) bool { return x == n })
	case "net-dhcp-leases":
		if f.noLease {
			return "\n", nil
		}
		return " 2026-12-23 10:00:00   " + o["mac"] + "   ipv4   192.168.130.7/24   web   01:aa\n" +
			" 2026-12-23 09:00:00   " + o["mac"] + "   ipv4   192.168.130.6/24   -   -\n", nil
	default:
		return "", fmt.Errorf("unknown command %q", name)
	}
	return "", nil
}

func (f *fakeLibvirt) storage(name string, o map[string]string, input string) (string, error) {
	const folder = "/pool/"
	at := o["pool"] + "/" + o["vol"]
	switch name {
	case "pool-list":
		if f.noPool || f.stopped && len(f.calls) > 0 && !strings.Contains(f.calls[len(f.calls)-1], "--all") {
			return "\n", nil
		}
		return "default\nother\n\n", nil
	case "pool-refresh":
		return "", nil
	case "pool-dumpxml":
		return fmt.Sprintf("<pool type='dir'><available unit='bytes'>%d</available><target><path>%s</path></target></pool>", f.free, folder), nil
	case "vol-list":
		var out strings.Builder
		for _, key := range slices.Sorted(func(yield func(string) bool) {
			for k := range f.volumes {
				if !yield(k) {
					return
				}
			}
		}) {
			if v, ok := strings.CutPrefix(key, o["pool"]+"/"); ok {
				out.WriteString(" " + v + "   " + folder + v + "\n")
			}
		}
		return out.String() + "\n", nil
	case "vol-create":
		var v volume
		if err := xml.Unmarshal([]byte(input), &v); err != nil {
			return "", err
		}
		at += v.Name
		if _, ok := f.volumes[at]; ok {
			return "", errors.New("the volume exists")
		}
		v.Target.Path = folder + v.Name
		f.volumes[at] = v
		return "", nil
	}
	v, ok := f.volumes[at]
	if !ok {
		return "", errors.New("no such volume " + at)
	}
	switch name {
	case "vol-dumpxml":
		data, err := xml.Marshal(v)
		return string(data), err
	case "vol-upload":
		data, err := os.ReadFile(o["file"])
		f.content[at] = string(data)
		return "", err
	case "vol-delete":
		delete(f.volumes, at)
		delete(f.content, at)
		return "", nil
	}
	return "", fmt.Errorf("unknown command %q", name)
}
