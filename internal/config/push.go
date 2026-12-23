// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"net"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// The push strategies. PushAtlas is known so that it can be refused by name.
const (
	PushLocalExec = "local-exec"
	PushFTP       = "ftp"
	PushHeroku    = "heroku"
	PushAtlas     = "atlas"
)

var pushStrategies = []string{PushAtlas, PushFTP, PushHeroku, PushLocalExec}

const supportedStrategies = PushFTP + ", " + PushHeroku + ", " + PushLocalExec

// Push is one config.push.define. Only the settings of its strategy are set.
type Push struct {
	Name     string
	Strategy string
	Pos      source.Pos // the first definition

	LocalExec *LocalExecPush
	FTP       *FTPPush
	Heroku    *HerokuPush
}

// LocalExecPush runs a program on this computer.
type LocalExecPush struct {
	Inline, Script Value[string]
	Args           Value[[]string]
}

// FTPPush uploads files by FTP, or by SFTP when Secure.
type FTPPush struct {
	Host, Username, Password Value[string]
	Destination, Dir         Value[string]
	Passive, Secure          Value[bool]
	Include, Exclude         Value[[]string]
}

// HerokuPush deploys a git repository to Heroku.
type HerokuPush struct {
	App, Dir, GitBin, Remote Value[string]
}

var localExecFields = fields[LocalExecPush]{
	key("args", func(p *LocalExecPush) *Value[[]string] { return &p.Args }, readPushArgs),
	key("inline", func(p *LocalExecPush) *Value[string] { return &p.Inline }, readString),
	key("script", func(p *LocalExecPush) *Value[string] { return &p.Script }, readString),
}

var ftpPushFields = fields[FTPPush]{
	key("destination", func(p *FTPPush) *Value[string] { return &p.Destination }, readString),
	key("dir", func(p *FTPPush) *Value[string] { return &p.Dir }, readString),
	appended("exclude", func(p *FTPPush) *Value[[]string] { return &p.Exclude }),
	key("host", func(p *FTPPush) *Value[string] { return &p.Host }, readString),
	appended("include", func(p *FTPPush) *Value[[]string] { return &p.Include }),
	key("passive", func(p *FTPPush) *Value[bool] { return &p.Passive }, readBool),
	key("password", func(p *FTPPush) *Value[string] { return &p.Password }, readString),
	key("secure", func(p *FTPPush) *Value[bool] { return &p.Secure }, readBool),
	key("username", func(p *FTPPush) *Value[string] { return &p.Username }, readString),
}

var herokuPushFields = fields[HerokuPush]{
	key("app", func(p *HerokuPush) *Value[string] { return &p.App }, readString),
	key("dir", func(p *HerokuPush) *Value[string] { return &p.Dir }, readString),
	key("git_bin", func(p *HerokuPush) *Value[string] { return &p.GitBin }, readString),
	key("remote", func(p *HerokuPush) *Value[string] { return &p.Remote }, readString),
}

// appended is a list every mention adds to, without repeating an item.
func appended[S any](name string, at func(*S) *Value[[]string]) field[S] {
	add := func(dst *S, items []string, pos source.Pos) {
		all := slices.Clone(at(dst).V)
		for _, item := range items {
			if !slices.Contains(all, item) {
				all = append(all, item)
			}
		}
		*at(dst) = set(all, pos)
	}
	return field[S]{
		name: name,
		set: func(dst *S, v source.Value, pos source.Pos) error {
			items, err := readStrings(v)
			if err != nil {
				return err
			}
			add(dst, items, pos)
			return nil
		},
		merge: func(dst, src *S) {
			if from := at(src); from.State == Set {
				add(dst, from.V, from.Pos)
			}
		},
	}
}

// readPushArgs reads the arguments of local-exec. A string is split into words
// as the shell Vagrant passes it to would split it; what that shell would expand
// or act on is refused.
func readPushArgs(v source.Value) ([]string, error) {
	const want = "a string or a list of strings and integers"
	switch v.Kind {
	case source.String:
		return shellWords(v.Str)
	case source.Int:
		return []string{strconv.FormatInt(v.Int, 10)}, nil
	case source.List:
		out := make([]string, 0, len(v.List))
		for _, x := range v.List {
			switch x.Kind {
			case source.String:
				out = append(out, x.Str)
			case source.Int:
				out = append(out, strconv.FormatInt(x.Int, 10))
			case source.Null, source.Bool, source.Float, source.Symbol, source.List, source.Map, source.Range:
				return nil, wrongKind(want, x)
			}
		}
		return out, nil
	case source.Null, source.Bool, source.Float, source.Symbol, source.Map, source.Range:
	}
	return nil, wrongKind(want, v)
}

