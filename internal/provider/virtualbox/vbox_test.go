// SPDX-License-Identifier: MIT

package virtualbox

// A VirtualBox that exists only in memory. It understands the VBoxManage
// commands the provider runs and answers in VBoxManage's format.

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/NoobforAl/vgo/internal/process"
)

const suggested = "box-template"

type fakeVM struct {
	name, id, state string
	nics            map[int]string
	forwards        map[int][]string // adapter to "name,proto,hip,hp,gip,gp"
	additions       string
	macs            map[int]string
	// attached maps an adapter to the host-only, bridged or internal name.
	attached map[int]string
	leased   map[string]string // guest properties with an address
	shares   []string          // the names of the permanent shared folders
	// memory and cpus are the size of the machine, "" if never set.
	memory, cpus string
	// extra is state of the fake commands of a feature.
	extra map[string][]string
}

type fakeVBox struct {
	mu     sync.Mutex
	vms    []*fakeVM
	folder string
	next   int
	lines  []string // every command, without the program
	// fail answers a command that starts with the key instead of running it.
	// The count says how often; negative means always.
	fail   map[string]*failure
	onLine func(line string) // called before a command runs

	// The networks of the host, printed as VBoxManage does.
	hostOnly, dhcp, bridged string
	createFails             bool // "hostonlyif create" is refused
}

type failure struct {
	stderr string
	times  int
	// after runs the command before failing, as a half done one.
	after bool
}

func newFakeVBox(folder string) *fakeVBox {
	return &fakeVBox{folder: folder, fail: map[string]*failure{}}
}

func (f *fakeVBox) LookPath(string) (string, error) { return "VBoxManage", nil }

// add puts a machine there that vgo did not create.
func (f *fakeVBox) add(name, state string, forwards ...string) *fakeVM {
	f.mu.Lock()
	defer f.mu.Unlock()
	vm := f.create(name)
	vm.state, vm.forwards[1] = state, forwards
	return vm
}

func (f *fakeVBox) create(name string) *fakeVM {
	f.next++
	vm := &fakeVM{
		name: name, id: fmt.Sprintf("00000000-0000-0000-0000-%012d", f.next), state: "poweroff",
		nics: map[int]string{1: "nat"}, forwards: map[int][]string{}, additions: "7.2.22",
		macs: map[int]string{1: "080027000001"}, attached: map[int]string{},
		extra: map[string][]string{},
	}
	f.vms = append(f.vms, vm)
	return vm
}

func (f *fakeVBox) find(id string) *fakeVM {
	for _, vm := range f.vms {
		if vm.id == id {
			return vm
		}
	}
	return nil
}

func (f *fakeVBox) machines() []fakeVM {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []fakeVM
	for _, vm := range f.vms {
		out = append(out, *vm)
	}
	return out
}

func (f *fakeVBox) setState(id, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if vm := f.find(id); vm != nil {
		vm.state = state
	}
}

// note records what happened outside VirtualBox among the commands, to check
// the order.
func (f *fakeVBox) note(what string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lines = append(f.lines, what)
}

// ran returns the commands that start with the prefix.
func (f *fakeVBox) ran(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, line := range f.lines {
		if strings.HasPrefix(line, prefix) {
			out = append(out, line)
		}
	}
	return out
}

// changes returns the commands that change something.
func (f *fakeVBox) changes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, line := range f.lines {
		switch word, _, _ := strings.Cut(line, " "); {
		case word == "list", word == "showvminfo", word == "--version", word == "guestproperty",
			strings.HasSuffix(line, "--dry-run"), word == "folders", word == "provision", word == "guest":
		default:
			out = append(out, line)
		}
	}
	return out
}

func notFound(id string) process.Result {
	return process.Result{ExitCode: 1, Stderr: []byte("VBoxManage: error: Could not find a registered machine with UUID {" +
		id + "}\nVBoxManage: error: Details: code VBOX_E_OBJECT_NOT_FOUND (0x80bb0001)\n")}
}

func ok(stdout string) process.Result { return process.Result{Stdout: []byte(stdout)} }

