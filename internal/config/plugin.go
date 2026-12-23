package config

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// PluginTypes are the types that installed plugins provide, which a file may
// name besides the built-in ones. A plugin cannot replace a built-in type, also
// one that vgo does not carry out yet.
type PluginTypes struct {
	Provisioners, SyncedFolders []string
	Providers                   []PluginProvider
}

// PluginProvider is a provider that an installed plugin carries out.
type PluginProvider struct {
	Name string
	// BoxFormats are the formats of the boxes it takes. Without any, its
	// machines use no box.
	BoxFormats []string
}

// ProviderNames returns the names of the providers.
func (p PluginTypes) ProviderNames() []string {
	var out []string
	for _, x := range p.Providers {
		if !source.BuiltinProvider(x.Name) {
			out = append(out, x.Name)
		}
	}
	return out
}

// BoxFormats returns the formats of the boxes a provider takes: its own name,
// unless it is the provider of a plugin.
func (p PluginTypes) BoxFormats(provider string) []string {
	if x, ok := p.provider(provider); ok && len(x.BoxFormats) > 0 {
		return slices.Clone(x.BoxFormats)
	}
	return []string{provider}
}

func (p PluginTypes) provider(name string) (PluginProvider, bool) {
	i := slices.IndexFunc(p.Providers, func(x PluginProvider) bool { return x.Name == name })
	if i < 0 || source.BuiltinProvider(name) {
		return PluginProvider{}, false
	}
	return p.Providers[i], true
}

// boxless reports whether the machines of a provider use no box.
func (p PluginTypes) boxless(provider string) bool {
	x, ok := p.provider(provider)
	return ok && len(x.BoxFormats) == 0
}

func (p PluginTypes) provisioner(kind string) bool {
	return !slices.Contains(provisionerTypes, kind) && slices.Contains(p.Provisioners, kind)
}

func (p PluginTypes) folder(kind string) bool {
	return !slices.Contains(folderTypes, kind) && slices.Contains(p.SyncedFolders, kind)
}

// accepted lists the built-in types and then those of plugins, for a message.
func accepted(builtIn, plugins []string) string {
	all := slices.Clone(builtIn)
	for _, kind := range plugins {
		if !slices.Contains(all, kind) {
			all = append(all, kind)
		}
	}
	return strings.Join(all, ", ")
}

// PluginOption is one "<type>__<option>" entry of a synced folder, whose type a
// plugin provides.
type PluginOption struct {
	Type, Option string
	Value        any // as in Provisioner.Settings
	Pos          source.Pos
}

// PluginSettings returns the options the plugin of the type is given, without
// their prefix. The last one written wins.
func (f *SyncedFolder) PluginSettings(kind string) map[string]any {
	out := map[string]any{}
	for _, o := range f.PluginOptions {
		if o.Type == kind {
			out[o.Option] = o.Value
		}
	}
	return out
}

// pluginOption splits "<type>__<option>" when a plugin provides the type. Of two
// types that both fit, the longer one is meant.
func (p PluginTypes) pluginOption(key string) (kind, option string, ok bool) {
	for _, t := range p.SyncedFolders {
		if !p.folder(t) || len(t) <= len(kind) {
			continue
		}
		if rest, found := strings.CutPrefix(key, t+"__"); found && rest != "" {
			kind, option, ok = t, rest, true
		}
	}
	return kind, option, ok
}

var errNotText = errors.New("a plugin can only be given text in UTF-8")

// pluginValue turns a literal into what a plugin is given: a string, bool, int64,
// float64, nil, []any or map[string]any. A symbol becomes its name.
func pluginValue(v source.Value) (any, error) {
	switch v.Kind {
	case source.Null:
		return nil, nil
	case source.Bool:
		return v.Bool, nil
	case source.Int:
		return v.Int, nil
	case source.Float:
		if math.IsInf(v.Float, 0) || math.IsNaN(v.Float) {
			return nil, errors.New("a plugin cannot be given an infinite number")
		}
		return v.Float, nil
	case source.String, source.Symbol:
		if !utf8.ValidString(v.Str) {
			return nil, errNotText
		}
		return v.Str, nil
	case source.List:
		out := make([]any, 0, len(v.List))
		for _, x := range v.List {
			item, err := pluginValue(x)
			if err != nil {
				return nil, err
			}
			out = append(out, item)
		}
		return out, nil
	case source.Map:
		out := make(map[string]any, len(v.Map))
		for _, e := range v.Map {
			if !utf8.ValidString(e.Key) {
				return nil, errNotText
			}
			item, err := pluginValue(e.Value)
			if err != nil {
				return nil, err
			}
			out[e.Key] = item
		}
		return out, nil
	case source.Range:
	}
	got, ok := kindNames[v.Kind]
	if !ok {
		got = "an unknown value"
	}
	return nil, fmt.Errorf("a plugin cannot be given %s", got)
}

