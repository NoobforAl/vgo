// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"regexp"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// TriggerAll is the action of a trigger that runs around every action.
const TriggerAll = "all"

// triggerActions are the actions of a machine that a trigger can name.
var triggerActions = []string{
	"up", "halt", "destroy", "reload", "provision", "suspend", "resume",
	"snapshot_save", "snapshot_restore", "snapshot_delete", "package", "run_command",
}

// Triggers are the triggers of one machine, in the order they run: those of the
// whole project in the order defined, then those of the machine.
type Triggers struct {
	Before, After []*Trigger
}

// merge adds the triggers of a higher layer. As in Vagrant, none replaces
// another. Neither side is changed.
func (t *Triggers) merge(src *Triggers) {
	t.Before = slices.Concat(t.Before, src.Before)
	t.After = slices.Concat(t.After, src.After)
}

// Trigger is one config.trigger.before or after entry for one action. It is not
// changed once decoded.
type Trigger struct {
	Action           string // an action of a machine, or TriggerAll
	Name, Info, Warn string
	// ContinueOnError is on_error = :continue. The default is to halt.
	ContinueOnError bool
	// Ignore names the actions that a TriggerAll trigger does not run around.
	Ignore []string
	// OnlyOn limits the machines. Empty means every machine.
	OnlyOn []MachineMatch
	// Run is a command of this computer, and RunRemote a shell provisioner that
	// runs in the machine. Either may be nil.
	Run       *HostScript
	RunRemote *Provisioner
	ExitCodes []int // the statuses of Run that are not a failure
	Abort     int   // the status to end vgo with; 0 goes on
	Pos       source.Pos
}

// HostScript is the run of a trigger. One of Inline and Path is set.
type HostScript struct {
	Inline, Path string
	Args         ShellArgs // of Path
}

// MachineMatch is one entry of only_on: a machine name, or a regular
// expression written between slashes, which no machine name can contain.
type MachineMatch struct {
	Name    string
	Pattern *regexp.Regexp
}

// Match reports whether the entry names the machine.
func (m MachineMatch) Match(machine string) bool {
	if m.Pattern != nil {
		return m.Pattern.MatchString(machine)
	}
	return m.Name == machine
}

// AppliesTo reports whether the trigger runs before or after the action of the
// machine.
func (t *Trigger) AppliesTo(action, machine string) bool {
	switch {
	case t.Action == TriggerAll && slices.Contains(t.Ignore, action):
		return false
	case t.Action != TriggerAll && t.Action != action:
		return false
	}
	return len(t.OnlyOn) == 0 || slices.ContainsFunc(t.OnlyOn, func(m MachineMatch) bool {
		return m.Match(machine)
	})
}

const noRubyTrigger = "Ruby code is not run, so trigger.ruby is not implemented yet; use run or run_remote"

// trigger decodes config.trigger.before and config.trigger.after.
func (d *decoder) trigger(t *Triggers, c source.Call) {
	stage := c.Path[len(c.Path)-1]
	what := "config.trigger." + stage
	if d.fromBox {
		// A box is downloaded from others, and a trigger runs commands here.
		d.warnf(c.Pos, "%s in a box Vagrantfile is ignored, because it runs commands on this computer; "+
			"set it in your own Vagrantfile", what)
		return
	}

	actions, hash := d.triggerActions(c, what)
	settings := d.triggerSettings(c, what, hash)
	if settings == nil {
		return
	}
	proto := Trigger{Pos: c.Pos}
	var exitCodes, ignore source.Pos
	for _, e := range settings {
		switch e.Key {
		case "ignore":
			ignore = e.Pos
		case "exit_codes":
			exitCodes = e.Pos
		}
		d.triggerSetting(&proto, what, e)
	}

	runs := proto.Run != nil || proto.RunRemote != nil
	if proto.Abort != 0 && runs {
		d.warnf(c.Pos, "%s: run and run_remote of this trigger never run, because abort ends vgo first", what)
	}
	if exitCodes.Line != 0 && proto.Run == nil {
		d.warnf(exitCodes, "%s: exit_codes has no effect without run", what)
	}
	if proto.ExitCodes == nil {
		proto.ExitCodes = []int{0}
	}
	if len(proto.Ignore) > 0 && slices.ContainsFunc(actions, func(a string) bool { return a != TriggerAll }) {
		d.warnf(ignore, "%s: ignore only has an effect on a trigger for :all", what)
	}

	for _, a := range actions {
		next := proto
		next.Action = a
		if stage == "before" {
			t.Before = append(t.Before, &next)
		} else {
			t.After = append(t.After, &next)
		}
	}
}

