// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

// Package rubyfile reads the declarative subset of Ruby that Vagrantfiles may
// use (ADR-005). It only reads: no code from a file is ever run. Anything
// outside the subset is an error that names the construct.
package rubyfile

import (
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/NoobforAl/vgo/internal/config/source"
)

const (
	// maxSize bounds the input. Real Vagrantfiles are a few kilobytes.
	maxSize = 1 << 20
	// maxBlockDepth bounds blocks inside blocks.
	maxBlockDepth = 32
)

// blockCalls are the calls that may have a block.
var blockCalls = []string{
	"vm.define", "vm.provider", "vm.provision", "vm.disk", "vm.cloud_init",
	"trigger.before", "trigger.after", "push.define",
}

type parser struct {
	path    string
	plugins []string // the providers of plugins
	toks    []token
	i       int
	file    *source.File
	globals map[string]*global
	// budget is what references to globals may still copy.
	budget int
	// vars holds the variables of the loops being read and their items.
	vars map[string]source.Value
	// loopBudget is the tokens that loops may still read.
	loopBudget int
}

// scope is the block being read.
type scope struct {
	params []string // its block parameters
	outer  []string // the parameters of the blocks around it
	depth  int      // zero at the top of the file
	// nodes collects what is set on each parameter.
	nodes [2][]source.Node
	// lenient passes over statements outside the subset and keeps them in unread.
	lenient bool
	unread  source.Diagnostics
}

// Parse reads a Vagrantfile written in the Ruby subset. The error, if any, is
// source.Diagnostics. path is used in positions and recorded in the result.
func Parse(path string, src []byte, plugins ...string) (*source.File, error) {
	start := source.Pos{File: path, Line: 1, Column: 1}
	if len(src) > maxSize {
		return nil, source.Errorf(start, "the file is %d bytes; at most %d are accepted", len(src), maxSize)
	}
	text := strings.TrimPrefix(string(src), "\ufeff")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !utf8.ValidString(text) {
		return nil, source.Errorf(invalidAt(path, text), "the file is not valid UTF-8")
	}
	toks, err := lex(path, text)
	if err != nil {
		return nil, err
	}
	p := &parser{
		path:       path,
		plugins:    plugins,
		toks:       toks,
		file:       &source.File{Path: path},
		globals:    map[string]*global{},
		budget:     maxExpansion,
		vars:       map[string]source.Value{},
		loopBudget: maxLoopTokens,
	}
	if p.boxTemplate() {
		return p.file, nil
	}
	if err := p.statements(&scope{}, ""); err != nil {
		return nil, err
	}
	return p.file, nil
}

// invalidAt returns where the first byte that is not UTF-8 is.
func invalidAt(path, text string) source.Pos {
	line, col := 1, 1
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if r == utf8.RuneError && size == 1 {
			break
		}
		i += size
		col++
		if r == '\n' {
			line, col = line+1, 1
		}
	}
	return source.Pos{File: path, Line: line, Column: col}
}

func (p *parser) peek() token { return p.toks[p.i] }

// peekAt looks n tokens ahead, stopping at the end of the file.
func (p *parser) peekAt(n int) token { return p.toks[min(p.i+n, len(p.toks)-1)] }

func (p *parser) next() token {
	t := p.toks[p.i]
	if t.kind != tEOF {
		p.i++
	}
	return t
}

func (p *parser) skipNewlines() {
	for p.peek().kind == tNewline {
		p.next()
	}
}

func (p *parser) pos(t token) source.Pos {
	return source.Pos{File: p.path, Line: t.line, Column: t.col}
}

func (p *parser) errorf(t token, format string, args ...any) error {
	return source.Errorf(p.pos(t), format, args...)
}

func (p *parser) warnf(at source.Pos, format string, args ...any) {
	d := source.Errorf(at, format, args...)[0]
	d.Severity = source.Warning
	p.file.Warnings = append(p.file.Warnings, d)
}

