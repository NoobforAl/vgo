// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// Salt configures the salt provisioner.
type Salt struct {
	// Files of this computer.
	MinionConfig    Value[string]
	MinionKey       Value[string]
	MinionPub       Value[string]
	MasterConfig    Value[string]
	MasterKey       Value[string]
	MasterPub       Value[string]
	GrainsConfig    Value[string]
	BootstrapScript Value[string]
	SeedMaster      Value[[]SaltKey] // public keys of minions the master accepts

	MinionJSON Value[string]
	MasterJSON Value[string]
	Pillar     Value[map[string]any]

	RunHighstate   Value[bool]
	RunOverstate   Value[bool] // true is refused
	Orchestrations Value[[]string]
	Masterless     Value[bool]
	MinionID       Value[string]
	MasterID       Value[string] // the address of the master
	CallArgs       Value[[]string]
	SaltArgs       Value[[]string]
	Colorize       Value[bool]
	LogLevel       Value[string]
	Verbose        Value[bool]
	Sensitive      Value[bool] // keeps pillar and the JSON settings out of the output

	AlwaysInstall    Value[bool]
	InstallType      Value[[]string]
	InstallArgs      Value[[]string]
	InstallMaster    Value[bool]
	InstallSyndic    Value[bool]
	NoMinion         Value[bool]
	BootstrapOptions Value[[]string]
	Version          Value[string]
	PythonVersion    Value[string]
	RunService       Value[bool]
	TempConfigDir    Value[string]
}

// SaltKey is the public key file of a minion.
type SaltKey struct {
	Minion, Path string
}

var (
	saltLevels = []string{"all", "garbage", "trace", "debug", "info", "warning", "error", "quiet"}
	digits     = regexp.MustCompile(`^[0-9]+$`)
	minionName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
)

func readPython(v source.Value) (string, error) {
	s, err := readText(v)
	if err != nil || !digits.MatchString(s) {
		return "", errors.New("expected digits, such as 3")
	}
	return s, nil
}

func readSaltKeys(v source.Value) ([]SaltKey, error) {
	entries, err := readMap(v)
	if err != nil {
		return nil, err
	}
	out := make([]SaltKey, 0, len(entries))
	for _, e := range entries {
		if !minionName.MatchString(e.Key) {
			return nil, fmt.Errorf("%q cannot be the ID of a minion", e.Key)
		}
		file, err := readLine(e.Value)
		if err != nil {
			return nil, err
		}
		out = append(out, SaltKey{Minion: e.Key, Path: file})
	}
	return out, nil
}

// readSaltJSON reads a hash, or JSON text as Vagrant takes it.
func readSaltJSON(v source.Value) (string, error) {
	if v.Kind == source.Map {
		data, err := readData(v)
		if err != nil {
			return "", err
		}
		return jsonText(data)
	}
	s, err := readString(v)
	if err != nil {
		return "", wrongKind("a hash or JSON text", v)
	}
	var object map[string]any
	if json.Unmarshal([]byte(s), &object) != nil || object == nil {
		return "", errors.New("this is not a JSON object")
	}
	return s, nil
}

func readMinionID(v source.Value) (string, error) {
	s, err := readName(v)
	if err == nil && !minionName.MatchString(s) {
		err = errors.New("expected letters, digits and . _ -")
	}
	return s, err
}

