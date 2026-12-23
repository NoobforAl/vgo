// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// What the chef, puppet, salt and cfengine provisioners share.

// ToolFolder is a directory a provisioner uses: one of this computer, which a
// synced folder brings into the machine, or one that the machine has.
type ToolFolder struct {
	Path    string // as written
	InGuest bool   // Path is one of the machine
	// Guest is where it is in the machine. Set by finalize.
	Guest string
	// Missing says that the directory is not on this computer. Set by finalize.
	Missing bool
}

// readToolFolder reads the path of a directory of this computer, or a pair such
// as [:host, "path"] or [:vm, "path"].
func readToolFolder(v source.Value) (ToolFolder, error) {
	bad := errors.New(`expected a path, [:host, "path"] or [:vm, "path"] (in HCL ["host", "path"])`)
	switch {
	case v.Kind == source.String:
		out, err := readLine(v)
		if err == nil && out == "" {
			err = errors.New("the path is empty")
		}
		return ToolFolder{Path: out}, err
	case v.Kind != source.List || len(v.List) != 2:
		return ToolFolder{}, bad
	}
	side, err := readName(v.List[0])
	if err != nil || side != "host" && side != "vm" {
		return ToolFolder{}, bad
	}
	if v.List[1].Kind != source.String {
		return ToolFolder{}, bad
	}
	out, err := readToolFolder(v.List[1])
	out.InGuest = side == "vm"
	return out, err
}

