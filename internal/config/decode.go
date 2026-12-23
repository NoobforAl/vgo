// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"fmt"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// place is where a node list stands, which limits what it may say.
type place int

const (
	inTop place = iota
	inBox
	inMachine
	inOverride
)

// decoder turns source nodes into fragments and collects the problems.
type decoder struct {
	diags     source.Diagnostics
	sensitive []string
	anonymous int  // counts networks without an ID
	fromBox   bool // the file in hand is the Vagrantfile of a box
	plugins   PluginTypes
}

func (d *decoder) errorf(pos source.Pos, format string, args ...any) {
	d.diags = append(d.diags, source.Errorf(pos, format, args...)...)
}

// missingf is errorf for a feature of Vagrant that vgo does not have yet.
func (d *decoder) missingf(pos source.Pos, format string, args ...any) {
	d.errorf(pos, format, args...)
	d.diags[len(d.diags)-1].NotImplemented = true
}

func (d *decoder) warnf(pos source.Pos, format string, args ...any) {
	d.diags = append(d.diags, source.Diagnostic{Severity: source.Warning, Pos: pos, Message: fmt.Sprintf(format, args...)})
}

// assign reads one key of a table into dst. Scope names the thing being set.
func assign[S any](d *decoder, t fields[S], dst *S, scope, name string, v source.Value, pos source.Pos) {
	f, ok := t.find(name)
	if !ok {
		d.errorf(pos, "unknown key %q in %s; accepted: %s", name, scope, t.names())
		return
	}
	if v.Pos.Line == 0 {
		v.Pos = pos
	}
	if err := f.set(dst, v, pos); err != nil {
		d.errorf(v.Pos, "%s.%s: %v", scope, name, err)
	}
}

// fragment is what one configure block says. Layers merge fragment by fragment.
type fragment struct {
	cfg       Config
	machines  []string // in definition order
	subs      map[string]*subMachine
	providers []string // in order of first mention
	vbox      []*VirtualBox
	docker    []*Docker
	hyperv    []*HyperV
	libvirt   []*Libvirt
	plugged   map[string][]map[string]any // the settings of plugin providers
	pushes    []*pushDef
	overrides map[string][]*fragment
}

// subMachine is everything said about one machine by vm.define.
type subMachine struct {
	primary, autostart Value[bool]
	blocks             []*fragment
	pos                source.Pos
}

func newFragment() *fragment {
	return &fragment{
		subs:      map[string]*subMachine{},
		overrides: map[string][]*fragment{},
		plugged:   map[string][]map[string]any{},
	}
}

// merged merges fragments, lowest precedence first, into a new one.
func merged(layers []*fragment) *fragment {
	out := newFragment()
	for _, l := range layers {
		out.merge(l)
	}
	return out
}

// merge adds a higher layer. It never changes src.
func (f *fragment) merge(src *fragment) {
	f.cfg.VM.merge(&src.cfg.VM)
	f.cfg.SSH.merge(&src.cfg.SSH)
	winrmFields.merge(&f.cfg.WinRM, &src.cfg.WinRM)
	rdpFields.merge(&f.cfg.RDP, &src.cfg.RDP)
	nfsFields.merge(&f.cfg.NFS, &src.cfg.NFS)
	smbFields.merge(&f.cfg.SMB, &src.cfg.SMB)
	vagrantFields.merge(&f.cfg.Vagrant, &src.cfg.Vagrant)
	f.cfg.Trigger.merge(&src.cfg.Trigger)

	for _, name := range src.machines {
		from := src.subs[name]
		if from == nil {
			continue
		}
		f.define(name, from.pos).add(from)
	}

	for _, p := range src.providers {
		f.mention(p)
	}
	f.vbox = append(f.vbox, src.vbox...)
	f.docker = append(f.docker, src.docker...)
	f.hyperv = append(f.hyperv, src.hyperv...)
	f.libvirt = append(f.libvirt, src.libvirt...)
	for name, blocks := range src.plugged {
		f.plugged[name] = append(f.plugged[name], blocks...)
	}
	f.pushes = append(f.pushes, src.pushes...)
	for name, blocks := range src.overrides {
		f.overrides[name] = append(f.overrides[name], blocks...)
	}
}

func (f *fragment) mention(provider string) {
	if !slices.Contains(f.providers, provider) {
		f.providers = append(f.providers, provider)
	}
}

func (f *fragment) define(name string, pos source.Pos) *subMachine {
	sub := f.subs[name]
	if sub == nil {
		sub = &subMachine{pos: pos}
		f.subs[name] = sub
		f.machines = append(f.machines, name)
	}
	return sub
}

