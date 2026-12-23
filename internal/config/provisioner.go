// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"regexp"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// provisionerTypes are the types Vagrant ships. "container" is one a file may
// name, though it does nothing in Vagrant; vgo refuses it.
var provisionerTypes = []string{
	"shell", "file", "ansible", "ansible_local", "cfengine", "chef_apply", "chef_client",
	"chef_solo", "chef_zero", "container", "docker", "podman", "puppet", "puppet_server", "salt",
}

// Provisioner is one vm.provision entry.
type Provisioner struct {
	Name                 string // empty when unnamed
	Type                 string
	Run                  Value[string] // "once", "always" or "never"
	Before, After        Value[Anchor]
	PreserveOrder        Value[bool]
	CommunicatorRequired Value[bool]
	Pos                  source.Pos

	Shell *Shell           // set when Type is "shell"
	File  *FileProvisioner // set when Type is "file"
	// Container is set when Type is "docker" or "podman".
	Container *Container
	// Ansible is set when Type is "ansible" or "ansible_local".
	Ansible *Ansible
	// Chef is set for chef_solo, chef_zero, chef_client and chef_apply.
	Chef *Chef
	// Puppet is set for puppet and puppet_server.
	Puppet   *Puppet
	Salt     *Salt     // set when Type is "salt"
	CFEngine *CFEngine // set when Type is "cfengine"

	// Plugin says that a plugin provides the type.
	Plugin bool
	// Settings is what the plugin is given. A value is a string, bool, int64,
	// float64, nil, []any or map[string]any. After Resolve it is never nil when
	// Plugin is set; otherwise it is nil.
	Settings map[string]any
}

// Anchor is what a provisioner runs before or after.
type Anchor struct {
	Name      string // a provisioner name, empty for Each and All
	Each, All bool
}

// Shell configures the shell provisioner.
type Shell struct {
	Inline, Path   Value[string]
	Args           Value[ShellArgs]
	Env            Value[[]EnvVar]
	Privileged     Value[bool]
	UploadPath     Value[string]
	Binary         Value[bool]
	KeepColor      Value[bool]
	Sensitive      Value[bool]
	Reboot, Reset  Value[bool]
	Name           Value[string]
	PowershellArgs Value[string]
	Interactive    Value[bool] // powershell_elevated_interactive

	MD5, SHA1, SHA256, SHA384, SHA512 Value[string]
}

// ShellArgs are the script arguments. A single string is used as written; list
// items are quoted one by one.
type ShellArgs struct {
	Values []string
	List   bool
}

// EnvVar is one environment variable of a script.
type EnvVar struct {
	Name, Value string
}

// FileProvisioner configures the file provisioner.
type FileProvisioner struct {
	Source, Destination Value[string]
}

func readShellArgs(v source.Value) (ShellArgs, error) {
	items := []source.Value{v}
	if v.Kind == source.List {
		items = v.List
	}
	out := ShellArgs{List: v.Kind == source.List}
	for _, x := range items {
		if x.Kind != source.String && x.Kind != source.Int {
			return ShellArgs{}, wrongKind("a string, an integer or a list of them", x)
		}
		s, err := readText(x)
		if err != nil {
			return ShellArgs{}, err
		}
		out.Values = append(out.Values, s)
	}
	return out, nil
}

func readEnv(v source.Value) ([]EnvVar, error) {
	entries, err := readMap(v)
	if err != nil {
		return nil, err
	}
	out := make([]EnvVar, 0, len(entries))
	for _, e := range entries {
		s := ""
		if e.Value.Kind != source.Null {
			if s, err = readText(e.Value); err != nil {
				return nil, err
			}
		}
		out = append(out, EnvVar{Name: e.Key, Value: s})
	}
	return out, nil
}