func (f *fakeVBox) Run(_ context.Context, c process.Command) (process.Result, error) {
	line := strings.Join(c.Args, " ")
	if f.onLine != nil {
		f.onLine(line)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lines = append(f.lines, line)
	if !c.Shield {
		return process.Result{}, fmt.Errorf("command %q is not shielded", line)
	}
	for prefix, fail := range f.fail {
		if strings.HasPrefix(line, prefix) && fail.times != 0 {
			fail.times--
			if fail.after {
				f.run(c)
			}
			return process.Result{ExitCode: 1, Stderr: []byte(fail.stderr)}, nil
		}
	}
	res := f.run(c)
	if c.Stderr != nil {
		if _, err := c.Stderr.Write(res.Stderr); err != nil {
			return process.Result{}, err
		}
		res.Stderr = nil
	}
	return res, nil
}

// The hooks below let the test file of a feature teach the fake its commands,
// in an init function. They are called with the fake locked.
var (
	// fakeCommands answers by the first word of a command. A result of false
	// leaves the command to the fake.
	fakeCommands = map[string]func(f *fakeVBox, args []string) (process.Result, bool){}
	// fakeInfo adds lines to what "showvminfo" says about a machine.
	fakeInfo []func(vm *fakeVM) string
)

func (f *fakeVBox) run(c process.Command) process.Result {
	a := c.Args
	if answer, ok := fakeCommands[a[0]]; ok {
		if res, handled := answer(f, a); handled {
			return res
		}
	}
	switch a[0] {
	case "--version":
		return ok("7.2.22r175245\n")
	case "list":
		return f.list(a[1])
	case "import":
		return f.importAppliance(a[1:])
	case "setproperty":
		return ok("")
	case "hostonlyif":
		return f.hostOnlyIf(a[1:])
	case "dhcpserver":
		return ok("")
	case "showvminfo":
		vm := f.find(a[1])
		if vm == nil {
			return notFound(a[1])
		}
		return ok(showInfo(vm))
	}
	// The rest name a machine as their first argument or second one.
	i := 1
	if a[0] == "guestproperty" || a[0] == "sharedfolder" {
		i = 2
	}
	vm := f.find(a[i])
	if vm == nil {
		return notFound(a[i])
	}
	switch a[0] {
	case "guestproperty":
		if strings.Contains(a[3], "/Net/") {
			if address := vm.leased[a[3]]; address != "" {
				return ok("Value: " + address + "\n")
			}
			return ok("No value set!\n")
		}
		if vm.additions == "" {
			return ok("No value set!\n")
		}
		return ok("Value: " + vm.additions + "\n")
	case "modifyvm":
		f.modify(vm, a[2:])
	case "setextradata":
	case "sharedfolder":
		name := a[slices.Index(a, "--name")+1]
		switch exists := slices.Contains(vm.shares, name); {
		case a[1] == "add" && exists, a[1] == "remove" && !exists:
			return process.Result{ExitCode: 1, Stderr: []byte("VBoxManage: error: shared folder " + name + "\n")}
		case a[1] == "add":
			vm.shares = append(vm.shares, name)
		default:
			vm.shares = slices.DeleteFunc(vm.shares, func(s string) bool { return s == name })
		}
	case "startvm":
		vm.state = "running"
		return ok("VM \"" + vm.name + "\" has been successfully started.\n")
	case "controlvm":
		switch a[2] {
		case "poweroff":
			vm.state = "poweroff"
		case "resume":
			vm.state = "running"
		}
	case "discardstate":
		vm.state = "poweroff"
	case "unregistervm":
		if vm.state == "running" || vm.state == "paused" {
			return process.Result{ExitCode: 1, Stderr: []byte("VBoxManage: error: Cannot unregister a running machine\n")}
		}
		f.vms = slices.DeleteFunc(f.vms, func(o *fakeVM) bool { return o == vm })
	default:
		return process.Result{ExitCode: 1, Stderr: []byte("VBoxManage: error: unknown command " + a[0] + "\n")}
	}
	return ok("")
}

// unconfigured is the address of an adapter that was just made.
const unconfigured = "IPAddress:       169.254.1.1\nNetworkMask:     255.255.0.0"

// hostOnlyIf creates an adapter, or gives one its address.
func (f *fakeVBox) hostOnlyIf(a []string) process.Result {
	if a[0] == "ipconfig" {
		f.hostOnly = strings.Replace(f.hostOnly, unconfigured,
			"IPAddress:       "+a[3]+"\nNetworkMask:     "+a[5], 1)
		return ok("")
	}
	if f.createFails {
		return process.Result{ExitCode: 1, Stderr: []byte("VBoxManage: error: E_ACCESSDENIED\n")}
	}
	f.hostOnly += "Name:            vboxnet9\n" + unconfigured + "\n\n"
	return ok("Interface 'vboxnet9' was successfully created\n")
}

func (f *fakeVBox) list(what string) process.Result {
	switch what {
	case "hostonlyifs":
		return ok(f.hostOnly)
	case "dhcpservers":
		return ok(f.dhcp)
	case "bridgedifs":
		return ok(f.bridged)
	}
	if what == "systemproperties" {
		return ok("API version:                     7_2\nDefault machine folder:          " + f.folder + "\n")
	}
	var b strings.Builder
	for _, vm := range f.vms {
		if what == "vms" || vm.state == "running" {
			fmt.Fprintf(&b, "%q {%s}\n", vm.name, vm.id)
		}
	}
	return ok(b.String())
}

func (f *fakeVBox) importAppliance(a []string) process.Result {
	if a[len(a)-1] == "--dry-run" {
		return ok("Virtual system 0:\n 1: Suggested VM name \"" + suggested + "\"\n" +
			"3: Suggested VM settings file name \"/vms/" + suggested + "/" + suggested + ".vbox\"\n" +
			"11: Hard disk image: source image=disk.vmdk, target path=disk.vmdk, controller=10;port=0\n")
	}
	name := ""
	for i, arg := range a {
		if arg == "--vmname" {
			name = a[i+1]
		}
	}
	f.create(name)
	return process.Result{Stderr: []byte("0%...100%\nInterpreting box.ovf...\nOK.\n0%...50%...100%\n")}
}

func (f *fakeVBox) modify(vm *fakeVM, a []string) {
	for i := 0; i < len(a); i++ {
		switch {
		case a[i] == "--memory":
			vm.memory = a[i+1]
			i++
		case a[i] == "--cpus":
			vm.cpus = a[i+1]
			i++
		case a[i] == "--name":
			vm.name = a[i+1]
			i++
		case strings.HasPrefix(a[i], "--natpf"):
			n, err := strconv.Atoi(a[i][len("--natpf"):])
			if err != nil {
				continue
			}
			if a[i+1] == "delete" {
				vm.forwards[n] = slices.DeleteFunc(vm.forwards[n], func(rule string) bool {
					return strings.HasPrefix(rule, a[i+2]+",")
				})
				i += 2
				continue
			}
			vm.forwards[n] = append(vm.forwards[n], a[i+1])
			i++
		case strings.HasPrefix(a[i], "--nictype"):
			i++
		case strings.HasPrefix(a[i], "--macaddress"):
			if n, err := strconv.Atoi(a[i][len("--macaddress"):]); err == nil {
				vm.macs[n] = a[i+1]
			}
			i++
		case strings.HasPrefix(a[i], "--hostonlyadapter"), strings.HasPrefix(a[i], "--bridgeadapter"),
			strings.HasPrefix(a[i], "--intnet"):
			if n, err := strconv.Atoi(a[i][len(a[i])-1:]); err == nil {
				vm.attached[n] = a[i+1]
			}
			i++
		case strings.HasPrefix(a[i], "--nic"):
			n, err := strconv.Atoi(a[i][len("--nic"):])
			if err == nil {
				vm.nics[n] = a[i+1]
				if vm.macs[n] == "" {
					vm.macs[n] = fmt.Sprintf("080027AB000%d", n)
				}
			}
			i++
		}
	}
}

func showInfo(vm *fakeVM) string {
	var b strings.Builder
	fmt.Fprintf(&b, "name=%q\nVMState=%q\n", vm.name, vm.state)
	if vm.memory != "" {
		fmt.Fprintf(&b, "memory=%s\n", vm.memory)
	}
	if vm.cpus != "" {
		fmt.Fprintf(&b, "cpus=%s\n", vm.cpus)
	}
	for n := 1; n <= maxAdapters; n++ {
		kind := vm.nics[n]
		if kind == "" {
			kind = "none"
		}
		fmt.Fprintf(&b, "nic%d=%q\n", n, kind)
		if kind != "none" {
			fmt.Fprintf(&b, "macaddress%d=%q\n", n, vm.macs[n])
		}
		if kind == kindHostOnly {
			fmt.Fprintf(&b, "hostonlyadapter%d=%q\n", n, vm.attached[n])
		}
		for i, rule := range vm.forwards[n] {
			fmt.Fprintf(&b, "Forwarding(%d)=%q\n", i, rule)
		}
	}
	for i, name := range vm.shares {
		fmt.Fprintf(&b, "SharedFolderNameMachineMapping%d=%q\n", i+1, name)
	}
	for _, extra := range fakeInfo {
		b.WriteString(extra(vm))
	}
	return b.String()
}
