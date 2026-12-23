// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// VirtualBox holds the settings of the virtualbox provider.
type VirtualBox struct {
	GUI                   Value[bool]
	Name                  Value[string]
	LinkedClone           Value[bool]
	LinkedCloneSnapshot   Value[string]
	CheckGuestAdditions   Value[bool]
	FunctionalVboxsf      Value[bool]
	AutoNATDNSProxy       Value[bool]
	DefaultNICType        Value[string]
	DestroyUnusedNetworks Value[bool] // destroy_unused_network_interfaces

	// Customizations run in order; memory and cpus are among them.
	Customizations []Customization
	// NetworkAdapters is sorted by slot. Slot 1 is NAT unless set otherwise.
	NetworkAdapters []NetworkAdapter
}

// Customization is one VBoxManage command.
type Customization struct {
	Event   string
	Command []Argument
	Pos     source.Pos
}

// Argument is one word of a customization.
type Argument struct {
	Text string
	ID   bool // the machine's ID goes here (":id")
}

// NetworkAdapter is one network_adapter call.
type NetworkAdapter struct {
	Slot    int
	Type    string
	Options []source.Entry
	Pos     source.Pos
}

var virtualBoxFields = fields[VirtualBox]{
	key("gui", func(v *VirtualBox) *Value[bool] { return &v.GUI }, readBool),
	key("name", func(v *VirtualBox) *Value[string] { return &v.Name }, readString),
	key("linked_clone", func(v *VirtualBox) *Value[bool] { return &v.LinkedClone }, readBool),
	key("linked_clone_snapshot", func(v *VirtualBox) *Value[string] { return &v.LinkedCloneSnapshot }, readString),
	key("check_guest_additions", func(v *VirtualBox) *Value[bool] { return &v.CheckGuestAdditions }, readBool),
	key("functional_vboxsf", func(v *VirtualBox) *Value[bool] { return &v.FunctionalVboxsf }, readBool),
	key("auto_nat_dns_proxy", func(v *VirtualBox) *Value[bool] { return &v.AutoNATDNSProxy }, readBool),
	key("default_nic_type", func(v *VirtualBox) *Value[string] { return &v.DefaultNICType }, readName),
	key("destroy_unused_network_interfaces", func(v *VirtualBox) *Value[bool] { return &v.DestroyUnusedNetworks }, readBool),
}

func (d *decoder) provider(f *fragment, c source.Call, where place) {
	d.maxArgs(c, 1)
	name, ok := d.argName(c, 0, "a provider name")
	if !ok {
		return
	}
	for _, e := range c.Kwargs {
		d.errorf(e.Pos, "vm.provider takes no options, got %q", e.Key)
	}
	// As in Vagrant, the box's Vagrantfile does not take part in choosing the
	// default provider: Vagrant reads the configuration without boxes for it. A
	// box often names many providers, and its order would win over the
	// priorities.
	if !d.fromBox {
		f.mention(name)
	}
	if c.Block == nil {
		return
	}
	// A box's publisher writes blocks for many providers, and its user cannot
	// change them, so a box's Vagrantfile gets no warnings about these.
	_, plugged := d.plugins.provider(name)
	if plugged && d.fromBox {
		// A plugin runs on this computer, and a box must not choose what it is
		// told. The override goes too: it is written for that provider.
		d.warnf(c.Pos, "the block of provider %q in a box Vagrantfile is ignored, because a plugin runs on this computer; "+
			"set it in your own Vagrantfile", name)
		return
	}
	if c.Block.Skipped || !plugged && !slices.Contains(source.KnownProviders, name) {
		if where != inBox {
			d.warnf(c.Pos, "provider %q is not supported; its block is ignored", name)
		}
		return
	}
	switch {
	case plugged:
		f.plugged[name] = append(f.plugged[name], d.pluginProvider(c.Block.Body))
	case name == "virtualbox":
		f.vbox = append(f.vbox, d.virtualBox(c.Block.Body))
	case name == "hyperv":
		f.hyperv = append(f.hyperv, d.hyperV(c.Block.Body))
	case name == "libvirt":
		f.libvirt = append(f.libvirt, d.libvirt(c.Block))
	case d.fromBox:
		// A box is downloaded from others. Settings of docker could hand a
		// container this computer: volumes, privileged, create_args.
		if len(c.Block.Body) > 0 {
			d.warnf(c.Pos, "the docker settings of a box Vagrantfile are ignored, because they act on this computer")
		}
		return
	default:
		f.docker = append(f.docker, d.docker(c.Block.Body))
	}
	if !c.Block.HasOverride {
		return
	}
	if where == inOverride {
		d.errorf(c.Pos, "a provider override cannot have an override of its own")
		return
	}
	f.overrides[name] = append(f.overrides[name], d.block(c.Block.Override, inOverride))
}