// statements reads statements up to term, which is "end", "}" or, at the top of
// the file, empty.
func (p *parser) statements(sc *scope, term string) error {
	for {
		p.skipNewlines()
		t := p.peek()
		switch {
		case t.kind == tEOF && term == "":
			return nil
		case t.kind == tEOF:
			return p.errorf(t, "unexpected end of file: a block is missing its %q", term)
		case term == "end" && t.word("end"), term == "}" && t.is("}"):
			p.next()
			return nil
		}
		start, before := p.i, sc.nodes
		err := p.statement(sc)
		after := p.peek()
		ends := after.kind == tNewline || after.kind == tEOF ||
			term == "end" && after.word("end") || term == "}" && after.is("}")
		if err == nil && !ends {
			err = p.rejectTrailing(after)
		}
		if err == nil {
			continue
		}
		diags, ok := errors.AsType[source.Diagnostics](err)
		if !sc.lenient || !ok {
			return err
		}
		p.i, sc.nodes = start, before
		sc.unread = append(sc.unread, diags...)
		if err := p.skipStatement(term); err != nil {
			return err
		}
	}
}

func (p *parser) statement(sc *scope) error {
	t := p.peek()
	switch {
	case t.kind == tGVar:
		return p.assign(sc)
	case t.word("Vagrant"):
		return p.vagrantCall(sc)
	case t.kind == tIdent && slices.Contains(sc.params, t.text):
		return p.member(sc, slices.Index(sc.params, t.text))
	case p.startsLoop():
		return p.loop(sc)
	case t.kind == tIdent && p.isLoopVariable(t.text) && p.peekAt(1).is("."):
		return p.errorf(t, "%q is a loop variable: it can only be used as a value", t.text)
	case t.kind == tIdent && slices.Contains(sc.outer, t.text) && p.peekAt(1).is("."):
		return p.errorf(t, "%q is the variable of an outer block; %s", t.text, usable(sc))
	case t.kind == tIdent && constant(t.text) && p.peekAt(1).is("="):
		return p.assign(sc)
	}
	return p.rejectStatement(sc, t)
}

// usable says which variables a statement in sc may start with.
func usable(sc *scope) string {
	if len(sc.params) == 0 {
		return "this block has no variable of its own"
	}
	return "only " + strings.Join(sc.params, " or ") + " can be used here"
}

// member reads an assignment or a call on a block parameter, the slot-th one.
func (p *parser) member(sc *scope, slot int) error {
	start := p.next()
	if !p.peek().is(".") {
		return p.rejectTrailing(p.peek())
	}
	var path []string
	var name token
	for p.peek().is(".") {
		p.next()
		p.skipNewlines()
		name = p.next()
		if name.kind == tLabel {
			return p.errorf(name, "expected a space before %q", ":")
		}
		if name.kind != tIdent {
			return p.reject(name)
		}
		if strings.HasSuffix(name.text, "?") || strings.HasSuffix(name.text, "!") {
			return p.errorf(name, "method call %q is not supported: only settings and configuration calls are", name.text)
		}
		path = append(path, name.text)
	}
	if p.peek().is("=") {
		p.next()
		p.skipNewlines()
		value, err := p.value(0)
		if err != nil {
			return err
		}
		if p.peek().is(",") {
			return p.errorf(p.peek(), "multiple values in one assignment are not supported; write an array [...]")
		}
		sc.nodes[slot] = append(sc.nodes[slot], source.Setting{Path: path, Value: value, Pos: p.pos(start)})
		return nil
	}
	call, err := p.call(sc, path, start, name)
	if err != nil {
		return err
	}
	sc.nodes[slot] = append(sc.nodes[slot], call)
	return nil
}

// call reads the arguments and block that follow the method name.
func (p *parser) call(sc *scope, path []string, start, name token) (source.Call, error) {
	call := source.Call{Path: path, Pos: p.pos(start)}
	parens, err := p.arguments(&call)
	if err != nil {
		return call, err
	}
	open := p.peek()
	if !open.word("do") && !open.is("{") {
		if !parens && len(call.Args) == 0 && len(call.Kwargs) == 0 {
			return call, p.rejectBare(name)
		}
		return call, nil
	}
	if open.is("{") && !parens && len(call.Args)+len(call.Kwargs) > 0 {
		return call, p.errorf(open, "a { } block needs parentheses around the arguments; add them or use do ... end")
	}
	joined := strings.Join(path, ".")
	if !slices.Contains(blockCalls, joined) {
		if loopMethod(name.text) {
			return call, p.errorf(name, "loop (.%s) is not supported: write each item out", name.text)
		}
		if joined == "ruby" {
			return call, p.errorf(name, "Ruby trigger blocks (ruby do ... end) are not supported: no code is run")
		}
		return call, p.errorf(open, "a block on %q is not supported; blocks are accepted on %s",
			joined, strings.Join(blockCalls, ", "))
	}
	call.Block, err = p.callBlock(sc, joined, call)
	return call, err
}