// add appends the blocks of a later definition; its options win.
func (s *subMachine) add(from *subMachine) {
	if from.primary.State != Unset {
		s.primary = from.primary
	}
	if from.autostart.State != Unset {
		s.autostart = from.autostart
	}
	s.blocks = append(s.blocks, from.blocks...)
}

// block decodes one configure block, or the body of a block inside it.
func (d *decoder) block(nodes []source.Node, where place) *fragment {
	f := newFragment()
	for _, n := range nodes {
		switch n := n.(type) {
		case source.Setting:
			d.setting(f, n)
		case source.Call:
			d.call(f, n, where)
		default:
			d.errorf(source.Pos{}, "unsupported configuration node %T", n)
		}
	}
	return f
}

// namespaces that Vagrant has and vgo does not yet read.
var namespaces = map[string]string{
	"winssh":  "not built; Windows guests are reached with the winrm communicator",
	"windows": "not built",
	"package": "not built", "solaris": "not built",
	"solaris11": "not built", "smartos": "not built",
}

func (d *decoder) unknown(path []string, pos source.Pos) {
	name := strings.Join(path, ".")
	if len(path) > 0 {
		if phase, ok := namespaces[path[0]]; ok {
			d.missingf(pos, "config.%s is not implemented yet: the %q namespace is %s", name, path[0], phase)
			return
		}
	}
	d.errorf(pos, "unknown configuration key %q; the accepted namespaces are vm, ssh, winrm, rdp, nfs, smb and vagrant", name)
}

// notImplementedVM are the vm keys that vgo does not have yet.
var notImplementedVM = map[string]string{
	"clone": "cloning from a box",
}

// unsupported vm keys that Vagrant knows.
var unsupportedVM = map[string]string{
	"box_extra_download_options": "it is read-only; set vm.box_download_options",
}

// hostSSHSettings run programs on this computer or hand something of it to the
// guest. A box is downloaded from others, so its Vagrantfile may not set them,
// which Vagrant allows.
var hostSSHSettings = []string{
	"config", "extra_args", "forward_agent", "forward_env", "forward_x11", "proxy_command", "ssh_command",
}

var vmMethods = []string{"network", "synced_folder", "provider", "provision", "disk", "cloud_init", "define"}

func (d *decoder) setting(f *fragment, s source.Setting) {
	p := s.Path
	switch {
	case len(p) == 2 && p[0] == "vm":
		name := p[1]
		if name == "host_name" {
			name = "hostname"
		}
		if what, ok := notImplementedVM[name]; ok {
			d.missingf(s.Pos, "vm.%s is not implemented yet: %s", name, what)
		} else if why, ok := unsupportedVM[name]; ok {
			d.errorf(s.Pos, "vm.%s is not supported: %s", name, why)
		} else if slices.Contains(vmMethods, name) {
			d.errorf(s.Pos, "vm.%s is a method or block, not a setting", name)
		} else {
			assign(d, vmFields, &f.cfg.VM, "vm", name, s.Value, s.Pos)
			if d.fromBox && name == "allowed_synced_folder_types" {
				d.boxFolderTypes(&f.cfg.VM, s.Pos)
			}
		}
	case d.fromBox && len(p) > 1 && p[0] == "ssh" && slices.Contains(hostSSHSettings, p[len(p)-1]):
		d.warnf(s.Pos, "config.%s in a box Vagrantfile is ignored, because it acts on this computer; "+
			"set it in your own Vagrantfile", strings.Join(p, "."))
	case len(p) == 2 && p[0] == "ssh":
		assign(d, sshFields, &f.cfg.SSH, "ssh", p[1], s.Value, s.Pos)
	case len(p) == 3 && p[0] == "ssh" && p[1] == "default":
		assign(d, connectFields, &f.cfg.SSH.Default, "ssh.default", p[2], s.Value, s.Pos)
	case d.fromBox && len(p) == 2 && p[0] == "winrm" && slices.Contains(boxWinRMSettings, p[1]):
		d.warnf(s.Pos, "config.%s in a box Vagrantfile is ignored, because it says where vgo connects; "+
			"set it in your own Vagrantfile", strings.Join(p, "."))
	case len(p) == 2 && p[0] == "winrm":
		assign(d, winrmFields, &f.cfg.WinRM, "winrm", p[1], s.Value, s.Pos)
	case len(p) == 2 && p[0] == "rdp":
		assign(d, rdpFields, &f.cfg.RDP, "rdp", p[1], s.Value, s.Pos)
	case d.fromBox && len(p) == 2 && p[0] == "nfs" && slices.Contains(boxNFSSettings, p[1]):
		d.warnf(s.Pos, "config.%s in a box Vagrantfile is ignored, because it acts on this computer; "+
			"set it in your own Vagrantfile", strings.Join(p, "."))
	case len(p) == 2 && p[0] == "nfs":
		assign(d, nfsFields, &f.cfg.NFS, "nfs", p[1], s.Value, s.Pos)
	case len(p) == 2 && p[0] == "smb":
		assign(d, smbFields, &f.cfg.SMB, "smb", p[1], s.Value, s.Pos)
	case len(p) == 2 && p[0] == "vagrant":
		assign(d, vagrantFields, &f.cfg.Vagrant, "vagrant", p[1], s.Value, s.Pos)
		d.vagrantNotes(&f.cfg.Vagrant, p[1], s.Pos)
	default:
		d.unknown(p, s.Pos)
	}
}