var saltFields = fields[Salt]{
	key("minion_config", func(s *Salt) *Value[string] { return &s.MinionConfig }, readLine),
	key("minion_json_config", func(s *Salt) *Value[string] { return &s.MinionJSON }, readSaltJSON),
	key("minion_key", func(s *Salt) *Value[string] { return &s.MinionKey }, readLine),
	key("minion_pub", func(s *Salt) *Value[string] { return &s.MinionPub }, readLine),
	key("master_config", func(s *Salt) *Value[string] { return &s.MasterConfig }, readLine),
	key("master_json_config", func(s *Salt) *Value[string] { return &s.MasterJSON }, readSaltJSON),
	key("master_key", func(s *Salt) *Value[string] { return &s.MasterKey }, readLine),
	key("master_pub", func(s *Salt) *Value[string] { return &s.MasterPub }, readLine),
	key("grains_config", func(s *Salt) *Value[string] { return &s.GrainsConfig }, readLine),
	key("bootstrap_script", func(s *Salt) *Value[string] { return &s.BootstrapScript }, readLine),
	key("seed_master", func(s *Salt) *Value[[]SaltKey] { return &s.SeedMaster }, readSaltKeys),
	key("pillar_data", func(s *Salt) *Value[map[string]any] { return &s.Pillar }, readData),
	key("run_highstate", func(s *Salt) *Value[bool] { return &s.RunHighstate }, readBool),
	key("run_overstate", func(s *Salt) *Value[bool] { return &s.RunOverstate }, readBool),
	key("orchestrations", func(s *Salt) *Value[[]string] { return &s.Orchestrations }, readArguments),
	key("masterless", func(s *Salt) *Value[bool] { return &s.Masterless }, readBool),
	key("minion_id", func(s *Salt) *Value[string] { return &s.MinionID }, readMinionID),
	key("master_id", func(s *Salt) *Value[string] { return &s.MasterID }, readLine),
	key("salt_call_args", func(s *Salt) *Value[[]string] { return &s.CallArgs }, readArguments),
	key("salt_args", func(s *Salt) *Value[[]string] { return &s.SaltArgs }, readArguments),
	key("colorize", func(s *Salt) *Value[bool] { return &s.Colorize }, readBool),
	key("log_level", func(s *Salt) *Value[string] { return &s.LogLevel }, oneOf(saltLevels...)),
	key("verbose", func(s *Salt) *Value[bool] { return &s.Verbose }, readBool),
	key("sensitive", func(s *Salt) *Value[bool] { return &s.Sensitive }, readBool),
	key("always_install", func(s *Salt) *Value[bool] { return &s.AlwaysInstall }, readBool),
	key("install_type", func(s *Salt) *Value[[]string] { return &s.InstallType }, readWords),
	key("install_args", func(s *Salt) *Value[[]string] { return &s.InstallArgs }, readWords),
	key("install_master", func(s *Salt) *Value[bool] { return &s.InstallMaster }, readBool),
	key("install_syndic", func(s *Salt) *Value[bool] { return &s.InstallSyndic }, readBool),
	key("no_minion", func(s *Salt) *Value[bool] { return &s.NoMinion }, readBool),
	key("bootstrap_options", func(s *Salt) *Value[[]string] { return &s.BootstrapOptions }, readWords),
	key("version", func(s *Salt) *Value[string] { return &s.Version }, readVersion),
	key("python_version", func(s *Salt) *Value[string] { return &s.PythonVersion }, readPython),
	key("run_service", func(s *Salt) *Value[bool] { return &s.RunService }, readBool),
	key("temp_config_dir", func(s *Salt) *Value[string] { return &s.TempConfigDir }, readLine),
}

func (d *decoder) saltOption(p *Provisioner, e source.Entry) {
	name := e.Key
	if name == "pillar" { // the method, which HCL writes as a setting
		d.addPillar(p, e.Value, e.Pos)
		return
	}
	assign(d, saltFields, p.Salt, "salt", name, e.Value, e.Pos)
}

// saltCall reads pillar, a method that takes a hash.
func (d *decoder) saltCall(p *Provisioner, c source.Call) {
	d.noBlock(c)
	if len(c.Path) != 1 || c.Path[0] != "pillar" {
		d.noSuchMethod(p, c, "pillar")
		return
	}
	data := source.Value{Kind: source.Map, Map: c.Kwargs, Pos: c.Pos}
	switch {
	case len(c.Args) == 1 && len(c.Kwargs) == 0:
		data = c.Args[0]
	case len(c.Args) > 0:
		d.errorf(c.Pos, "salt.pillar takes one hash")
		return
	}
	d.addPillar(p, data, c.Pos)
}

// addPillar adds to the pillar, hash by hash, as Vagrant does within a block.
func (d *decoder) addPillar(p *Provisioner, v source.Value, pos source.Pos) {
	data, err := readData(v)
	if err != nil {
		d.errorf(pos, "salt.pillar: %v", err)
		return
	}
	p.Salt.Pillar = set(deepMerge(p.Salt.Pillar.V, data), pos)
}

func deepMerge(low, high map[string]any) map[string]any {
	out := maps.Clone(low)
	if out == nil {
		out = map[string]any{}
	}
	for k, v := range high {
		below, a := out[k].(map[string]any)
		above, b := v.(map[string]any)
		if a && b {
			v = deepMerge(below, above)
		}
		out[k] = v
	}
	return out
}

func (s *Salt) hostSettings() []hostSetting {
	return []hostSetting{
		namesHost("minion_config", s.MinionConfig), namesHost("minion_key", s.MinionKey),
		namesHost("minion_pub", s.MinionPub), namesHost("master_config", s.MasterConfig),
		namesHost("master_key", s.MasterKey), namesHost("master_pub", s.MasterPub),
		namesHost("grains_config", s.GrainsConfig), namesHost("bootstrap_script", s.BootstrapScript),
		namesHost("seed_master", s.SeedMaster),
	}
}

func (s *Salt) secretsOf() []string {
	if !s.Sensitive.V {
		return nil
	}
	values := textsIn(s.Pillar.V)
	for _, text := range []string{s.MinionJSON.V, s.MasterJSON.V} {
		var data any
		if json.Unmarshal([]byte(text), &data) == nil {
			values = append(values, textsIn(data)...)
		}
	}
	return shownForms(values)
}

// usesMaster says whether the bootstrap script looks at the files of a master.
// Options of the script itself may ask for it.
func (s *Salt) usesMaster() bool {
	return s.InstallMaster.V || s.InstallSyndic.V || len(s.BootstrapOptions.V) > 0
}

