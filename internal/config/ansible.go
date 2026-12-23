// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// Ansible configures the ansible and ansible_local provisioners. The first runs
// ansible-playbook on this computer, the second in the machine.
type Ansible struct {
	Playbook          Value[string]
	PlaybookCommand   Value[string]   // one program
	GalaxyCommand     Value[[]string] // words, with %{role_file} and %{roles_path}
	GalaxyRoleFile    Value[string]
	GalaxyRolesPath   Value[string]
	InventoryPath     Value[string]
	ConfigFile        Value[string]
	VaultPasswordFile Value[string]
	BecomeUser        Value[string]
	StartAtTask       Value[string]
	CompatibilityMode Value[string] // "auto" or "2.0"
	Version           Value[string] // empty for any, or "latest"
	Become            Value[bool]
	Verbose           Value[int] // how many "v", 0 for none
	Limit             Value[[]string]
	Tags, SkipTags    Value[[]string]
	RawArguments      Value[[]string]
	ExtraVars         Value[AnsibleVars]
	Groups            Value[[]AnsibleGroup]
	HostVars          Value[[]AnsibleHost]
	Sensitive         Value[bool] // keeps the variables out of the output

	// Of ansible_local only.
	ProvisioningPath Value[string]
	TmpPath          Value[string]
	Install          Value[bool]
	InstallMode      Value[string] // "default", "pip" or "pip_args_only"
	PipArgs          Value[[]string]
	PipInstallCmd    Value[string] // a command line of the guest, run as written

	// Of ansible only.
	AskBecomePass   Value[bool]
	AskVaultPass    Value[bool]
	ForceRemoteUser Value[bool]
	HostKeyChecking Value[bool]
	RawSSHArgs      Value[[]string]
}

// AnsibleVars are the extra variables: a file of them, or the variables.
type AnsibleVars struct {
	File string
	Vars map[string]any
}

// AnsibleGroup is one entry of groups, such as "web", "web:vars" or
// "all:children".
type AnsibleGroup struct {
	Name    string
	Members []string // for ":vars", each is "name=value"
}

// AnsibleHost is one entry of host_vars.
type AnsibleHost struct {
	Machine string
	Line    string   // what follows the machine in the inventory
	Values  []string // the values, which may be secrets
}

func isAnsible(kind string) bool { return kind == "ansible" || kind == "ansible_local" }

const galaxyCommand = "ansible-galaxy install --role-file=%{role_file} --roles-path=%{roles_path} --force"