func (p *parser) callBlock(sc *scope, joined string, call source.Call) (*source.Block, error) {
	open := p.peek()
	block := &source.Block{Pos: p.pos(open)}
	maxParams := 1
	if joined == "vm.provider" {
		maxParams = 2
		if len(call.Args) == 0 || call.Args[0].Kind != source.String && call.Args[0].Kind != source.Symbol {
			return nil, p.errorf(open, "a provider block needs the provider name as a string or symbol")
		}
		if name := call.Args[0].Str; !slices.Contains(source.KnownProviders, name) && !slices.Contains(p.plugins, name) {
			// The decoder warns about the provider.
			block.Skipped = true
			return block, p.skipBlock()
		}
	}
	// The blocks of the other providers have always been read in full. Those of
	// libvirt were written for another plugin, often in the Vagrantfile of a box
	// for several providers, so what cannot be read counts only when libvirt is
	// used.
	lenient := joined == "vm.provider" && call.Args[0].Str == "libvirt"
	inner, err := p.block(sc, maxParams, lenient)
	if err != nil {
		return nil, err
	}
	block.Unread = inner.unread
	block.Body = inner.nodes[0]
	if len(inner.params) == 2 {
		block.Override, block.HasOverride = inner.nodes[1], true
	}
	return block, nil
}

// block reads "do |a, b| ... end" or "{ |a, b| ... }".
func (p *parser) block(sc *scope, maxParams int, lenient bool) (*scope, error) {
	open := p.next()
	term := "end"
	if open.is("{") {
		term = "}"
	}
	inner := &scope{lenient: lenient, depth: sc.depth + 1, outer: slices.Concat(sc.outer, sc.params)}
	if inner.depth > maxBlockDepth {
		return nil, p.errorf(open, "blocks are nested more than %d deep", maxBlockDepth)
	}
	switch {
	case p.peek().is("||"):
		p.next()
	case p.peek().is("|"):
		p.next()
		for {
			name := p.next()
			if name.kind != tIdent || keyword(name.text) || slices.Contains(inner.params, name.text) {
				return nil, p.errorf(name, "expected a block parameter name")
			}
			if p.isLoopVariable(name.text) {
				return nil, p.errorf(name, "%q is a loop variable; give the block parameter another name", name.text)
			}
			inner.params = append(inner.params, name.text)
			if len(inner.params) > maxParams {
				return nil, p.errorf(name, "this block takes at most %d parameter(s)", maxParams)
			}
			sep := p.next()
			if sep.is("|") {
				break
			}
			if !sep.is(",") {
				return nil, p.errorf(sep, "expected %q or %q after a block parameter", ",", "|")
			}
		}
	}
	return inner, p.statements(inner, term)
}

// vagrantCall reads Vagrant.configure, Vagrant.require_version and
// Vagrant.require_plugin.
func (p *parser) vagrantCall(sc *scope) error {
	start := p.next()
	if p.peek().is("::") && p.peekAt(1).word("Config") {
		return p.errorf(start, `version 1 configuration (Vagrant::Config.run) is not supported; use Vagrant.configure("2")`)
	}
	if p.peek().is("::") {
		return p.errorf(start, "constant Vagrant::%s is not supported", p.peekAt(1).text)
	}
	if !p.peek().is(".") {
		return p.rejectTrailing(p.peek())
	}
	p.next()
	p.skipNewlines()
	name := p.next()
	call := source.Call{Pos: p.pos(start)}
	switch name.text {
	case "configure":
		return p.configure(sc, start)
	case "require_version", "require_plugin":
		if _, err := p.arguments(&call); err != nil {
			return err
		}
	default:
		return p.errorf(name, "method call Vagrant.%s is not supported: only configure, require_version and require_plugin are", name.text)
	}
	var values []string
	for _, a := range call.Args {
		if a.Kind != source.String {
			return source.Errorf(a.Pos, "Vagrant.%s takes strings", name.text)
		}
		values = append(values, a.Str)
	}
	if len(values) == 0 || len(call.Kwargs) > 0 {
		return p.errorf(name, "Vagrant.%s takes one or more strings", name.text)
	}
	if name.text == "require_plugin" {
		p.warnf(call.Pos, "Vagrant.require_plugin is ignored: vgo cannot load Vagrant plugins (%s)", strings.Join(values, ", "))
		return nil
	}
	p.file.Requirements = append(p.file.Requirements, source.Requirement{Constraints: values, Pos: call.Pos})
	return nil
}