var shellFields = fields[Shell]{
	key("inline", func(s *Shell) *Value[string] { return &s.Inline }, readString),
	key("path", func(s *Shell) *Value[string] { return &s.Path }, readString),
	key("args", func(s *Shell) *Value[ShellArgs] { return &s.Args }, readShellArgs),
	key("env", func(s *Shell) *Value[[]EnvVar] { return &s.Env }, readEnv),
	key("privileged", func(s *Shell) *Value[bool] { return &s.Privileged }, readBool),
	key("upload_path", func(s *Shell) *Value[string] { return &s.UploadPath }, readString),
	key("binary", func(s *Shell) *Value[bool] { return &s.Binary }, readBool),
	key("keep_color", func(s *Shell) *Value[bool] { return &s.KeepColor }, readBool),
	key("sensitive", func(s *Shell) *Value[bool] { return &s.Sensitive }, readBool),
	key("reboot", func(s *Shell) *Value[bool] { return &s.Reboot }, readBool),
	key("reset", func(s *Shell) *Value[bool] { return &s.Reset }, readBool),
	key("name", func(s *Shell) *Value[string] { return &s.Name }, readName),
	key("powershell_args", func(s *Shell) *Value[string] { return &s.PowershellArgs }, readString),
	key("powershell_elevated_interactive", func(s *Shell) *Value[bool] { return &s.Interactive }, readBool),
	key("md5", func(s *Shell) *Value[string] { return &s.MD5 }, readString),
	key("sha1", func(s *Shell) *Value[string] { return &s.SHA1 }, readString),
	key("sha256", func(s *Shell) *Value[string] { return &s.SHA256 }, readString),
	key("sha384", func(s *Shell) *Value[string] { return &s.SHA384 }, readString),
	key("sha512", func(s *Shell) *Value[string] { return &s.SHA512 }, readString),
}

var fileFields = fields[FileProvisioner]{
	key("source", func(f *FileProvisioner) *Value[string] { return &f.Source }, readString),
	key("destination", func(f *FileProvisioner) *Value[string] { return &f.Destination }, readString),
}

func readRun(v source.Value) (string, error) {
	s, err := readName(v)
	if err != nil {
		return "", err
	}
	if s != "once" && s != "always" && s != "never" {
		return "", wrongKind(`"once", "always" or "never"`, v)
	}
	return s, nil
}

func readAnchor(v source.Value) (Anchor, error) {
	s, err := readName(v)
	if err != nil {
		return Anchor{}, err
	}
	if v.Kind == source.String {
		return Anchor{Name: s}, nil
	}
	if s != "each" && s != "all" {
		return Anchor{}, wrongKind("a provisioner name, :each or :all", v)
	}
	return Anchor{Each: s == "each", All: s == "all"}, nil
}

var provisionerFields = fields[Provisioner]{
	key("run", func(p *Provisioner) *Value[string] { return &p.Run }, readRun),
	key("before", func(p *Provisioner) *Value[Anchor] { return &p.Before }, readAnchor),
	key("after", func(p *Provisioner) *Value[Anchor] { return &p.After }, readAnchor),
	key("preserve_order", func(p *Provisioner) *Value[bool] { return &p.PreserveOrder }, readBool),
	key("communicator_required", func(p *Provisioner) *Value[bool] { return &p.CommunicatorRequired }, readBool),
}