// readToolFolders reads one directory or a list of them. A list that starts with
// a symbol is one pair, as in Vagrant.
func readToolFolders(v source.Value) ([]ToolFolder, error) {
	items := []source.Value{v}
	if v.Kind == source.List && (len(v.List) == 0 || v.List[0].Kind != source.Symbol) {
		items = v.List
	}
	out := make([]ToolFolder, 0, len(items))
	for _, x := range items {
		f, err := readToolFolder(x)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

// readHostFolders reads one path of this computer or a list of them.
func readHostFolders(v source.Value) ([]ToolFolder, error) {
	names, err := readStrings(v)
	if err != nil {
		return nil, err
	}
	out := make([]ToolFolder, 0, len(names))
	for _, name := range names {
		f, err := readToolFolder(source.Value{Kind: source.String, Str: name})
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

// readOptions reads arguments: a string is split like a shell does, and so is
// every item of a list, because Vagrant joins them into one command line.
func readOptions(v source.Value) ([]string, error) {
	if v.Kind != source.List {
		return readWords(v)
	}
	texts, err := readTexts(v)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, s := range texts {
		words, err := shellWords(s)
		if err != nil {
			return nil, err
		}
		out = append(out, words...)
	}
	return out, nil
}

// readArguments reads a list whose items are one argument each.
func readArguments(v source.Value) ([]string, error) {
	if v.Kind != source.List {
		return nil, wrongKind("a list", v)
	}
	return readWords(v)
}

var variableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// readAssignments reads "A=1 B='x y'".
func readAssignments(v source.Value) ([]EnvVar, error) {
	words, err := readWords(v)
	if err != nil {
		return nil, err
	}
	out := make([]EnvVar, 0, len(words))
	for _, w := range words {
		name, value, found := strings.Cut(w, "=")
		if !found || !variableName.MatchString(name) {
			return nil, errors.New("expected NAME=value, several of them separated by spaces")
		}
		out = append(out, EnvVar{Name: name, Value: value})
	}
	return out, nil
}

// readVariables reads a hash of environment variables.
func readVariables(v source.Value) ([]EnvVar, error) {
	out, err := readEnv(v)
	if err != nil {
		return nil, err
	}
	for _, e := range out {
		if !variableName.MatchString(e.Name) {
			return nil, fmt.Errorf("%q is not a variable name", e.Name)
		}
		if strings.ContainsRune(e.Value, 0) {
			return nil, errors.New("a NUL character is not accepted")
		}
	}
	return out, nil
}

// readData reads a hash that a tool is given as JSON.
func readData(v source.Value) (map[string]any, error) {
	if v.Kind != source.Map {
		return nil, wrongKind("a hash", v)
	}
	value, err := pluginValue(v)
	if err != nil {
		return nil, err
	}
	out, _ := value.(map[string]any)
	return out, nil
}

// readInstall reads true, false or :force.
func readInstall(v source.Value) (string, error) {
	switch {
	case v.Kind == source.Bool && v.Bool:
		return InstallMissing, nil
	case v.Kind == source.Bool:
		return InstallNever, nil
	case (v.Kind == source.String || v.Kind == source.Symbol) && v.Str == InstallForce:
		return InstallForce, nil
	}
	return "", errors.New(`expected true, false or "force"`)
}

// The values of the install setting.
const (
	InstallMissing = "missing" // install when it is not there
	InstallNever   = "never"
	InstallForce   = "force" // install in any case
)

// oneOf reads one of a few names.
func oneOf(names ...string) func(source.Value) (string, error) {
	return func(v source.Value) (string, error) {
		s, err := readName(v)
		if err == nil && !slices.Contains(names, s) {
			err = fmt.Errorf("expected one of %s", strings.Join(names, ", "))
		}
		return s, err
	}
}

var webAddress = regexp.MustCompile(`^https?://[^\s/'"]+[^\s'"]*$`)

func readURL(v source.Value) (string, error) {
	s, err := readLine(v)
	if err == nil && !webAddress.MatchString(s) {
		err = errors.New("expected an http or https address")
	}
	return s, err
}

// dataKey is a hash that merges key by key across layers, as Vagrant does for
// the json setting of Chef and the facter setting of Puppet.
func dataKey[S any](name string, at func(*S) *Value[map[string]any]) field[S] {
	out := key(name, at, readData)
	out.merge = func(dst, src *S) {
		from, to := at(src), at(dst)
		if from.State != Set || to.State != Set {
			if from.State != Unset {
				*to = *from
			}
			return
		}
		both := maps.Clone(to.V)
		maps.Copy(both, from.V)
		*to = set(both, from.Pos)
	}
	return out
}

// folderName is a short name for a path, to tell directories in the machine
// apart.
func folderName(p string) string {
	sum := sha256.Sum256([]byte(p))
	return hex.EncodeToString(sum[:16])
}

// shares collects the synced folders that a provisioner asks for.
type shares struct {
	vm   *VM
	disk *checker // looks at the directories of this computer
	kind Value[string]
	args Value[[]string]
}

// place says where a directory is in the machine. One of this computer that is
// there is brought to guest as a synced folder.
func (s shares) place(f *ToolFolder, guest string, pos source.Pos) {
	f.Guest = guest
	host := s.disk.expand(f.Path)
	if f.Missing = !s.disk.isDir(f.Path); f.Missing {
		return
	}
	folder := &SyncedFolder{
		Name: guest, Pos: pos, HostPath: set(host, pos), GuestPath: set(guest, pos), Disabled: set(false, pos),
		NFSQuiet: set(true, pos),
	}
	if kind, ok := s.kind.Get(); ok {
		folder.Type = set(kind, s.kind.Pos)
	}
	if args, ok := s.args.Get(); ok {
		folder.RsyncArgs = set(args, s.args.Pos)
	}
	s.vm.addSyncedFolder(folder)
}

// inTool is a path of the machine, from a base directory when it is relative.
func inTool(base, name string) string {
	if path.IsAbs(name) {
		return path.Clean(name)
	}
	return path.Join(base, name)
}

// hostSetting is a setting that reads something of this computer, or acts on it.
type hostSetting struct {
	name string
	set  bool
}

func namesHost[T any](name string, v Value[T]) hostSetting { return hostSetting{name, v.State == Set} }

func foldersOfHost(name string, v Value[[]ToolFolder]) hostSetting {
	return hostSetting{name, slices.ContainsFunc(v.V, func(f ToolFolder) bool { return !f.InGuest })}
}

// usesHost names the first setting of a provisioner that uses this computer, or
// is empty. A box may not use such a provisioner.
func (p *Provisioner) usesHost() string {
	var all []hostSetting
	switch {
	case p.Chef != nil:
		all = p.Chef.hostSettings()
	case p.Puppet != nil:
		all = p.Puppet.hostSettings()
	case p.Salt != nil:
		all = p.Salt.hostSettings()
	case p.CFEngine != nil:
		all = p.CFEngine.hostSettings()
	}
	for _, s := range all {
		if s.set {
			return s.name
		}
	}
	return ""
}

// isTool says whether the type is one of chef, puppet, salt and cfengine.
func isTool(kind string) bool {
	return isChef(kind) || isPuppet(kind) || kind == "salt" || kind == "cfengine"
}

// newTool makes the settings of a provisioner for which isTool holds.
func (p *Provisioner) newTool() {
	switch {
	case isChef(p.Type):
		p.Chef = &Chef{}
	case isPuppet(p.Type):
		p.Puppet = &Puppet{}
	case p.Type == "salt":
		p.Salt = &Salt{}
	case p.Type == "cfengine":
		p.CFEngine = &CFEngine{}
	}
}

func (d *decoder) toolOption(p *Provisioner, e source.Entry) {
	switch {
	case p.Chef != nil:
		d.chefOption(p, e)
	case p.Puppet != nil:
		d.puppetOption(p, e)
	case p.Salt != nil:
		d.saltOption(p, e)
	case p.CFEngine != nil:
		assign(d, cfengineFields, p.CFEngine, p.Type, e.Key, e.Value, e.Pos)
	}
}

// toolCall reads a method in the block of a provisioner.
func (d *decoder) toolCall(p *Provisioner, c source.Call) {
	switch {
	case p.Chef != nil && p.Type != "chef_apply":
		d.chefCall(p, c)
	case p.Salt != nil:
		d.saltCall(p, c)
	default:
		d.noSuchMethod(p, c)
	}
}

func (d *decoder) noSuchMethod(p *Provisioner, c source.Call, known ...string) {
	have := "which has settings only"
	if len(known) > 0 {
		have = "accepted: " + strings.Join(known, ", ")
	}
	d.errorf(c.Pos, "unknown method %q of the %s provisioner, %s", strings.Join(c.Path, "."), p.Type, have)
}

// mergeTools sets the settings of p to low's overridden by high's.
func (p *Provisioner) mergeTools(low, high *Provisioner) {
	p.Chef = mergeSetting(low.Chef, high.Chef, chefFields(p.Type))
	p.Puppet = mergeSetting(low.Puppet, high.Puppet, puppetFieldsOf(p.Type))
	p.Salt = mergeSetting(low.Salt, high.Salt, saltFields)
	p.CFEngine = mergeSetting(low.CFEngine, high.CFEngine, cfengineFields)
}

func mergeSetting[S any](low, high *S, t fields[S]) *S {
	if low == nil && high == nil {
		return nil
	}
	out := new(S)
	for _, x := range []*S{low, high} {
		if x != nil {
			t.merge(out, x)
		}
	}
	return out
}

// finalizeTool applies the defaults of Vagrant, adds the synced folders that a
// tool needs and tells env what is secret.
func (p *Provisioner) finalizeTool(vm *VM, env *Environment) {
	disk := &checker{env: env}
	switch {
	case p.Chef != nil:
		p.Chef = p.Chef.finalized(p, shares{vm: vm, disk: disk, kind: p.Chef.SyncedFolderType})
		env.sensitive = append(env.sensitive, p.Chef.secretsOf()...)
	case p.Puppet != nil:
		p.Puppet = p.Puppet.finalized(p.Type, shares{
			vm: vm, disk: disk, kind: p.Puppet.SyncedFolderType, args: p.Puppet.SyncedFolderArgs,
		})
		env.sensitive = append(env.sensitive, p.Puppet.secretsOf()...)
	case p.Salt != nil:
		p.Salt = p.Salt.finalized(disk)
		env.sensitive = append(env.sensitive, p.Salt.secretsOf()...)
	case p.CFEngine != nil:
		p.CFEngine = p.CFEngine.finalized()
	}
}

// tool checks the settings of a provisioner for which isTool holds.
func (c *checker) tool(p *Provisioner) {
	fail := func(pos source.Pos, format string, args ...any) {
		if pos == (source.Pos{}) {
			pos = p.Pos
		}
		c.errorf(pos, "%s provisioner: "+format, append([]any{p.Type}, args...)...)
	}
	switch {
	case p.Chef != nil:
		c.chef(p, fail)
	case p.Puppet != nil:
		c.puppet(p, fail)
	case p.Salt != nil:
		c.salt(p.Salt, fail)
	case p.CFEngine != nil:
		c.cfengine(p.CFEngine, fail)
	}
}

type failure func(pos source.Pos, format string, args ...any)

// named is a setting and its name, for a message.
type named struct {
	name string
	v    Value[string]
}

// wantFiles reports the settings that name a file which is not on this computer.
func (c *checker) wantFiles(fail failure, all ...named) {
	for _, x := range all {
		if name, ok := x.v.Get(); ok && !c.isFile(name) {
			fail(x.v.Pos, "%s: the file %q does not exist", x.name, name)
		}
	}
}

// wantGuestPaths reports the settings that are not an absolute path of the
// machine.
func wantGuestPaths(fail failure, all ...named) {
	for _, x := range all {
		if name, ok := x.v.Get(); ok && !path.IsAbs(name) {
			fail(x.v.Pos, "%s: %q must be a path of the machine that starts with /", x.name, name)
		}
	}
}