// finalized returns a copy with the defaults of Vagrant, which also takes some
// files of the project when they are there.
func (s *Salt) finalized(disk *checker) *Salt {
	out := *s
	master := out.usesMaster()
	for _, x := range []struct {
		v    *Value[string]
		file string
		use  bool
	}{
		{&out.MinionConfig, "salt/minion", out.MinionJSON.State != Set},
		{&out.MinionKey, "salt/key/minion.key", true}, {&out.MinionPub, "salt/key/minion.pub", true},
		{&out.MasterConfig, "salt/master", master && out.MasterJSON.State != Set},
		{&out.MasterKey, "salt/key/master.key", master}, {&out.MasterPub, "salt/key/master.pub", master},
	} {
		if x.use && x.v.State == Unset && disk.isFile(x.file) {
			*x.v = set(x.file, x.v.Pos)
		}
	}
	for _, v := range []*Value[bool]{
		&out.RunHighstate, &out.RunOverstate, &out.Masterless, &out.Colorize, &out.Verbose, &out.Sensitive,
		&out.AlwaysInstall, &out.InstallMaster, &out.InstallSyndic, &out.NoMinion,
	} {
		boolDefault(v, false)
	}
	boolDefault(&out.RunService, true)
	fallback(&out.LogLevel, "debug")
	fallback(&out.Pillar, map[string]any{})
	fallback(&out.TempConfigDir, "/tmp")
	return &out
}

func (c *checker) salt(s *Salt, fail failure) {
	c.wantFiles(fail, named{"minion_config", s.MinionConfig}, named{"master_config", s.MasterConfig},
		named{"grains_config", s.GrainsConfig}, named{"bootstrap_script", s.BootstrapScript},
		named{"minion_key", s.MinionKey}, named{"minion_pub", s.MinionPub},
		named{"master_key", s.MasterKey}, named{"master_pub", s.MasterPub})
	for _, k := range s.SeedMaster.V {
		c.wantFiles(fail, named{"seed_master", set(k.Path, s.SeedMaster.Pos)})
	}
	wantGuestPaths(fail, named{"temp_config_dir", s.TempConfigDir})
	pair := func(name string, private, public Value[string]) {
		if (private.State == Set) != (public.State == Set) {
			fail(private.Pos, "%[1]s_key and %[1]s_pub are needed together", name)
		}
	}
	pair("minion", s.MinionKey, s.MinionPub)
	pair("master", s.MasterKey, s.MasterPub)

	if s.MinionConfig.State == Set && s.MinionJSON.State == Set {
		fail(s.MinionJSON.Pos, "set minion_config or minion_json_config, not both")
	}
	if s.MasterConfig.State == Set && s.MasterJSON.State == Set {
		fail(s.MasterJSON.Pos, "set master_config or master_json_config, not both")
	}
	if !s.usesMaster() {
		for _, x := range []named{{"master_config", s.MasterConfig}, {"master_json_config", s.MasterJSON}, {"master_key", s.MasterKey}} {
			if x.v.State == Set {
				fail(x.v.Pos, "%s needs install_master or install_syndic", x.name)
			}
		}
	}
	if s.NoMinion.V {
		for _, x := range []named{{"minion_id", s.MinionID}, {"master_id", s.MasterID}} {
			if x.v.State == Set {
				fail(x.v.Pos, "%s does not fit with no_minion", x.name)
			}
		}
	}

	master := s.InstallMaster.V
	switch {
	case s.RunOverstate.V:
		fail(s.RunOverstate.Pos, "run_overstate is not supported: Salt has no state.over since 2015; use orchestrations")
	case master && !s.NoMinion.V && len(s.SeedMaster.V) == 0 && s.RunHighstate.V:
		fail(s.RunHighstate.Pos, "run_highstate on a master needs seed_master, so that it accepts the keys of its minions")
	case master && s.Masterless.V && s.RunHighstate.V:
		fail(s.Masterless.Pos, "masterless does not fit with install_master and run_highstate: the salt command has no --local")
	case len(s.Orchestrations.V) > 0 && !master:
		fail(s.Orchestrations.Pos, "orchestrations need install_master")
	case len(s.SeedMaster.V) > 0 && !master:
		fail(s.SeedMaster.Pos, "seed_master needs install_master")
	case len(s.SaltArgs.V) > 0 && !master:
		fail(s.SaltArgs.Pos, "salt_args are for the salt command of a master; use salt_call_args")
	case len(s.CallArgs.V) > 0 && master:
		fail(s.CallArgs.Pos, "salt_call_args are for a minion; use salt_args with install_master")
	}
	if s.Version.V != "" && len(s.InstallType.V) == 0 {
		fail(s.Version.Pos, `version needs install_type, such as "stable"`)
	}
	for _, x := range []struct {
		name string
		v    Value[[]string]
	}{{"install_type", s.InstallType}, {"orchestrations", s.Orchestrations}} {
		if i := slices.IndexFunc(x.v.V, func(w string) bool { return argumentProblem(w) != "" }); i >= 0 {
			fail(x.v.Pos, "%s: %q %s", x.name, x.v.V[i], argumentProblem(x.v.V[i]))
		}
	}
	if id, ok := s.MasterID.Get(); ok && argumentProblem(id) != "" {
		fail(s.MasterID.Pos, "master_id %s", argumentProblem(id))
	}
}
