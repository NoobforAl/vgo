// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"slices"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// VagrantSettings holds the "vagrant" settings.
type VagrantSettings struct {
	Host      Value[string] // "detect" unless set
	Sensitive Value[[]string]
	// Plugins are the plugin names a file asks for. vgo installs none.
	Plugins Value[[]string]
}

var vagrantFields = fields[VagrantSettings]{
	key("host", func(v *VagrantSettings) *Value[string] { return &v.Host }, readName),
	key("sensitive", func(v *VagrantSettings) *Value[[]string] { return &v.Sensitive }, readTexts),
	key("plugins", func(v *VagrantSettings) *Value[[]string] { return &v.Plugins }, readPlugins),
}

var pluginKeys = []string{"sources", "version", "entry_point"}

// readPlugins reads a name, a list of names, or a hash of names to options.
func readPlugins(v source.Value) ([]string, error) {
	bad := wrongKind("a plugin name, a list of names or a hash of name to {sources, version, entry_point}", v)
	switch v.Kind {
	case source.String:
		return []string{v.Str}, nil
	case source.List:
		var out []string
		for _, x := range v.List {
			names, err := readPlugins(x)
			if err != nil {
				return nil, err
			}
			out = append(out, names...)
		}
		return out, nil
	case source.Map:
		out := make([]string, 0, len(v.Map))
		for _, e := range v.Map {
			if e.Value.Kind != source.Map || slices.ContainsFunc(e.Value.Map, func(o source.Entry) bool {
				return !slices.Contains(pluginKeys, o.Key)
			}) {
				return nil, bad
			}
			out = append(out, e.Key)
		}
		return out, nil
	case source.Null, source.Bool, source.Int, source.Float, source.Symbol, source.Range:
	}
	return nil, bad
}

// vagrantNotes records secrets and warns about plugins as soon as they are read.
func (d *decoder) vagrantNotes(v *VagrantSettings, name string, pos source.Pos) {
	switch name {
	case "sensitive":
		d.sensitive = append(d.sensitive, slices.DeleteFunc(slices.Clone(v.Sensitive.V), func(s string) bool { return s == "" })...)
	case "plugins":
		if len(v.Plugins.V) > 0 {
			d.warnf(pos, "vagrant.plugins is ignored: vgo cannot install Vagrant plugins")
		}
	}
}

func (v *VagrantSettings) finalize() {
	if v.Host.State == Unset {
		v.Host = set("detect", source.Pos{})
	}
}