func (d *decoder) provision(vm *VM, c source.Call) {
	d.maxArgs(c, 1)
	first, ok := d.argName(c, 0, "a type or a name")
	if !ok {
		return
	}
	options := slices.Clone(c.Kwargs)
	if c.Block != nil && c.Block.HasOverride {
		d.errorf(c.Block.Pos, "vm.provision takes a block with one parameter")
	}
	// With type:, or the old id:, the first argument is a name.
	name, kind := "", first
	if i := slices.IndexFunc(options, func(e source.Entry) bool { return e.Key == "type" }); i >= 0 {
		t, err := readName(options[i].Value)
		if err != nil {
			d.errorf(options[i].Pos, "vm.provision type: %v", err)
			return
		}
		name, kind = first, t
		options = slices.Delete(options, i, i+1)
	}
	if i := slices.IndexFunc(options, func(e source.Entry) bool { return e.Key == "id" }); i >= 0 {
		id, err := readName(options[i].Value)
		if err != nil {
			d.errorf(options[i].Pos, "vm.provision id: %v", err)
			return
		}
		d.warnf(options[i].Pos, `"id" on a provisioner is deprecated; use provision %q, type: %q`, id, kind)
		name = id
		options = slices.Delete(options, i, i+1)
	}
	plugin := d.plugins.provisioner(kind)
	if !plugin && !slices.Contains(provisionerTypes, kind) {
		d.errorf(c.Pos, "unknown provisioner type %q; accepted: %s", kind, accepted(provisionerTypes, d.plugins.Provisioners))
		return
	}
	if plugin && d.fromBox {
		// A box is downloaded from others, and a plugin runs on this computer.
		d.warnf(c.Pos, "the %q provisioner of a box Vagrantfile is ignored, because a plugin acts on this computer", kind)
		return
	}
	if kind == "ansible" && d.fromBox {
		d.warnf(c.Pos, "the %q provisioner of a box Vagrantfile is ignored, because it runs ansible-playbook "+
			"on this computer", kind)
		return
	}

	if kind == "container" {
		d.errorf(c.Pos, "the \"container\" provisioner is not supported: in Vagrant it does nothing by itself; "+
			"use \"docker\" or \"podman\"")
		return
	}

	p := vm.provisioner(name)
	isNew := false
	if p == nil {
		isNew, p = true, &Provisioner{Name: name, Type: kind, Plugin: plugin, Pos: c.Pos}
		vm.Provisioners = append(vm.Provisioners, p)
	} else if p.Type != kind {
		d.errorf(c.Pos, "provisioner %q is already a %s provisioner", name, p.Type)
		return
	}
	next := &Provisioner{Type: kind, Plugin: plugin}
	switch {
	case kind == "shell" || kind == "file":
		options = append(options, d.bodyEntries(c.Block, "provision")...)
	case isContainer(kind):
		next.Container = &Container{}
	case isAnsible(kind):
		next.Ansible = &Ansible{}
	case isTool(kind):
		next.newTool()
	case plugin:
		next.Settings = map[string]any{}
		options = d.pluginOptions(next.Settings, options, c.Block)
	}
	apply := func(e source.Entry) {
		switch {
		case slices.ContainsFunc(provisionerFields, func(f field[Provisioner]) bool { return f.name == e.Key }):
			// As in Vagrant, the first definition in a block fixes the order.
			if !isNew && (e.Key == "before" || e.Key == "after") {
				d.errorf(e.Pos, "%q can only be set where provisioner %q is first defined", e.Key, name)
				return
			}
			assign(d, provisionerFields, p, "vm.provision", e.Key, e.Value, e.Pos)
		default:
			d.provisionerOption(next, e)
		}
	}
	for _, e := range options {
		apply(e)
	}
	if isContainer(kind) || isAnsible(kind) || isTool(kind) {
		d.provisionerBody(next, c.Block, apply)
	}
	if setting := next.usesHost(); d.fromBox && setting != "" {
		d.warnf(c.Pos, "the %q provisioner of a box Vagrantfile is ignored, because its %s names something "+
			"of this computer", kind, setting)
		if isNew {
			vm.Provisioners = vm.Provisioners[:len(vm.Provisioners)-1]
		}
		return
	}
	if !isNew {
		p.mergeConfig(p, next)
		return
	}
	p.Shell, p.File, p.Container, p.Ansible = next.Shell, next.File, next.Container, next.Ansible
	p.Chef, p.Puppet, p.Salt, p.CFEngine = next.Chef, next.Puppet, next.Salt, next.CFEngine
	p.Settings = next.Settings
	switch {
	case kind == "shell" && p.Shell == nil:
		p.Shell = &Shell{}
	case kind == "file" && p.File == nil:
		p.File = &FileProvisioner{}
	}
}

// provisionerBody reads the block of a provisioner other than shell and file, in
// the order written.
func (d *decoder) provisionerBody(p *Provisioner, b *source.Block, apply func(source.Entry)) {
	if b == nil {
		return
	}
	for _, n := range b.Body {
		switch n := n.(type) {
		case source.Setting:
			if len(n.Path) != 1 {
				d.errorf(n.Pos, "unknown setting %q of the %s provisioner", strings.Join(n.Path, "."), p.Type)
				continue
			}
			apply(source.Entry{Key: n.Path[0], Value: n.Value, Pos: n.Pos})
		case source.Call:
			if p.Container != nil {
				d.containerCall(p, n)
				continue
			}
			if isTool(p.Type) {
				d.toolCall(p, n)
				continue
			}
			d.errorf(n.Pos, "unknown method %q of the %s provisioner, which has settings only",
				strings.Join(n.Path, "."), p.Type)
		default:
			d.errorf(n.Position(), "unsupported configuration node %T", n)
		}
	}
}