// triggerActions reads the actions a trigger names, which may be given one by
// one or as lists. A hash written last holds settings, as in Vagrant.
func (d *decoder) triggerActions(c source.Call, what string) (actions []string, hash []source.Entry) {
	args := c.Args
	if n := len(args); n > 1 && args[n-1].Kind == source.Map {
		args, hash = args[:n-1], args[n-1].Map
	}
	var flat []source.Value
	var flatten func([]source.Value)
	flatten = func(values []source.Value) {
		for _, v := range values {
			if v.Kind == source.List {
				flatten(v.List)
				continue
			}
			flat = append(flat, v)
		}
	}
	flatten(args)
	if len(flat) == 0 {
		d.errorf(c.Pos, "%s needs an action, such as :up or :all", what)
	}
	for _, v := range flat {
		name, err := readName(v)
		switch {
		case err != nil || name == "":
			d.errorf(c.Pos, "%s: an action must be a non-empty string or symbol", what)
			continue
		case strings.Contains(name, "::"):
			d.missingf(c.Pos, "%s: %q is a Vagrant action class; triggers on action classes are not implemented yet", what, name)
			continue
		case name != TriggerAll && !slices.Contains(triggerActions, name):
			d.warnf(c.Pos, "%s: there is no action %q, so this trigger never runs; actions: %s, all",
				what, name, strings.Join(triggerActions, ", "))
		}
		actions = append(actions, name)
	}
	return actions, hash
}

// triggerSettings joins what the block and then the options of a trigger set. A
// name appears once, with what was written last; nil leaves it unset. It returns
// nil for a trigger that was given neither a block nor an option.
func (d *decoder) triggerSettings(c source.Call, what string, hash []source.Entry) []source.Entry {
	written := []source.Entry{}
	if b := c.Block; b != nil {
		if b.HasOverride {
			d.errorf(b.Pos, "%s takes a block with one parameter", what)
		}
		for _, n := range b.Body {
			s, isSetting := n.(source.Setting)
			call, isCall := n.(source.Call)
			switch {
			case isSetting && len(s.Path) == 1:
				written = append(written, source.Entry{Key: s.Path[0], Value: s.Value, Pos: s.Pos})
			case isSetting && len(s.Path) > 1 && s.Path[0] == "ruby",
				isCall && len(call.Path) > 0 && call.Path[0] == "ruby":
				d.missingf(n.Position(), "%s: %s", what, noRubyTrigger)
			case isSetting:
				d.errorf(s.Pos, "%s: unknown setting %q", what, strings.Join(s.Path, "."))
			default:
				d.errorf(n.Position(), "%s: only settings are accepted inside a trigger block", what)
			}
		}
	}
	written = append(append(written, hash...), c.Kwargs...)
	if c.Block == nil && len(written) == 0 {
		d.errorf(c.Pos, "%s needs a block or options that say what the trigger does", what)
		return nil
	}

	out := []source.Entry{}
	for _, e := range written {
		if e.Pos.Line == 0 {
			e.Pos = c.Pos
		}
		if i := slices.IndexFunc(out, func(o source.Entry) bool { return o.Key == e.Key }); i >= 0 {
			out[i] = e
			continue
		}
		out = append(out, e)
	}
	return slices.DeleteFunc(out, func(e source.Entry) bool { return e.Value.Kind == source.Null })
}

var triggerKeys = "abort, exit_codes, ignore, info, name, on_error, only_on, run, run_remote, type, warn"