// settingGroup holds settings written below a common name, such as x.a.b and
// x.a.c. Unlike a hash, which is one value, a group merges key by key.
type settingGroup map[string]any

// pluginProvider reads the settings of a block for the provider of a plugin.
func (d *decoder) pluginProvider(nodes []source.Node) map[string]any {
	settings := map[string]any{}
	for _, n := range nodes {
		s, ok := n.(source.Setting)
		if !ok || len(s.Path) == 0 {
			d.errorf(n.Position(), "the provider of a plugin is given settings only; calls and blocks cannot be passed to it")
			continue
		}
		d.pluginSetting("vm.provider", settings, s.Path, s.Value, s.Pos)
	}
	return settings
}

// pluginSetting writes one setting for a plugin into settings. Scope names what
// is being set.
func (d *decoder) pluginSetting(scope string, settings map[string]any, path []string, v source.Value, pos source.Pos) {
	name := strings.Join(path, ".")
	value, err := pluginValue(v)
	if err != nil {
		if v.Pos.Line != 0 {
			pos = v.Pos
		}
		d.errorf(pos, "%s %s: %v", scope, name, err)
		return
	}
	for i, key := range path {
		if !utf8.ValidString(key) {
			d.errorf(pos, "%s: %v", scope, errNotText)
			return
		}
		if i == len(path)-1 {
			break
		}
		next, found := settings[key]
		if !found {
			next = settingGroup{}
			settings[key] = next
		}
		group, ok := next.(settingGroup)
		if !ok {
			d.errorf(pos, "%s %s: %q is already set to a value", scope, name, strings.Join(path[:i+1], "."))
			return
		}
		settings = group
	}
	last := path[len(path)-1]
	if _, ok := settings[last].(settingGroup); ok {
		d.errorf(pos, "%s %s: settings below %q were already written", scope, name, name)
		return
	}
	settings[last] = value
}

// pluginOptions reads the settings of a plugin provisioner from its keyword
// arguments and then its block, which wins. What has the name of a provisioner
// option is returned, to be read as in every other provisioner.
func (d *decoder) pluginOptions(settings map[string]any, kwargs []source.Entry, b *source.Block) []source.Entry {
	var options []source.Entry
	for _, e := range kwargs {
		if _, known := provisionerFields.find(e.Key); known {
			options = append(options, e)
			continue
		}
		d.pluginSetting("vm.provision", settings, []string{e.Key}, e.Value, e.Pos)
	}
	if b == nil {
		return options
	}
	for _, n := range b.Body {
		s, ok := n.(source.Setting)
		if !ok || len(s.Path) == 0 {
			d.errorf(n.Position(), "a plugin provisioner is given settings only; calls and blocks cannot be passed to it")
			continue
		}
		if _, known := provisionerFields.find(s.Path[0]); known && len(s.Path) == 1 {
			options = append(options, source.Entry{Key: s.Path[0], Value: s.Value, Pos: s.Pos})
			continue
		}
		if len(s.Path) == 1 && s.Path[0] == "type" {
			d.errorf(s.Pos, "the type of a provisioner is written on the vm.provision call, not in its block")
			continue
		}
		d.pluginSetting("vm.provision", settings, s.Path, s.Value, s.Pos)
	}
	return options
}

// mergeSettings returns low overridden by high, key by key. Neither changes.
func mergeSettings(low, high map[string]any) map[string]any {
	out := make(map[string]any, len(low)+len(high))
	maps.Copy(out, low)
	for k, v := range high {
		below, isGroup := out[k].(settingGroup)
		above, stays := v.(settingGroup)
		if isGroup && stays {
			out[k] = settingGroup(mergeSettings(below, above))
			continue
		}
		out[k] = v
	}
	return out
}

// plainSettings copies settings, turning the groups into hashes.
func plainSettings(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		if group, ok := v.(settingGroup); ok {
			v = plainSettings(group)
		}
		out[k] = v
	}
	return out
}