func (d *decoder) provisionerOption(p *Provisioner, e source.Entry) {
	switch p.Type {
	case "shell":
		if p.Shell == nil {
			p.Shell = &Shell{}
		}
		assign(d, shellFields, p.Shell, "shell", e.Key, e.Value, e.Pos)
	case "file":
		if p.File == nil {
			p.File = &FileProvisioner{}
		}
		assign(d, fileFields, p.File, "file", e.Key, e.Value, e.Pos)
	case "docker", "podman":
		d.containerOption(p, e)
	case "ansible", "ansible_local":
		d.ansibleOption(p, e)
	default:
		d.toolOption(p, e)
	}
}

func (v *VM) provisioner(name string) *Provisioner {
	if name == "" {
		return nil
	}
	for _, p := range v.Provisioners {
		if p.Name == name {
			return p
		}
	}
	return nil
}

// mergeConfig sets the configuration of p to low's overridden by high's. The
// structs are copied, so neither input changes.
func (p *Provisioner) mergeConfig(low, high *Provisioner) {
	var shell *Shell
	var file *FileProvisioner
	if low.Shell != nil || high.Shell != nil {
		shell = &Shell{}
		for _, s := range []*Shell{low.Shell, high.Shell} {
			if s != nil {
				shellFields.merge(shell, s)
			}
		}
	}
	if low.File != nil || high.File != nil {
		file = &FileProvisioner{}
		for _, f := range []*FileProvisioner{low.File, high.File} {
			if f != nil {
				fileFields.merge(file, f)
			}
		}
	}
	var container *Container
	if low.Container != nil || high.Container != nil {
		container = &Container{}
		for _, c := range []*Container{low.Container, high.Container} {
			if c != nil {
				container.merge(c)
			}
		}
	}
	var ansible *Ansible
	if low.Ansible != nil || high.Ansible != nil {
		ansible = &Ansible{}
		for _, a := range []*Ansible{low.Ansible, high.Ansible} {
			if a != nil {
				ansible.merge(p.Type, a)
			}
		}
	}
	p.mergeTools(low, high)
	var settings map[string]any
	if low.Settings != nil || high.Settings != nil {
		settings = mergeSettings(low.Settings, high.Settings)
	}
	p.Shell, p.File, p.Container, p.Ansible = shell, file, container, ansible
	p.Settings = settings
}

// mergeProvisioners merges by name. A redefined provisioner moves to the place
// of the higher layer unless that one says preserve_order.
func (v *VM) mergeProvisioners(src []*Provisioner) {
	others := make([]*Provisioner, len(src))
	for i, p := range src {
		c := *p
		others[i] = &c
	}
	var out []*Provisioner
	for _, low := range v.Provisioners {
		i := slices.IndexFunc(others, func(o *Provisioner) bool { return low.Name != "" && o.Name == low.Name })
		if i < 0 {
			out = append(out, low)
			continue
		}
		high := others[i]
		if low.Type == high.Type {
			high.mergeConfig(low, high)
		}
		if high.Run.State != Set {
			high.Run = low.Run
		}
		if high.PreserveOrder.V {
			out = append(out, high)
			others = slices.Delete(others, i, i+1)
		}
	}
	out = append(out, others...)
	v.Provisioners = out
}