func (d *decoder) triggerSetting(t *Trigger, what string, e source.Entry) {
	bad := func(err error) { d.errorf(e.Pos, "%s: %s: %v", what, e.Key, err) }
	text := func(dst *string) {
		s, err := readString(e.Value)
		if err != nil {
			bad(err)
			return
		}
		*dst = s
	}
	switch e.Key {
	case "name":
		text(&t.Name)
	case "info":
		text(&t.Info)
	case "warn":
		text(&t.Warn)
	case "on_error":
		s, err := readName(e.Value)
		switch {
		case err != nil:
			bad(err)
		case s != "halt" && s != "continue":
			d.errorf(e.Pos, "%s: on_error must be :halt or :continue", what)
		default:
			t.ContinueOnError = s == "continue"
		}
	case "ignore":
		names, err := readNames(e.Value)
		if err != nil {
			bad(err)
			return
		}
		for _, name := range names {
			if !slices.Contains(triggerActions, name) {
				d.warnf(e.Pos, "%s: ignore names %q, which is not an action", what, name)
			}
		}
		t.Ignore = names
	case "only_on":
		t.OnlyOn = d.onlyOn(e, what)
	case "run":
		t.Run = d.hostScript(e, what)
	case "run_remote":
		t.RunRemote = d.remoteScript(e, what)
	case "exit_codes":
		values := []source.Value{e.Value}
		if e.Value.Kind == source.List {
			values = e.Value.List
		}
		codes := make([]int, 0, len(values))
		for _, v := range values {
			code, err := readStrictInt(v)
			if err != nil {
				bad(err)
				return
			}
			codes = append(codes, code)
		}
		t.ExitCodes = codes
	case "abort":
		d.abort(t, e, what)
	case "type":
		d.triggerType(e, what)
	case "ruby":
		d.missingf(e.Pos, "%s: %s", what, noRubyTrigger)
	default:
		d.errorf(e.Pos, "%s: unknown setting %q; accepted: %s", what, e.Key, triggerKeys)
	}
}

// abort reads true, which stands for the status 1, or a status.
func (d *decoder) abort(t *Trigger, e source.Entry, what string) {
	switch {
	case e.Value.Kind == source.Bool && e.Value.Bool:
		t.Abort = 1
	case e.Value.Kind == source.Bool:
		d.warnf(e.Pos, "%s: abort = false has no effect", what)
	case e.Value.Kind == source.Int && e.Value.Int >= 1 && e.Value.Int <= 255:
		t.Abort = int(e.Value.Int)
	default:
		d.errorf(e.Pos, "%s: abort must be true or an exit status from 1 to 255", what)
	}
}

// triggerType accepts only the default, "action", which runs around the actions
// of a machine.
func (d *decoder) triggerType(e source.Entry, what string) {
	kind, err := readName(e.Value)
	switch {
	case err != nil:
		d.errorf(e.Pos, "%s: type: %v", what, err)
	case kind == "action":
	case kind == "hook":
		d.missingf(e.Pos, "%s: hook triggers (type :hook) are not implemented yet", what)
	case kind == "command":
		d.missingf(e.Pos, "%s: command triggers (type :command) are not implemented yet; "+
			"without type a trigger runs around the action on each machine", what)
	default:
		d.errorf(e.Pos, "%s: unknown type %q", what, kind)
	}
}

func (d *decoder) onlyOn(e source.Entry, what string) []MachineMatch {
	values := []source.Value{e.Value}
	if e.Value.Kind == source.List {
		values = e.Value.List
	}
	out := make([]MachineMatch, 0, len(values))
	for _, v := range values {
		s, err := readString(v)
		if err != nil {
			d.errorf(e.Pos, "%s: only_on: %v", what, err)
			continue
		}
		m := MachineMatch{Name: s}
		if len(s) > 1 && strings.HasPrefix(s, "/") && strings.HasSuffix(s, "/") {
			pattern, err := regexp.Compile(s[1 : len(s)-1])
			if err != nil {
				d.errorf(e.Pos, "%s: only_on: %q is not a regular expression vgo can use: %v", what, s, err)
				continue
			}
			m.Pattern = pattern
		}
		out = append(out, m)
	}
	if len(out) == 0 {
		// An empty list would otherwise mean every machine.
		d.errorf(e.Pos, "%s: only_on must name at least one machine", what)
	}
	return out
}