// pushDef is one config.push.define, before the definitions of a name are put
// together. Its settings are read once the strategy is known.
type pushDef struct {
	name     string
	strategy string // empty if not written
	entries  []source.Entry
	pos      source.Pos
}

// pushCall reads config.push.define. A push runs programs on this computer and
// sends files away, so a box may not define one.
func (d *decoder) pushCall(f *fragment, c source.Call, where place) {
	if d.fromBox {
		d.warnf(c.Pos, "config.push.define in a box Vagrantfile is ignored, because it runs programs on "+
			"this computer and sends its files away; define it in your own Vagrantfile")
		return
	}
	if where != inTop {
		d.warnf(c.Pos, "config.push.define inside a machine or provider block has no effect; "+
			"move it out of the block")
		return
	}
	d.maxArgs(c, 1)
	name, ok := d.argName(c, 0, "a push name")
	if !ok {
		return
	}
	def := &pushDef{name: name, pos: c.Pos}
	for _, e := range c.Kwargs {
		if e.Key != "strategy" {
			d.errorf(e.Pos, "unknown option %q for push.define; accepted: strategy", e.Key)
			continue
		}
		s, err := readName(e.Value)
		if err != nil || s == "" {
			d.errorf(e.Pos, "push.define: strategy must be a non-empty string or symbol")
			continue
		}
		def.strategy = s
	}
	if c.Block != nil {
		if c.Block.HasOverride {
			d.errorf(c.Block.Pos, "push.define takes a block with one parameter")
		}
		for _, n := range c.Block.Body {
			if e, ok := d.pushEntry(n); ok {
				def.entries = append(def.entries, e)
			}
		}
	}
	f.pushes = append(f.pushes, def)
}

// pushEntry reads one line of a push block: a setting, or Vagrant's include and
// exclude methods, which add to their lists.
func (d *decoder) pushEntry(n source.Node) (source.Entry, bool) {
	var e source.Entry
	switch n := n.(type) {
	case source.Setting:
		if len(n.Path) != 1 {
			d.errorf(n.Pos, "unknown key %q in a push block", strings.Join(n.Path, "."))
			return e, false
		}
		e = source.Entry{Key: n.Path[0], Value: n.Value, Pos: n.Pos}
	case source.Call:
		name := strings.Join(n.Path, ".")
		if (name != "include" && name != "exclude") || len(n.Args) != 1 || len(n.Kwargs) != 0 || n.Block != nil {
			d.errorf(n.Pos, "only settings, include and exclude are accepted inside a push block, not %q", name)
			return e, false
		}
		e = source.Entry{Key: name, Value: n.Args[0], Pos: n.Pos}
	default:
		d.errorf(source.Pos{}, "unsupported configuration node %T", n)
		return e, false
	}
	// Scrubbed even if the push is later found to be wrong.
	if e.Key == "password" && e.Value.Kind == source.String && e.Value.Str != "" {
		d.sensitive = append(d.sensitive, e.Value.Str)
	}
	return e, true
}

// pushes puts the definitions of each name together, in the order the names
// first appear, and reads their settings.
func (d *decoder) pushes(defs []*pushDef) []*Push {
	var names []string
	byName := map[string][]*pushDef{}
	for _, def := range defs {
		if byName[def.name] == nil {
			names = append(names, def.name)
		}
		byName[def.name] = append(byName[def.name], def)
	}

	var out []*Push
	for _, name := range names {
		same := byName[name]
		if len(same) == 0 {
			continue // every name was put there with a definition
		}
		p := &Push{Name: name, Strategy: name, Pos: same[0].pos}
		var entries []source.Entry
		for _, def := range same {
			if def.strategy != "" && def.strategy != p.Strategy {
				// Settings of one strategy mean nothing to another.
				if slices.Contains(pushStrategies, p.Strategy) {
					if len(entries) > 0 {
						d.warnf(def.pos, "push %q changes its strategy from %q to %q; the earlier settings are dropped",
							name, p.Strategy, def.strategy)
					}
					entries = nil
				}
				p.Strategy = def.strategy
			}
			entries = append(entries, def.entries...)
		}
		d.pushSettings(p, entries)
		out = append(out, p)
	}
	return out
}

