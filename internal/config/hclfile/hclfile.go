// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

// Package hclfile reads a Vagrantfile.hcl into the neutral form of package
// source. It does not judge key names: what it does not know is passed on for
// the decoder to reject. Nothing in a file is evaluated beyond literal values.
//
// An attribute becomes a setting and a block without labels extends the path. A
// block with labels becomes a call. These blocks have the shape of the Vagrant
// call they stand for:
//
//	vm { network "TYPE" {} }
//	vm { synced_folder "HOST" { target = "GUEST" } }
//	vm { provider "NAME" { override {} } }
//	vm { provision "TYPE" {} }, vm { provision "TYPE" "NAME" {} }
//	vm { disk "TYPE" {} }, vm { cloud_init "TYPE" {} }
//	machine "NAME" {}
//	trigger { before "ACTION" ... {} }, trigger { after "ACTION" ... {} }
//	push "NAME" {}
//
// and, inside a provider block, customize {} and network_adapter "SLOT" {}.
package hclfile

import (
	"bytes"
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// Parse reads one HCL configuration file. The path is used in positions and src
// is its content. The error is source.Diagnostics.
func Parse(path string, src []byte, plugins ...string) (*source.File, error) {
	src = bytes.TrimPrefix(src, []byte("\xef\xbb\xbf"))
	if diags := guard(path, src); len(diags) > 0 {
		return nil, diags
	}
	parsed, hclDiags := hclsyntax.ParseConfig(src, path, hcl.InitialPos)
	if hclDiags.HasErrors() {
		return nil, convert(path, hclDiags)
	}
	var body *hclsyntax.Body
	if parsed != nil {
		body, _ = parsed.Body.(*hclsyntax.Body)
	}
	if body == nil {
		return nil, source.Errorf(source.Pos{File: path}, "the file is not HCL native syntax")
	}

	r := &reader{path: path, plugins: plugins, file: &source.File{Path: path, Warnings: convert(path, hclDiags)}}
	nodes := r.nodes(body, scope{kind: rootScope})
	if len(r.errs) > 0 {
		return nil, append(r.errs, r.file.Warnings...)
	}
	r.file.Configs = [][]source.Node{nodes}
	return r.file, nil
}

// Limits on what the recursive HCL parser is given, far above what a real file
// needs. Without them a crafted file overflows the stack.
const (
	maxDepth    = 64   // open brackets, or unary operators in a row
	maxBranches = 1000 // conditionals, template directives and splats in all
)

// guard rejects input that would make the parser recurse too deeply.
func guard(path string, src []byte) source.Diagnostics {
	// The parser reports what the lexer finds wrong.
	tokens, _ := hclsyntax.LexConfig(src, path, hcl.InitialPos)
	var open []hclsyntax.TokenType // the closers that are awaited
	unary, branches := 0, 0
	for _, t := range tokens {
		switch t.Type {
		case hclsyntax.TokenOBrace:
			open = append(open, hclsyntax.TokenCBrace)
		case hclsyntax.TokenOBrack:
			open = append(open, hclsyntax.TokenCBrack)
		case hclsyntax.TokenOParen:
			open = append(open, hclsyntax.TokenCParen)
		case hclsyntax.TokenTemplateInterp, hclsyntax.TokenTemplateControl:
			open = append(open, hclsyntax.TokenTemplateSeqEnd)
		case hclsyntax.TokenCBrace, hclsyntax.TokenCBrack, hclsyntax.TokenCParen, hclsyntax.TokenTemplateSeqEnd:
			if n := len(open); n > 0 && open[n-1] == t.Type {
				open = open[:n-1]
			}
		}
		switch t.Type {
		case hclsyntax.TokenQuestion, hclsyntax.TokenTemplateControl, hclsyntax.TokenStar:
			branches++
		}
		switch t.Type {
		case hclsyntax.TokenMinus, hclsyntax.TokenBang:
			unary++
		case hclsyntax.TokenComment, hclsyntax.TokenNewline:
		default:
			unary = 0
		}
		if len(open) > maxDepth || unary > maxDepth || branches > maxBranches {
			pos := source.Pos{File: path, Line: t.Range.Start.Line, Column: t.Range.Start.Column}
			return source.Errorf(pos, "the file is too deeply nested or has too many operators; "+
				"at most %d levels of brackets are accepted, and only literal values", maxDepth)
		}
	}
	return nil
}

// convert turns the diagnostics of the HCL library into ours.
func convert(path string, in hcl.Diagnostics) source.Diagnostics {
	var out source.Diagnostics
	for _, d := range in {
		x := source.Diagnostic{Severity: source.Error, Pos: source.Pos{File: path}, Message: d.Summary}
		if d.Severity == hcl.DiagWarning {
			x.Severity = source.Warning
		}
		if d.Subject != nil {
			x.Pos.Line, x.Pos.Column = d.Subject.Start.Line, d.Subject.Start.Column
		}
		if d.Detail != "" {
			x.Message += ": " + strings.Join(strings.Fields(d.Detail), " ")
		}
		out = append(out, x)
	}
	return out
}

type scopeKind int

const (
	rootScope     scopeKind = iota // the top of the file
	configScope                    // the configuration of a machine or an override
	providerScope                  // the settings of a provider
	plainScope                     // the body of any other call
)

// scope says what the body being read configures. The prefix is the path of the
// unlabelled blocks around it.
type scope struct {
	kind   scopeKind
	prefix []string
}

// config reports whether the body holds Vagrant's configuration namespaces.
func (s scope) config() bool { return s.kind == rootScope || s.kind == configScope }

func (s scope) path(name string) []string { return append(slices.Clone(s.prefix), name) }

type reader struct {
	path    string
	plugins []string // the providers of plugins
	file    *source.File
	errs    source.Diagnostics
}

func (r *reader) pos(rng hcl.Range) source.Pos {
	return source.Pos{File: r.path, Line: rng.Start.Line, Column: rng.Start.Column}
}

func (r *reader) errorf(rng hcl.Range, format string, args ...any) {
	r.errs = append(r.errs, source.Errorf(r.pos(rng), format, args...)...)
}

// item is an attribute or a block.
type item struct {
	attr  *hclsyntax.Attribute
	block *hclsyntax.Block
}

func (i item) start() int {
	if i.attr != nil {
		return i.attr.SrcRange.Start.Byte
	}
	return i.block.TypeRange.Start.Byte
}

// items returns the content of a body in file order.
func items(body *hclsyntax.Body) []item {
	out := make([]item, 0, len(body.Attributes)+len(body.Blocks))
	for _, a := range body.Attributes {
		out = append(out, item{attr: a})
	}
	for _, b := range body.Blocks {
		out = append(out, item{block: b})
	}
	slices.SortFunc(out, func(a, b item) int { return cmp.Compare(a.start(), b.start()) })
	return out
}

func (r *reader) nodes(body *hclsyntax.Body, sc scope) []source.Node {
	var out []source.Node
	for _, it := range items(body) {
		out = append(out, r.node(it, sc)...)
	}
	return out
}

func (r *reader) node(it item, sc scope) []source.Node {
	if it.block != nil {
		return r.block(it.block, sc)
	}
	a := it.attr
	if sc.config() && a.Name == "required_version" && slices.Equal(sc.prefix, []string{"vagrant"}) {
		r.requirement(a, sc)
		return nil
	}
	return []source.Node{source.Setting{Path: sc.path(a.Name), Value: r.value(a.Expr), Pos: r.pos(a.NameRange)}}
}

func (r *reader) requirement(a *hclsyntax.Attribute, sc scope) {
	if sc.kind != rootScope {
		r.errorf(a.NameRange, "required_version is only accepted in the vagrant block at the top of the file")
		return
	}
	v := r.value(a.Expr)
	list := []source.Value{v}
	if v.Kind == source.List {
		list = v.List
	}
	req := source.Requirement{Pos: r.pos(a.NameRange)}
	for _, x := range list {
		if x.Kind != source.String {
			req.Constraints = nil
			break
		}
		for c := range strings.SplitSeq(x.Str, ",") {
			req.Constraints = append(req.Constraints, strings.TrimSpace(c))
		}
	}
	if len(req.Constraints) == 0 {
		r.errorf(a.Expr.Range(), `required_version must be a string such as ">= 2.4, < 3" or a list of such strings`)
		return
	}
	r.file.Requirements = append(r.file.Requirements, req)
}

// block reads a block, giving the ones that stand for a Vagrant call its shape.
func (r *reader) block(b *hclsyntax.Block, sc scope) []source.Node {
	path := sc.path(b.Type)
	key := strings.Join(path, ".")
	var call source.Call
	var ok bool
	switch {
	case sc.config() && (key == "vm.network" || key == "vm.disk"):
		example := `network "forwarded_port"`
		if key == "vm.disk" {
			example = `disk "disk"`
		}
		if ok = r.labels(b, 1, 1, example); ok {
			call = r.call(b, path, r.labelValues(b))
		}
	case sc.config() && key == "vm.cloud_init":
		if ok = r.labels(b, 0, 1, `cloud_init "user_data"`); ok {
			call = r.call(b, path, r.labelValues(b))
		}
	case sc.config() && key == "vm.synced_folder":
		if ok = r.labels(b, 1, 1, `synced_folder "."`); ok {
			call = r.syncedFolder(b, path)
		}
	case sc.config() && key == "vm.provider":
		if ok = r.labels(b, 1, 1, `provider "virtualbox"`); ok {
			call = r.provider(b, path)
		}
	case sc.config() && key == "vm.provision":
		if ok = r.labels(b, 1, 2, `provision "shell" or provision "shell" "name"`); ok {
			call = r.provision(b, path)
		}
	case sc.config() && key == "machine":
		if ok = r.labels(b, 1, 1, `machine "db"`); ok {
			call = r.machine(b)
		}
	case sc.config() && key == "trigger" && len(b.Labels) > 0:
		r.labels(b, 0, 0, `trigger { before "up" { ... } }`)
	case sc.config() && (key == "trigger.before" || key == "trigger.after"):
		if ok = r.labels(b, 1, math.MaxInt, b.Type+` "up"`); ok {
			call = r.trigger(b, path)
		}
	case sc.config() && (key == "push.define" || key == "push" && len(b.Labels) > 0):
		if ok = r.labels(b, 1, 1, b.Type+` "staging"`); ok {
			call = r.push(b)
		}
	case sc.kind == providerScope && key == "customize":
		if r.labels(b, 0, 0, "customize { command = [...] }") {
			call, ok = r.customize(b, path)
		}
	case sc.kind == providerScope && key == "network_adapter":
		if r.labels(b, 1, 1, `network_adapter "2"`) {
			call, ok = r.networkAdapter(b, path)
		}
	case len(b.Labels) == 0:
		return r.namespace(b, scope{kind: sc.kind, prefix: path})
	default:
		ok = true
		call = r.call(b, path, r.labelValues(b))
	}
	if !ok {
		return nil
	}
	return []source.Node{call}
}

// namespace reads a block without labels, which only extends the path.
func (r *reader) namespace(b *hclsyntax.Block, sc scope) []source.Node {
	if len(b.Body.Attributes) == 0 && len(b.Body.Blocks) == 0 {
		r.file.Warnings = append(r.file.Warnings, source.Diagnostic{
			Severity: source.Warning,
			Pos:      r.pos(b.TypeRange),
			Message:  fmt.Sprintf("the empty block %q has no effect", strings.Join(sc.prefix, ".")),
		})
	}
	return r.nodes(b.Body, sc)
}

// labels reports whether the block has between lo and hi labels.
func (r *reader) labels(b *hclsyntax.Block, lo, hi int, example string) bool {
	n := len(b.Labels)
	if n >= lo && n <= hi {
		return true
	}
	var want string
	switch {
	case hi == 0:
		want = "no labels"
	case lo == hi:
		want = strconv.Itoa(lo) + " label"
	case hi == math.MaxInt:
		want = "at least " + strconv.Itoa(lo) + " label"
	default:
		want = fmt.Sprintf("%d to %d labels", lo, hi)
	}
	r.errorf(b.TypeRange, "block %q takes %s, found %d; write %s", b.Type, want, n, example)
	return false
}

func (r *reader) labelValues(b *hclsyntax.Block) []source.Value {
	out := make([]source.Value, 0, len(b.Labels))
	for i, l := range b.Labels {
		out = append(out, source.Value{Kind: source.String, Str: l, Pos: r.pos(b.LabelRanges[i])})
	}
	return out
}

func (r *reader) entry(a *hclsyntax.Attribute) source.Entry {
	return source.Entry{Key: a.Name, Value: r.value(a.Expr), Pos: r.pos(a.NameRange)}
}

// kwargs reads the attributes of a body in file order, except the named ones.
func (r *reader) kwargs(body *hclsyntax.Body, except ...string) []source.Entry {
	var out []source.Entry
	for _, it := range items(body) {
		if it.attr != nil && !slices.Contains(except, it.attr.Name) {
			out = append(out, r.entry(it.attr))
		}
	}
	return out
}

// inner reads the blocks inside a call, or returns nil when there are none.
func (r *reader) inner(b *hclsyntax.Block) *source.Block {
	if len(b.Body.Blocks) == 0 {
		return nil
	}
	out := &source.Block{Pos: r.pos(b.OpenBraceRange)}
	for _, child := range b.Body.Blocks {
		out.Body = append(out.Body, r.block(child, scope{kind: plainScope})...)
	}
	return out
}

// call is the general shape: labels are arguments, attributes keyword
// arguments, and nested blocks the body.
func (r *reader) call(b *hclsyntax.Block, path []string, args []source.Value) source.Call {
	return source.Call{
		Path:   path,
		Args:   args,
		Kwargs: r.kwargs(b.Body),
		Block:  r.inner(b),
		Pos:    r.pos(b.TypeRange),
	}
}

func (r *reader) syncedFolder(b *hclsyntax.Block, path []string) source.Call {
	c := source.Call{Path: path, Args: r.labelValues(b), Pos: r.pos(b.TypeRange)}
	if target, ok := b.Body.Attributes["target"]; ok {
		c.Args = append(c.Args, r.value(target.Expr))
	}
	c.Kwargs = r.kwargs(b.Body, "target")
	c.Block = r.inner(b)
	return c
}

func (r *reader) provision(b *hclsyntax.Block, path []string) source.Call {
	labels := r.labelValues(b)
	if len(labels) == 1 {
		return r.call(b, path, labels)
	}
	// provision "TYPE" "NAME" is Vagrant's provision "NAME", type: "TYPE".
	c := r.call(b, path, labels[1:])
	if a, ok := b.Body.Attributes["type"]; ok {
		r.errorf(a.NameRange, "the type is already given by the first label %q; remove this attribute", b.Labels[0])
	}
	c.Kwargs = append([]source.Entry{{Key: "type", Value: labels[0], Pos: labels[0].Pos}}, c.Kwargs...)
	return c
}

func (r *reader) provider(b *hclsyntax.Block, path []string) source.Call {
	blk := &source.Block{Pos: r.pos(b.OpenBraceRange)}
	c := source.Call{Path: path, Args: r.labelValues(b), Block: blk, Pos: r.pos(b.TypeRange)}
	if name := b.Labels[0]; !slices.Contains(source.KnownProviders, name) && !slices.Contains(r.plugins, name) {
		blk.Skipped = true
		return c
	}
	for _, it := range items(b.Body) {
		if it.block == nil || it.block.Type != "override" {
			blk.Body = append(blk.Body, r.node(it, scope{kind: providerScope})...)
			continue
		}
		if !r.labels(it.block, 0, 0, "override { ... }") {
			continue
		}
		if blk.HasOverride {
			r.errorf(it.block.TypeRange, "a provider block accepts one override block; merge them into one")
			continue
		}
		blk.HasOverride = true
		blk.Override = r.nodes(it.block.Body, scope{kind: configScope})
	}
	return c
}

// machine reads machine "NAME", which is Vagrant's config.vm.define. Its
// attributes are the options of define and its blocks configure the machine.
func (r *reader) machine(b *hclsyntax.Block) source.Call {
	c := source.Call{
		Path:   []string{"vm", "define"},
		Args:   r.labelValues(b),
		Kwargs: r.kwargs(b.Body),
		Block:  &source.Block{Pos: r.pos(b.OpenBraceRange)},
		Pos:    r.pos(b.TypeRange),
	}
	for _, child := range b.Body.Blocks {
		c.Block.Body = append(c.Block.Body, r.block(child, scope{kind: configScope})...)
	}
	return c
}

// trigger reads before "ACTION" and after "ACTION". A run or run_remote block
// is the same as the attribute holding an object.
func (r *reader) trigger(b *hclsyntax.Block, path []string) source.Call {
	c := source.Call{Path: path, Args: r.labelValues(b), Pos: r.pos(b.TypeRange)}
	seen := map[string]bool{}
	for _, it := range items(b.Body) {
		var e source.Entry
		switch {
		case it.attr != nil:
			e = r.entry(it.attr)
		case it.block.Type == "run" || it.block.Type == "run_remote":
			if !r.labels(it.block, 0, 0, it.block.Type+" { ... }") {
				continue
			}
			at := r.pos(it.block.TypeRange)
			e = source.Entry{Key: it.block.Type, Value: r.object(it.block), Pos: at}
		default:
			if c.Block == nil {
				c.Block = &source.Block{Pos: r.pos(b.OpenBraceRange)}
			}
			c.Block.Body = append(c.Block.Body, r.block(it.block, scope{kind: plainScope})...)
			continue
		}
		if seen[e.Key] {
			r.errs = append(r.errs, source.Errorf(e.Pos, "%q is set twice; give it once", e.Key)...)
			continue
		}
		seen[e.Key] = true
		c.Kwargs = append(c.Kwargs, e)
	}
	return c
}

// object reads a block without labels as an object value.
func (r *reader) object(b *hclsyntax.Block) source.Value {
	v := source.Value{Kind: source.Map, Pos: r.pos(b.TypeRange)}
	seen := map[string]bool{}
	for _, it := range items(b.Body) {
		var e source.Entry
		if it.attr != nil {
			e = r.entry(it.attr)
		} else {
			if !r.labels(it.block, 0, 0, it.block.Type+" { ... }") {
				continue
			}
			e = source.Entry{Key: it.block.Type, Value: r.object(it.block), Pos: r.pos(it.block.TypeRange)}
		}
		if seen[e.Key] {
			r.errs = append(r.errs, source.Errorf(e.Pos, "%q is set twice; give it once", e.Key)...)
			continue
		}
		seen[e.Key] = true
		v.Map = append(v.Map, e)
	}
	return v
}

// push reads push "NAME", which is Vagrant's config.push.define.
func (r *reader) push(b *hclsyntax.Block) source.Call {
	blk := &source.Block{Pos: r.pos(b.OpenBraceRange)}
	c := source.Call{Path: []string{"push", "define"}, Args: r.labelValues(b), Block: blk, Pos: r.pos(b.TypeRange)}
	for _, it := range items(b.Body) {
		if it.attr != nil && it.attr.Name == "strategy" {
			c.Kwargs = append(c.Kwargs, r.entry(it.attr))
			continue
		}
		blk.Body = append(blk.Body, r.node(it, scope{kind: plainScope})...)
	}
	return c
}

// customize reads customize { event = "..." command = [...] }. HCL has no
// symbols, so the string ":id" in the command stands for Vagrant's :id.
func (r *reader) customize(b *hclsyntax.Block, path []string) (source.Call, bool) {
	command, ok := b.Body.Attributes["command"]
	if !ok {
		r.errorf(b.TypeRange, `customize needs a command, such as command = ["modifyvm", ":id", "--memory", "512"]`)
		return source.Call{}, false
	}
	c := source.Call{Path: path, Pos: r.pos(b.TypeRange)}
	if event, ok := b.Body.Attributes["event"]; ok {
		c.Args = append(c.Args, r.value(event.Expr))
	}
	cmd := r.value(command.Expr)
	for i, x := range cmd.List {
		if x.Kind == source.String && x.Str == ":id" {
			cmd.List[i] = source.Value{Kind: source.Symbol, Str: "id", Pos: x.Pos}
		}
	}
	c.Args = append(c.Args, cmd)
	c.Kwargs = r.kwargs(b.Body, "command", "event")
	c.Block = r.inner(b)
	return c, true
}

// networkAdapter reads network_adapter "SLOT", which is Vagrant's
// network_adapter(slot, type, options).
func (r *reader) networkAdapter(b *hclsyntax.Block, path []string) (source.Call, bool) {
	slot, err := strconv.ParseInt(b.Labels[0], 10, 64)
	if err != nil {
		r.errorf(b.LabelRanges[0], `the label of network_adapter is the slot number, such as "2", not %q`, b.Labels[0])
		return source.Call{}, false
	}
	kind, ok := b.Body.Attributes["type"]
	if !ok {
		r.errorf(b.TypeRange, `network_adapter needs a type, such as type = "nat"`)
		return source.Call{}, false
	}
	return source.Call{
		Path: path,
		Args: []source.Value{
			{Kind: source.Int, Int: slot, Pos: r.pos(b.LabelRanges[0])},
			r.value(kind.Expr),
		},
		Kwargs: r.kwargs(b.Body, "type"),
		Block:  r.inner(b),
		Pos:    r.pos(b.TypeRange),
	}, true
}