func (v *VM) finalizeProvisioners(env *Environment) {
	for _, p := range v.Provisioners {
		fallback(&p.Run, "once")
		boolDefault(&p.PreserveOrder, false)
		if p.CommunicatorRequired.State == Unset {
			p.CommunicatorRequired = set(true, p.Pos)
		}
		// HCL has no symbols: "each" and "all" mean the aliases unless a
		// provisioner has that name.
		for _, a := range []*Value[Anchor]{&p.Before, &p.After} {
			if (a.V.Name == "each" || a.V.Name == "all") && v.provisioner(a.V.Name) == nil {
				a.V = Anchor{Each: a.V.Name == "each", All: a.V.Name == "all"}
			}
		}
		if p.Plugin {
			p.Settings = plainSettings(p.Settings)
		}
		if p.Container != nil {
			p.Container = p.Container.finalized()
		}
		if p.Ansible != nil {
			p.Ansible = p.Ansible.finalized(p.Type)
			if p.Ansible.Sensitive.V {
				env.sensitive = append(env.sensitive, p.Ansible.secretsOf()...)
			}
		}
		if isTool(p.Type) {
			p.finalizeTool(v, env)
		}
		if p.Shell != nil {
			shell := *p.Shell
			shell.finalize()
			p.Shell = &shell
			if shell.Sensitive.V {
				for _, e := range shell.Env.V {
					env.sensitive = append(env.sensitive, e.Value)
				}
			}
		}
	}
}

func (s *Shell) finalize() {
	boolDefault(&s.Privileged, true)
	boolDefault(&s.Binary, false)
	boolDefault(&s.KeepColor, false)
	boolDefault(&s.Sensitive, false)
	boolDefault(&s.Reboot, false)
	boolDefault(&s.Reset, false)
	boolDefault(&s.Interactive, false)
	fallback(&s.PowershellArgs, "-ExecutionPolicy Bypass")
	fallback(&s.Env, []EnvVar{})
}

var remoteScript = regexp.MustCompile(`(?i)^(ftp|https?):`)

func (c *checker) provisioners(all []*Provisioner) {
	for _, p := range all {
		if p.CommunicatorRequired.State == Null {
			c.errorf(p.CommunicatorRequired.Pos, "communicator_required must be true or false")
		}
		if p.Before.State == Set && p.After.State == Set {
			c.errorf(p.After.Pos, "a provisioner cannot have both before and after")
		}
		c.anchor(all, p, "before", p.Before)
		c.anchor(all, p, "after", p.After)
		if p.Shell != nil {
			c.shell(p)
		}
		if p.File != nil {
			c.fileUpload(p)
		}
		if p.Container != nil {
			c.container(p)
		}
		if p.Ansible != nil {
			c.ansible(p)
		}
		if isTool(p.Type) {
			c.tool(p)
		}
	}
}

func (c *checker) anchor(all []*Provisioner, p *Provisioner, option string, a Value[Anchor]) {
	if a.State != Set || a.V.Each || a.V.All {
		return
	}
	i := slices.IndexFunc(all, func(o *Provisioner) bool { return o != p && o.Name == a.V.Name })
	switch {
	case i < 0 || a.V.Name == "":
		c.errorf(a.Pos, "%s names provisioner %q, which does not exist", option, a.V.Name)
	case all[i].Before.State == Set || all[i].After.State == Set:
		c.errorf(a.Pos, "%s names provisioner %q, which itself has before or after", option, a.V.Name)
	}
}

func (c *checker) shell(p *Provisioner) {
	s := p.Shell
	path, hasPath := s.Path.Get()
	hasInline := s.Inline.State == Set
	switch {
	case hasPath && hasInline:
		c.errorf(s.Path.Pos, "shell provisioner: set inline or path, not both")
	case !hasPath && !hasInline && !s.Reset.V && !s.Reboot.V:
		c.errorf(p.Pos, "shell provisioner: needs inline, path, reset or reboot")
	}
	if hasPath && !remoteScript.MatchString(path) && !c.isFile(path) {
		c.errorf(s.Path.Pos, "shell provisioner: script %q does not exist", path)
	}
	if s.Interactive.V && !s.Privileged.V {
		c.errorf(s.Interactive.Pos, "shell provisioner: powershell_elevated_interactive needs privileged")
	}
}

func (c *checker) fileUpload(p *Provisioner) {
	path, ok := p.File.Source.Get()
	if !ok {
		c.errorf(p.Pos, "file provisioner: source is required")
	} else if !c.exists(path) {
		c.errorf(p.File.Source.Pos, "file provisioner: source %q does not exist", path)
	}
	if p.File.Destination.State != Set {
		c.errorf(p.Pos, "file provisioner: destination is required")
	}
}