func (d *decoder) call(f *fragment, c source.Call, where place) {
	switch strings.Join(c.Path, ".") {
	case "vm.network":
		d.network(&f.cfg.VM, c)
	case "vm.synced_folder":
		d.syncedFolder(&f.cfg.VM, c)
	case "vm.provider":
		d.provider(f, c, where)
	case "vm.provision":
		d.provision(&f.cfg.VM, c)
	case "vm.disk":
		d.disk(&f.cfg.VM, c)
	case "vm.cloud_init":
		d.cloudInit(&f.cfg.VM, c)
	case "vm.define":
		d.defineCall(f, c, where)
	case "push.define":
		d.pushCall(f, c, where)
	case "trigger.before", "trigger.after":
		d.trigger(&f.cfg.Trigger, c)
	default:
		d.unknown(c.Path, c.Pos)
	}
}

// noBlock reports a block on a call that takes none.
func (d *decoder) noBlock(c source.Call) {
	if c.Block != nil && (len(c.Block.Body) > 0 || c.Block.HasOverride) {
		d.errorf(c.Block.Pos, "%s does not take a block", strings.Join(c.Path, "."))
	}
}

// bodyEntries returns the plain settings of a block as key and value pairs.
func (d *decoder) bodyEntries(b *source.Block, scope string) []source.Entry {
	if b == nil {
		return nil
	}
	var out []source.Entry
	for _, n := range b.Body {
		s, ok := n.(source.Setting)
		if !ok || len(s.Path) != 1 {
			d.errorf(n.Position(), "only plain settings are accepted inside a %s block", scope)
			continue
		}
		out = append(out, source.Entry{Key: s.Path[0], Value: s.Value, Pos: s.Pos})
	}
	return out
}

// argName reads the i-th argument of a call as a name.
func (d *decoder) argName(c source.Call, i int, what string) (string, bool) {
	if i >= len(c.Args) {
		d.errorf(c.Pos, "%s needs %s", strings.Join(c.Path, "."), what)
		return "", false
	}
	s, err := readName(c.Args[i])
	if err != nil || s == "" {
		d.errorf(c.Pos, "%s: %s must be a non-empty string or symbol", strings.Join(c.Path, "."), what)
		return "", false
	}
	return s, true
}

func (d *decoder) maxArgs(c source.Call, n int) {
	if len(c.Args) > n {
		d.errorf(c.Pos, "%s takes at most %d arguments, got %d", strings.Join(c.Path, "."), n, len(c.Args))
	}
}

func (d *decoder) defineCall(f *fragment, c source.Call, where place) {
	switch where {
	case inBox:
		d.warnf(c.Pos, "vm.define in a box Vagrantfile has no effect")
		return
	case inMachine, inOverride:
		d.errorf(c.Pos, "vm.define cannot be used inside a machine or provider override block")
		return
	case inTop:
	}
	d.maxArgs(c, 1)
	name, ok := d.argName(c, 0, "a machine name")
	if !ok {
		return
	}
	sub := &subMachine{pos: c.Pos}
	for _, e := range c.Kwargs {
		switch e.Key {
		case "primary":
			assign(d, subFields, sub, "vm.define", e.Key, e.Value, e.Pos)
		case "autostart":
			assign(d, subFields, sub, "vm.define", e.Key, e.Value, e.Pos)
		case "config_version":
			if v, err := readText(e.Value); err != nil || v != "2" {
				d.errorf(e.Pos, `vm.define: only config_version "2" is supported`)
			}
		default:
			d.errorf(e.Pos, "unknown option %q for vm.define; accepted: autostart, config_version, primary", e.Key)
		}
	}
	if c.Block != nil {
		sub.blocks = []*fragment{d.block(c.Block.Body, inMachine)}
		if c.Block.HasOverride {
			d.errorf(c.Block.Pos, "vm.define takes a block with one parameter")
		}
	}
	f.define(name, c.Pos).add(sub)
}

var subFields = fields[subMachine]{
	key("primary", func(s *subMachine) *Value[bool] { return &s.primary }, readBool),
	key("autostart", func(s *subMachine) *Value[bool] { return &s.autostart }, readBool),
}