func (d *decoder) pushSettings(p *Push, entries []source.Entry) {
	scope := "push " + strconv.Quote(p.Name)
	switch p.Strategy {
	case PushLocalExec:
		p.LocalExec = readPush(d, localExecFields, scope, entries)
	case PushFTP:
		s := readPush(d, ftpPushFields, scope, entries)
		unsetDefault(&s.Destination, "/", p.Pos)
		unsetDefault(&s.Dir, ".", p.Pos)
		boolDefault(&s.Passive, true)
		boolDefault(&s.Secure, false)
		p.FTP = s
	case PushHeroku:
		s := readPush(d, herokuPushFields, scope, entries)
		unsetDefault(&s.Dir, ".", p.Pos)
		unsetDefault(&s.GitBin, "git", p.Pos)
		unsetDefault(&s.Remote, "heroku", p.Pos)
		p.Heroku = s
	case PushAtlas:
		// Its settings are not read: the service is gone.
	default:
		d.errorf(p.Pos, "%s: unknown strategy %q; supported: %s", scope, p.Strategy, supportedStrategies)
	}
}

// unsetDefault gives a setting its default only when it was not written: as in
// Vagrant, one set to nil is missing.
func unsetDefault(v *Value[string], value string, pos source.Pos) {
	if v.State == Unset {
		*v = set(value, pos)
	}
}

func readPush[S any](d *decoder, t fields[S], scope string, entries []source.Entry) *S {
	out := new(S)
	for _, e := range entries {
		assign(d, t, out, scope, e.Key, e.Value, e.Pos)
	}
	return out
}

// Validate checks the settings of one push. It reads no file.
func (p *Push) Validate() source.Diagnostics {
	c := pushCheck{push: p}
	switch {
	case p.LocalExec != nil:
		s := p.LocalExec
		inline, script := !blank(s.Inline), !blank(s.Script)
		switch {
		case !inline && !script:
			c.errorf(p.Pos, "one of script and inline is required")
		case inline && script:
			c.errorf(s.Script.Pos, "script and inline cannot both be set")
		}
	case p.FTP != nil:
		c.ftp(p.FTP)
	case p.Heroku != nil:
		s := p.Heroku
		c.require("dir", s.Dir)
		c.require("git_bin", s.GitBin)
		c.require("remote", s.Remote)
		// git would read a leading "-" as an option.
		if strings.HasPrefix(s.Remote.V, "-") || strings.ContainsFunc(s.Remote.V, unicode.IsSpace) {
			c.errorf(s.Remote.Pos, "remote must not start with \"-\" or contain blanks")
		}
		if v, ok := s.App.Get(); ok && !ValidAppName(v) {
			c.errorf(s.App.Pos, "app must be letters, digits, \".\", \"_\" and \"-\", starting with a letter or digit")
		}
	case p.Strategy == PushAtlas:
		c.add(source.Warning, p.Pos, "the atlas strategy belongs to a HashiCorp service that was shut down; "+
			"\"vgo push\" refuses it")
	}
	return c.found
}

// ValidAppName reports whether s can name a Heroku application, and so be part
// of the address of its repository.
func ValidAppName(s string) bool {
	for i, r := range s {
		alnum := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
		if !alnum && (i == 0 || r != '.' && r != '_' && r != '-') {
			return false
		}
	}
	return s != ""
}

type pushCheck struct {
	push  *Push
	found source.Diagnostics
}

func (c *pushCheck) add(severity source.Severity, pos source.Pos, message string) {
	if pos == (source.Pos{}) {
		pos = c.push.Pos
	}
	c.found = append(c.found, source.Diagnostic{
		Severity: severity, Pos: pos, Message: "push " + strconv.Quote(c.push.Name) + ": " + message,
	})
}

func (c *pushCheck) errorf(pos source.Pos, message string) { c.add(source.Error, pos, message) }

func blank(v Value[string]) bool { return strings.TrimSpace(v.Or("")) == "" }

func (c *pushCheck) require(name string, v Value[string]) {
	if blank(v) {
		c.errorf(v.Pos, name+" is required")
	}
}

func (c *pushCheck) ftp(s *FTPPush) {
	c.require("host", s.Host)
	c.require("username", s.Username)
	c.require("destination", s.Destination)
	c.require("dir", s.Dir)
	if !blank(s.Host) {
		if _, port, err := net.SplitHostPort(s.Host.V); err == nil {
			if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
				c.errorf(s.Host.Pos, "the port of host must be a number from 1 to 65535")
			}
		}
	}
	if !s.Secure.V && !s.Passive.V {
		c.errorf(s.Passive.Pos, "passive = false (active mode) is not implemented yet; remove it, or set secure = true")
		c.found[len(c.found)-1].NotImplemented = true
	}
	for _, list := range []struct {
		name string
		v    Value[[]string]
	}{{"include", s.Include}, {"exclude", s.Exclude}} {
		if slices.ContainsFunc(list.v.V, func(item string) bool { return item == "" }) {
			c.errorf(list.v.Pos, list.name+" must not be empty")
		}
	}
}