// hostScript reads run. Vagrant takes inline, path and args from it.
func (d *decoder) hostScript(e source.Entry, what string) *HostScript {
	entries, err := readMap(e.Value)
	if err != nil {
		d.errorf(e.Pos, "%s: run: %v", what, err)
		return nil
	}
	out := &HostScript{}
	var hasInline, hasPath bool
	for _, x := range entries {
		if x.Value.Kind == source.Null {
			continue
		}
		pos := x.Pos
		if pos.Line == 0 {
			pos = e.Pos
		}
		bad := func(err error) { d.errorf(pos, "%s: run.%s: %v", what, x.Key, err) }
		switch x.Key {
		case "inline":
			hasInline = true
			if out.Inline, err = readString(x.Value); err != nil {
				bad(err)
			} else if strings.TrimSpace(out.Inline) == "" {
				d.errorf(pos, "%s: run.inline must not be empty", what)
			}
		case "path":
			hasPath = true
			if out.Path, err = readString(x.Value); err != nil {
				bad(err)
			} else if out.Path == "" || remoteScript.MatchString(out.Path) {
				d.errorf(pos, "%s: run.path must name a file of this computer", what)
			}
		case "args":
			if out.Args, err = readShellArgs(x.Value); err != nil {
				bad(err)
			}
		case "privileged":
			if on, err := readBool(x.Value); err != nil {
				bad(err)
			} else if on {
				d.warnf(pos, "%s: run.privileged is ignored: the command runs as you", what)
			}
		case "powershell_args":
			d.warnf(pos, "%s: run.powershell_args is not supported and is ignored", what)
		case "keep_color":
			// vgo never colors the output of a command, so there is nothing to do.
			if _, err := readBool(x.Value); err != nil {
				bad(err)
			}
		default:
			d.errorf(pos, "%s: run does not take %q; accepted: args, inline, path", what, x.Key)
		}
	}
	switch {
	case hasInline == hasPath:
		d.errorf(e.Pos, "%s: run needs inline or path, and not both", what)
	case hasInline && len(out.Args.Values) > 0:
		d.errorf(e.Pos, "%s: run.args needs run.path; write the arguments into inline", what)
	}
	return out
}

// remoteScript reads run_remote, which takes what the shell provisioner does.
func (d *decoder) remoteScript(e source.Entry, what string) *Provisioner {
	entries, err := readMap(e.Value)
	if err != nil {
		d.errorf(e.Pos, "%s: run_remote: %v", what, err)
		return nil
	}
	shell := &Shell{}
	for _, x := range entries {
		pos := x.Pos
		if pos.Line == 0 {
			pos = e.Pos
		}
		assign(d, shellFields, shell, what+": run_remote", x.Key, x.Value, pos)
	}
	shell.finalize()
	hasInline, hasPath := shell.Inline.State == Set, shell.Path.State == Set
	switch {
	case shell.Reboot.V:
		d.missingf(e.Pos, "%s: run_remote.reboot is not implemented yet in a trigger; use a shell provisioner", what)
	case hasInline && hasPath:
		d.errorf(e.Pos, "%s: run_remote takes inline or path, not both", what)
	case !hasInline && !hasPath && !shell.Reset.V:
		d.errorf(e.Pos, "%s: run_remote needs inline, path or reset", what)
	}
	if shell.Sensitive.V {
		for _, v := range shell.Env.V {
			d.sensitive = append(d.sensitive, v.Value)
		}
	}
	return &Provisioner{
		Type: "shell", Run: set("always", e.Pos), Pos: e.Pos, Shell: shell,
	}
}

// triggers checks that the scripts of the triggers are there.
func (c *checker) triggers(t Triggers) {
	seenRun, seenRemote := map[*HostScript]bool{}, map[*Provisioner]bool{}
	for _, tr := range slices.Concat(t.Before, t.After) {
		if r := tr.Run; r != nil && !seenRun[r] {
			seenRun[r] = true
			if r.Path != "" && !c.isFile(r.Path) {
				c.errorf(tr.Pos, "trigger run: script %q does not exist", r.Path)
			}
		}
		if p := tr.RunRemote; p != nil && !seenRemote[p] {
			seenRemote[p] = true
			if path, ok := p.Shell.Path.Get(); ok && !remoteScript.MatchString(path) && !c.isFile(path) {
				c.errorf(p.Shell.Path.Pos, "trigger run_remote: script %q does not exist", path)
			}
		}
	}
}