var (
	verbosity   = regexp.MustCompile(`^-?(v{1,6})$`)
	placeholder = regexp.MustCompile(`%\{[^}]*\}`)
	versionText = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_-]*$`)
)

// readLine reads a string of one line.
func readLine(v source.Value) (string, error) {
	s, err := readString(v)
	if err == nil && strings.ContainsFunc(s, unicode.IsControl) {
		err = errors.New("control characters are not accepted")
	}
	return s, err
}

func readLines(v source.Value) ([]string, error) {
	out, err := readTexts(v)
	if err == nil && slices.ContainsFunc(out, func(s string) bool { return strings.ContainsFunc(s, unicode.IsControl) }) {
		err = errors.New("control characters are not accepted")
	}
	return out, err
}

func readProgram(v source.Value) (string, error) {
	s, err := readLine(v)
	switch {
	case err != nil:
		return "", err
	case strings.TrimSpace(s) == "":
		return "", errors.New("it must name a program")
	case strings.ContainsRune(s, ' ') && !strings.ContainsAny(s, `/\`):
		return "", errors.New("it names one program and takes no arguments; use raw_arguments")
	}
	return s, nil
}

func readGalaxyCommand(v source.Value) ([]string, error) {
	s, err := readString(v)
	if err != nil {
		return nil, err
	}
	words, err := shellWords(s)
	if err != nil {
		return nil, err
	}
	if len(words) == 0 {
		return nil, errors.New("it must name a program")
	}
	for _, found := range placeholder.FindAllString(s, -1) {
		if found != "%{role_file}" && found != "%{roles_path}" {
			return nil, fmt.Errorf("%s is not known; accepted: %%{role_file}, %%{roles_path}", found)
		}
	}
	return words, nil
}

func readVerbose(v source.Value) (int, error) {
	switch v.Kind {
	case source.Bool:
		if v.Bool {
			return 1, nil
		}
		return 0, nil
	case source.String, source.Symbol:
		if v.Str == "" {
			return 0, nil
		}
		if m := verbosity.FindStringSubmatch(v.Str); m != nil {
			return len(m[1]), nil
		}
	case source.Null, source.Int, source.Float, source.List, source.Map, source.Range:
	}
	return 0, errors.New(`expected true, false or "v" to "vvvvvv"`)
}

func readCompatibility(v source.Value) (string, error) {
	s, err := readName(v)
	switch {
	case err != nil:
		return "", err
	case s == "1.8":
		return "", errors.New("Ansible before 2.0 is not supported")
	case s != "auto" && s != "2.0":
		return "", errors.New(`expected "auto" or "2.0"`)
	}
	return s, nil
}

func readVersion(v source.Value) (string, error) {
	s, err := readName(v)
	if err == nil && s != "" && !versionText.MatchString(s) {
		err = errors.New("this is not a version")
	}
	return s, err
}

func readInstallMode(v source.Value) (string, error) {
	s, err := readName(v)
	if err == nil && s != "default" && s != "pip" && s != "pip_args_only" {
		err = errors.New(`expected "default", "pip" or "pip_args_only"`)
	}
	return s, err
}

// jsonText writes a value as JSON, leaving <, > and & as they are.
func jsonText(value any) (string, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return "", fmt.Errorf("write as JSON: %w", err)
	}
	return strings.TrimSuffix(out.String(), "\n"), nil
}

// iniText writes a value as it stands in an inventory.
func iniText(v source.Value) (string, error) {
	var out string
	switch v.Kind {
	case source.Null:
		return "", nil
	case source.List, source.Map:
		value, err := pluginValue(v)
		if err != nil {
			return "", err
		}
		if out, err = jsonText(value); err != nil {
			return "", err
		}
	case source.Bool, source.Int, source.Float, source.String, source.Symbol, source.Range:
		var err error
		if out, err = readText(v); err != nil {
			return "", err
		}
	}
	if strings.ContainsFunc(out, unicode.IsControl) {
		return "", errors.New("control characters are not accepted in the inventory")
	}
	return out, nil
}

var alreadyQuoted = regexp.MustCompile(`^('[^'"]+'|"[^'"]+")$`)

// iniWord quotes a value of a host line, which Ansible splits like a shell.
func iniWord(s string) string {
	if alreadyQuoted.MatchString(s) || !strings.ContainsAny(s, " \t'\"#\\") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// iniName checks the name of a group, host or variable.
func iniName(s string) error {
	if s == "" || strings.ContainsAny(s, "[]=#'\"\\") || strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return fmt.Errorf("%q cannot be a name in an inventory", s)
	}
	return nil
}

func readExtraVars(v source.Value) (AnsibleVars, error) {
	switch v.Kind {
	case source.String:
		file, err := readLine(v)
		if err != nil {
			return AnsibleVars{}, err
		}
		// "@vars.yml" and "vars.yml" are both written.
		if file = strings.TrimPrefix(file, "@"); file == "" {
			return AnsibleVars{}, errors.New("it names no file")
		}
		return AnsibleVars{File: file}, nil
	case source.Map:
		value, err := pluginValue(v)
		if err != nil {
			return AnsibleVars{}, err
		}
		vars, _ := value.(map[string]any)
		return AnsibleVars{Vars: vars}, nil
	case source.Null, source.Bool, source.Int, source.Float, source.Symbol, source.List, source.Range:
	}
	return AnsibleVars{}, wrongKind("a hash or the path of a file", v)
}

func readGroups(v source.Value) ([]AnsibleGroup, error) {
	entries, err := readMap(v)
	if err != nil {
		return nil, err
	}
	out := make([]AnsibleGroup, 0, len(entries))
	for _, e := range entries {
		if err := iniName(e.Key); err != nil {
			return nil, err
		}
		group := AnsibleGroup{Name: e.Key}
		switch e.Value.Kind {
		case source.String, source.Symbol:
			group.Members = strings.Fields(e.Value.Str)
		case source.List:
			for _, x := range e.Value.List {
				member, err := iniText(x)
				if err != nil || x.Kind == source.List || x.Kind == source.Map {
					return nil, fmt.Errorf("group %q: a member is a string", e.Key)
				}
				group.Members = append(group.Members, member)
			}
		case source.Map:
			for _, x := range e.Value.Map {
				value, err := iniText(x.Value)
				if err == nil {
					err = iniName(x.Key)
				}
				if err != nil {
					return nil, fmt.Errorf("group %q: %w", e.Key, err)
				}
				group.Members = append(group.Members, x.Key+"="+value)
			}
		case source.Null, source.Bool, source.Int, source.Float, source.Range:
			return nil, fmt.Errorf("group %q: %w", e.Key, wrongKind("a string, a list or a hash", e.Value))
		}
		out = append(out, group)
	}
	return out, nil
}

func readHostVars(v source.Value) ([]AnsibleHost, error) {
	entries, err := readMap(v)
	if err != nil {
		return nil, err
	}
	out := make([]AnsibleHost, 0, len(entries))
	for _, e := range entries {
		host := AnsibleHost{Machine: e.Key}
		switch e.Value.Kind {
		case source.String:
			line, err := iniText(e.Value)
			if err != nil {
				return nil, err
			}
			host.Line, host.Values = line, []string{line}
		case source.List:
			var words []string
			for _, x := range e.Value.List {
				word, err := iniText(x)
				if err != nil || x.Kind != source.String {
					return nil, fmt.Errorf("host %q: a list holds strings such as \"name=value\"", e.Key)
				}
				words = append(words, word)
			}
			host.Line, host.Values = strings.Join(words, " "), words
		case source.Map:
			var words []string
			for _, x := range e.Value.Map {
				value, err := iniText(x.Value)
				if err == nil {
					err = iniName(x.Key)
				}
				if err != nil {
					return nil, fmt.Errorf("host %q: %w", e.Key, err)
				}
				words = append(words, x.Key+"="+iniWord(value))
				host.Values = append(host.Values, value)
			}
			host.Line = strings.Join(words, " ")
		case source.Null, source.Bool, source.Int, source.Float, source.Symbol, source.Range:
			return nil, fmt.Errorf("host %q: %w", e.Key, wrongKind("a string, a list or a hash", e.Value))
		}
		out = append(out, host)
	}
	return out, nil
}

var ansibleCommonFields = fields[Ansible]{
	key("playbook", func(a *Ansible) *Value[string] { return &a.Playbook }, readLine),
	key("playbook_command", func(a *Ansible) *Value[string] { return &a.PlaybookCommand }, readProgram),
	key("galaxy_command", func(a *Ansible) *Value[[]string] { return &a.GalaxyCommand }, readGalaxyCommand),
	key("galaxy_role_file", func(a *Ansible) *Value[string] { return &a.GalaxyRoleFile }, readLine),
	key("galaxy_roles_path", func(a *Ansible) *Value[string] { return &a.GalaxyRolesPath }, readLine),
	key("inventory_path", func(a *Ansible) *Value[string] { return &a.InventoryPath }, readLine),
	key("config_file", func(a *Ansible) *Value[string] { return &a.ConfigFile }, readLine),
	key("vault_password_file", func(a *Ansible) *Value[string] { return &a.VaultPasswordFile }, readLine),
	key("become", func(a *Ansible) *Value[bool] { return &a.Become }, readBool),
	key("become_user", func(a *Ansible) *Value[string] { return &a.BecomeUser }, readLine),
	key("start_at_task", func(a *Ansible) *Value[string] { return &a.StartAtTask }, readLine),
	key("compatibility_mode", func(a *Ansible) *Value[string] { return &a.CompatibilityMode }, readCompatibility),
	key("version", func(a *Ansible) *Value[string] { return &a.Version }, readVersion),
	key("verbose", func(a *Ansible) *Value[int] { return &a.Verbose }, readVerbose),
	key("limit", func(a *Ansible) *Value[[]string] { return &a.Limit }, readLines),
	key("tags", func(a *Ansible) *Value[[]string] { return &a.Tags }, readLines),
	key("skip_tags", func(a *Ansible) *Value[[]string] { return &a.SkipTags }, readLines),
	key("raw_arguments", func(a *Ansible) *Value[[]string] { return &a.RawArguments }, readLines),
	key("extra_vars", func(a *Ansible) *Value[AnsibleVars] { return &a.ExtraVars }, readExtraVars),
	key("groups", func(a *Ansible) *Value[[]AnsibleGroup] { return &a.Groups }, readGroups),
	key("host_vars", func(a *Ansible) *Value[[]AnsibleHost] { return &a.HostVars }, readHostVars),
	key("sensitive", func(a *Ansible) *Value[bool] { return &a.Sensitive }, readBool),
}

var ansibleLocalFields = append(slices.Clone(ansibleCommonFields),
	key("provisioning_path", func(a *Ansible) *Value[string] { return &a.ProvisioningPath }, readLine),
	key("tmp_path", func(a *Ansible) *Value[string] { return &a.TmpPath }, readLine),
	key("install", func(a *Ansible) *Value[bool] { return &a.Install }, readBool),
	key("install_mode", func(a *Ansible) *Value[string] { return &a.InstallMode }, readInstallMode),
	key("pip_args", func(a *Ansible) *Value[[]string] { return &a.PipArgs }, readWords),
	key("pip_install_cmd", func(a *Ansible) *Value[string] { return &a.PipInstallCmd }, readString),
)

var ansibleHostFields = append(slices.Clone(ansibleCommonFields),
	key("ask_become_pass", func(a *Ansible) *Value[bool] { return &a.AskBecomePass }, readBool),
	key("ask_vault_pass", func(a *Ansible) *Value[bool] { return &a.AskVaultPass }, readBool),
	key("force_remote_user", func(a *Ansible) *Value[bool] { return &a.ForceRemoteUser }, readBool),
	key("host_key_checking", func(a *Ansible) *Value[bool] { return &a.HostKeyChecking }, readBool),
	key("raw_ssh_args", func(a *Ansible) *Value[[]string] { return &a.RawSSHArgs }, readLines),
)

func ansibleFields(kind string) fields[Ansible] {
	if kind == "ansible" {
		return ansibleHostFields
	}
	return ansibleLocalFields
}

// renamedAnsible are the old names that Vagrant still takes.
var renamedAnsible = map[string]string{
	"sudo": "become", "sudo_user": "become_user", "ask_sudo_pass": "ask_become_pass",
}

// ansibleOption reads a setting of an ansible or ansible_local provisioner.
func (d *decoder) ansibleOption(p *Provisioner, e source.Entry) {
	name := e.Key
	if now, ok := renamedAnsible[name]; ok {
		d.warnf(e.Pos, "%s.%s is deprecated; use %s", p.Type, name, now)
		name = now
	}
	assign(d, ansibleFields(p.Type), p.Ansible, p.Type, name, e.Value, e.Pos)
}

func (a *Ansible) merge(kind string, src *Ansible) {
	ansibleFields(kind).merge(a, src)
}

// finalized returns a copy with the defaults of Vagrant.
func (a *Ansible) finalized(kind string) *Ansible {
	out := *a
	fallback(&out.PlaybookCommand, "ansible-playbook")
	if out.GalaxyCommand.State != Set {
		out.GalaxyCommand = set(strings.Fields(galaxyCommand), out.GalaxyCommand.Pos)
	}
	fallback(&out.CompatibilityMode, "auto")
	fallback(&out.Version, "")
	fallback(&out.Verbose, 0)
	boolDefault(&out.Become, false)
	boolDefault(&out.Sensitive, false)
	if kind == "ansible_local" {
		fallback(&out.ProvisioningPath, "/vagrant")
		fallback(&out.TmpPath, "/tmp/vagrant-ansible")
		boolDefault(&out.Install, true)
		fallback(&out.InstallMode, "default")
		fallback(&out.PipInstallCmd, "")
		return &out
	}
	boolDefault(&out.AskBecomePass, false)
	boolDefault(&out.AskVaultPass, false)
	// Only an explicit false turns this off.
	if out.ForceRemoteUser.State != Set {
		out.ForceRemoteUser = set(true, out.ForceRemoteUser.Pos)
	}
	boolDefault(&out.HostKeyChecking, false)
	return &out
}

// textsIn returns every string inside a value.
func textsIn(v any) []string {
	var out []string
	switch v := v.(type) {
	case string:
		out = append(out, v)
	case []any:
		for _, x := range v {
			out = append(out, textsIn(x)...)
		}
	case map[string]any:
		for _, x := range v {
			out = append(out, textsIn(x)...)
		}
	}
	return out
}

// secretsOf returns the values of the variables, in the forms in which they
// may be shown.
func (a *Ansible) secretsOf() []string {
	values := textsIn(a.ExtraVars.V.Vars)
	for _, h := range a.HostVars.V {
		values = append(values, h.Values...)
	}
	for _, g := range a.Groups.V {
		if !strings.HasSuffix(g.Name, ":vars") {
			continue
		}
		for _, m := range g.Members {
			_, value, _ := strings.Cut(m, "=")
			values = append(values, value)
		}
	}
	return shownForms(values)
}

// shownForms returns the values in the forms in which a command or a tool may
// show them. Empty ones are left out.
func shownForms(values []string) []string {
	var out []string
	for _, v := range values {
		if v == "" {
			continue
		}
		out = append(out, v)
		if escaped, err := jsonText(v); err == nil {
			if escaped = strings.TrimSuffix(strings.TrimPrefix(escaped, `"`), `"`); escaped != v {
				out = append(out, escaped)
			}
		}
		if strings.ContainsRune(v, '\'') {
			out = append(out, strings.ReplaceAll(v, "'", `'\''`))
		}
	}
	return out
}

func (c *checker) ansible(p *Provisioner) {
	a := p.Ansible
	fail := func(pos source.Pos, format string, args ...any) {
		c.errorf(pos, "%s provisioner: "+format, append([]any{p.Type}, args...)...)
	}
	switch playbook, ok := a.Playbook.Get(); {
	case !ok:
		fail(p.Pos, "playbook is required")
	case argumentProblem(playbook) != "":
		fail(a.Playbook.Pos, "playbook %s", argumentProblem(playbook))
	}
	paths := []struct {
		name string
		v    Value[string]
	}{
		{"playbook", a.Playbook}, {"galaxy_role_file", a.GalaxyRoleFile}, {"galaxy_roles_path", a.GalaxyRolesPath},
		{"inventory_path", a.InventoryPath}, {"config_file", a.ConfigFile},
		{"vault_password_file", a.VaultPasswordFile},
	}
	for _, x := range paths {
		if value, ok := x.v.Get(); ok && value == "" {
			fail(x.v.Pos, "%s is empty", x.name)
		} else if ok && p.Type == "ansible_local" && strings.HasPrefix(value, "~") {
			fail(x.v.Pos, `%s must not start with "~", which is not expanded in the machine`, x.name)
		}
	}
	if p.Type != "ansible_local" {
		return
	}
	for _, x := range []struct {
		name string
		v    Value[string]
	}{{"provisioning_path", a.ProvisioningPath}, {"tmp_path", a.TmpPath}} {
		if !path.IsAbs(x.v.V) {
			fail(x.v.Pos, "%s must be an absolute path of the machine, got %s", x.name, strconv.Quote(x.v.V))
		}
	}
	// The directory is given to the login user with everything below it.
	if tmp := a.TmpPath.V; path.IsAbs(tmp) && strings.Count(path.Clean(tmp), "/") < 2 {
		fail(a.TmpPath.Pos, "tmp_path %q is too high up: it is given to the login user with all that is in it; "+
			"name a directory of its own, such as /tmp/vagrant-ansible", tmp)
	}
}