// virtualBox decodes one virtualbox provider block.
func (d *decoder) virtualBox(nodes []source.Node) *VirtualBox {
	v := &VirtualBox{}
	for _, n := range nodes {
		switch n := n.(type) {
		case source.Setting:
			name := strings.Join(n.Path, ".")
			switch name {
			case "memory", "cpus":
				d.resource(v, name, n)
			default:
				assign(d, virtualBoxFields, v, "virtualbox", name, n.Value, n.Pos)
			}
		case source.Call:
			switch strings.Join(n.Path, ".") {
			case "customize":
				d.customize(v, n)
			case "network_adapter":
				d.networkAdapter(v, n)
			default:
				d.errorf(n.Pos, "unknown virtualbox method %q; accepted: customize, network_adapter", strings.Join(n.Path, "."))
			}
		default:
			d.errorf(source.Pos{}, "unsupported configuration node %T", n)
		}
	}
	return v
}

// resource turns memory= and cpus= into the customization Vagrant makes.
func (d *decoder) resource(v *VirtualBox, name string, s source.Setting) {
	amount, err := readInt(s.Value)
	if err != nil || amount < 1 {
		d.errorf(s.Pos, "virtualbox.%s needs a positive integer", name)
		return
	}
	text, _ := readText(s.Value)
	v.Customizations = append(v.Customizations, Customization{
		Event: "pre-boot",
		Command: []Argument{
			{Text: "modifyvm"}, {ID: true}, {Text: "--" + name}, {Text: strings.TrimSpace(text)},
		},
		Pos: s.Pos,
	})
}

func (d *decoder) customize(v *VirtualBox, c source.Call) {
	d.noBlock(c)
	d.maxArgs(c, 2)
	for _, e := range c.Kwargs {
		d.errorf(e.Pos, "customize takes no option %q", e.Key)
	}
	args := c.Args
	out := Customization{Event: "pre-boot", Pos: c.Pos}
	if len(args) == 2 {
		event, err := readName(args[0])
		if err != nil {
			d.errorf(c.Pos, "customize event: %v", err)
		}
		out.Event, args = event, args[1:]
	}
	if len(args) == 0 || args[0].Kind != source.List {
		d.errorf(c.Pos, `customize needs a command list such as ["modifyvm", :id, "--memory", "512"]`)
		return
	}
	for _, x := range args[0].List {
		text, err := readText(x)
		if err != nil {
			d.errorf(c.Pos, "customize argument: %v", err)
			continue
		}
		// HCL has no symbols, so it writes the placeholder as a string.
		if (x.Kind == source.Symbol && text == "id") || text == ":id" {
			out.Command = append(out.Command, Argument{ID: true})
			continue
		}
		out.Command = append(out.Command, Argument{Text: text})
	}
	v.Customizations = append(v.Customizations, out)
}

func (d *decoder) networkAdapter(v *VirtualBox, c source.Call) {
	d.noBlock(c)
	d.maxArgs(c, 2)
	if len(c.Args) < 2 {
		d.errorf(c.Pos, "network_adapter needs a slot and a type")
		return
	}
	slot, err := readInt(c.Args[0])
	if err != nil || slot < 1 {
		d.errorf(c.Pos, "network_adapter slot must be a positive integer")
		return
	}
	kind, ok := d.argName(c, 1, "an adapter type")
	if !ok {
		return
	}
	v.putAdapter(NetworkAdapter{Slot: slot, Type: kind, Options: c.Kwargs, Pos: c.Pos})
}

func (v *VirtualBox) putAdapter(a NetworkAdapter) {
	i, found := slices.BinarySearchFunc(v.NetworkAdapters, a.Slot, func(x NetworkAdapter, slot int) int { return x.Slot - slot })
	if found {
		v.NetworkAdapters[i] = a
		return
	}
	v.NetworkAdapters = slices.Insert(v.NetworkAdapters, i, a)
}

// compileVirtualBox merges the provider blocks and applies the defaults.
// Customizations concatenate. Unlike Vagrant, a later block only overrides the
// adapter slots it sets (ADR-012).
func compileVirtualBox(blocks []*VirtualBox) *VirtualBox {
	out := &VirtualBox{}
	out.putAdapter(NetworkAdapter{Slot: 1, Type: "nat"})
	for _, b := range blocks {
		virtualBoxFields.merge(out, b)
		out.Customizations = append(out.Customizations, b.Customizations...)
		for _, a := range b.NetworkAdapters {
			out.putAdapter(a)
		}
	}
	boolDefault(&out.GUI, false)
	boolDefault(&out.LinkedClone, false)
	boolDefault(&out.CheckGuestAdditions, true)
	boolDefault(&out.FunctionalVboxsf, true)
	boolDefault(&out.AutoNATDNSProxy, true)
	boolDefault(&out.DestroyUnusedNetworks, false)
	return out
}

var customizeEvents = []string{"pre-import", "pre-boot", "post-boot", "post-comm"}

func (c *checker) virtualBox(vm *VM) {
	if vm.VirtualBox != nil {
		for _, x := range vm.VirtualBox.Customizations {
			if !slices.Contains(customizeEvents, x.Event) {
				c.errorf(x.Pos, "unknown customize event %q; accepted: %s", x.Event, strings.Join(customizeEvents, ", "))
			}
			if x.Event == "pre-import" && slices.ContainsFunc(x.Command, func(a Argument) bool { return a.ID }) {
				c.errorf(x.Pos, "a pre-import customization cannot use :id: the machine does not exist yet")
			}
		}
	}
}