func (p *parser) configure(sc *scope, start token) error {
	if sc.depth > 0 {
		return p.errorf(start, "Vagrant.configure inside another block is not supported")
	}
	var call source.Call
	if _, err := p.arguments(&call); err != nil {
		return err
	}
	if len(call.Args) != 1 || len(call.Kwargs) != 0 {
		return p.errorf(start, `Vagrant.configure takes one argument, the version "2"`)
	}
	switch v := call.Args[0]; {
	case v.Kind == source.String && v.Str == "2", v.Kind == source.Int && v.Int == 2:
	case v.Kind == source.String && v.Str == "1", v.Kind == source.Int && v.Int == 1:
		return source.Errorf(v.Pos, `version 1 configuration is not supported; use Vagrant.configure("2")`)
	default:
		return source.Errorf(v.Pos, `unknown configuration version; only "2" is accepted`)
	}
	if open := p.peek(); !open.word("do") && !open.is("{") {
		return p.errorf(open, "expected a block: do |config| ... end")
	}
	inner, err := p.block(sc, 1, false)
	if err != nil {
		return err
	}
	p.file.Configs = append(p.file.Configs, inner.nodes[0])
	return nil
}

// startsArgument reports whether t begins the first argument of a call written
// without parentheses.
func (p *parser) startsArgument(t token) bool {
	switch t.kind {
	case tString, tInt, tFloat, tSymbol, tGVar, tIVar, tLabel, tBad:
		return true
	case tIdent:
		return !slices.Contains([]string{"do", "end", "if", "unless", "while", "until", "and", "or", "rescue", "then"}, t.text)
	case tPunct:
		after := p.peekAt(1)
		switch t.text {
		case "[", "(", "->", "!":
			return t.space
		case "-", "*", "**", "&":
			return t.space && !after.space
		case "::":
			return t.space
		}
	}
	return false
}

// arguments reads the arguments of a call, if any, and reports whether they
// were in parentheses.
func (p *parser) arguments(call *source.Call) (parens bool, err error) {
	if t := p.peek(); t.is("(") && !t.space {
		parens = true
		p.next()
		p.skipNewlines()
		if p.peek().is(")") {
			p.next()
			return true, nil
		}
	} else if !p.startsArgument(t) {
		return false, nil
	}
	seen := map[string]int{}
	for {
		if err := p.argument(call, seen); err != nil {
			return parens, err
		}
		if parens {
			p.skipNewlines()
		}
		if !p.peek().is(",") {
			break
		}
		p.next()
		p.skipNewlines()
		if parens && p.peek().is(")") {
			break
		}
	}
	if parens {
		if t := p.next(); !t.is(")") {
			return parens, p.errorf(t, "expected %q or %q in the arguments", ",", ")")
		}
	}
	return parens, nil
}

// argument reads one positional or keyword argument. seen maps keyword names to
// their index.
func (p *parser) argument(call *source.Call, seen map[string]int) error {
	t := p.peek()
	switch {
	case t.kind == tLabel:
		p.next()
		p.skipNewlines()
		value, err := p.value(0)
		if err != nil {
			return err
		}
		p.addEntry(&call.Kwargs, seen, source.Entry{Key: t.text, Value: value, Pos: p.pos(t)})
		return nil
	case t.is("*"), t.is("**"):
		return p.errorf(t, "splat arguments (%s) are not supported", t.text)
	case t.is("&"):
		return p.errorf(t, "block arguments (&) are not supported")
	}
	value, err := p.value(0)
	if err != nil {
		return err
	}
	if p.peek().is("=>") {
		if value.Kind != source.String && value.Kind != source.Symbol {
			return p.errorf(t, "a keyword must be a string or symbol")
		}
		p.next()
		p.skipNewlines()
		v, err := p.value(0)
		if err != nil {
			return err
		}
		p.addEntry(&call.Kwargs, seen, source.Entry{Key: value.Str, Value: v, Pos: value.Pos})
		return nil
	}
	if len(call.Kwargs) > 0 {
		return p.errorf(t, "a positional argument cannot follow keyword arguments")
	}
	call.Args = append(call.Args, value)
	return nil
}
