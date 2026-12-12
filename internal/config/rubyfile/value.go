// SPDX-License-Identifier: MIT

package rubyfile

import (
	"math"
	"strconv"

	"github.com/NoobforAl/vgo/internal/config/source"
)

const (
	// maxValueDepth bounds arrays and hashes inside each other.
	maxValueDepth = 64
	// maxExpansion bounds what references to globals and constants may copy in
	// total, so that names made of other names cannot grow without limit.
	maxExpansion = 8 << 20
)

// global is a top-level "$name = <literal>" or "NAME = <literal>". Only the
// names of globals start with "$".
type global struct {
	value source.Value
	used  bool
}

// constant reports whether a name is that of a constant.
func constant(name string) bool { return name != "" && name[0] >= 'A' && name[0] <= 'Z' }

// assign reads the assignment of a global or a constant.
func (p *parser) assign(sc *scope) error {
	name := p.next()
	isGlobal := name.kind == tGVar
	if !p.peek().is("=") {
		return p.errorf(name, "statement starting with %s is not supported: a global can only be assigned a literal, as in %s = \"x\"", name.text, name.text)
	}
	if sc.depth > 0 {
		return p.errorf(name, "assigning %s inside a block is not supported; assign it at the top of the file", name.text)
	}
	if isGlobal && (len(name.text) < 2 || !isNameStart(name.text[1])) {
		return p.errorf(name, "assigning the special variable %s is not supported", name.text)
	}
	if !isGlobal && (keyword(name.text) || name.text == "Gem") {
		return p.errorf(name, "assigning the Ruby constant %s is not supported", name.text)
	}
	p.next()
	p.skipNewlines()
	value, err := p.value(0)
	if err != nil {
		return err
	}
	switch g := p.globals[name.text]; {
	case g != nil && !isGlobal:
		return p.errorf(name, "reassigning the constant %s is not supported", name.text)
	case g != nil && g.used:
		return p.errorf(name, "reassigning %s after it was used is not supported", name.text)
	}
	p.globals[name.text] = &global{value: value}
	return nil
}

// reference returns a copy of the value of a global or constant, placed at t.
func (p *parser) reference(t token, depth int) (source.Value, error) {
	g := p.globals[t.text]
	if g == nil {
		return source.Value{}, p.errorf(t, "%s is not defined: assign it a literal at the top of the file, before it is used", t.text)
	}
	g.used = true
	value, err := p.clone(t, g.value, depth)
	value.Pos = p.pos(t)
	return value, err
}

func (p *parser) clone(t token, v source.Value, depth int) (source.Value, error) {
	p.budget -= 16 + len(v.Str)
	if p.budget < 0 {
		return v, p.errorf(t, "the values taken from globals and constants are too large")
	}
	if depth > maxValueDepth {
		return v, p.errorf(t, "values are nested more than %d deep", maxValueDepth)
	}
	if v.List != nil {
		list := make([]source.Value, len(v.List))
		for i, x := range v.List {
			c, err := p.clone(t, x, depth+1)
			if err != nil {
				return v, err
			}
			list[i] = c
		}
		v.List = list
	}
	if v.Map != nil {
		entries := make([]source.Entry, len(v.Map))
		for i, e := range v.Map {
			c, err := p.clone(t, e.Value, depth+1)
			if err != nil {
				return v, err
			}
			p.budget -= len(e.Key)
			e.Value = c
			entries[i] = e
		}
		v.Map = entries
	}
	return v, nil
}

// value reads a literal and refuses anything that would compute with it.
func (p *parser) value(depth int) (source.Value, error) {
	lo, err := p.primary(depth)
	if err != nil {
		return lo, err
	}
	t := p.peek()
	if !t.is("..") && !t.is("...") {
		return lo, p.afterValue()
	}
	p.next()
	if next := p.peek(); next.kind == tNewline || next.kind == tEOF || next.is(")") || next.is("]") {
		return lo, p.errorf(t, "endless ranges are not supported; give both ends")
	}
	hi, err := p.primary(depth)
	if err != nil {
		return lo, err
	}
	if lo.Kind != source.Int || hi.Kind != source.Int {
		return lo, p.errorf(t, "a range needs two integers")
	}
	end := hi.Int
	if t.text == "..." {
		if end == math.MinInt64 {
			return lo, p.errorf(t, "the range end is out of range")
		}
		end--
	}
	return source.Value{Kind: source.Range, Lo: lo.Int, Hi: end, Pos: lo.Pos}, p.afterValue()
}

// afterValue rejects what would turn the literal just read into an expression.
func (p *parser) afterValue() error {
	t := p.peek()
	switch {
	case t.kind == tString || t.kind == tInt && !t.space:
		return p.errorf(t, "two values without %q between them (adjacent string literals are not supported)", ",")
	case t.is("."), t.is("&."), t.is("::"):
		name := p.peekAt(1)
		if loopMethod(name.text) {
			return p.errorf(t, "loop (.%s) is not supported: write each item out", name.text)
		}
		return p.errorf(t, "method call .%s on a value is not supported", name.text)
	case t.is("["):
		return p.errorf(t, "index access [...] is not supported")
	case t.is("?"), t.kind == tBad && t.text == "?":
		return p.errorf(t, "conditional (?:) is not supported")
	case t.is("..") || t.is("..."):
		return p.errorf(t, "a range of ranges is not supported")
	case t.kind == tPunct && operator(t.text):
		return p.errorf(t, "operator %q is not supported: values must be literals", t.text)
	}
	return nil
}

func operator(s string) bool {
	switch s {
	case "(", ")", "[", "]", "{", "}", ",", "=>", "=", ":", "|", "->", "!", "~":
		return false
	}
	return true
}

func (p *parser) primary(depth int) (source.Value, error) {
	t := p.peek()
	v := source.Value{Pos: p.pos(t)}
	if depth >= maxValueDepth {
		return v, p.errorf(t, "values are nested more than %d deep", maxValueDepth)
	}
	if t.bad != "" {
		return v, p.reject(t)
	}
	switch {
	case t.kind == tString:
		v.Kind, v.Str = source.String, t.text
	case t.kind == tSymbol:
		v.Kind, v.Str = source.Symbol, t.text
	case t.kind == tInt, t.kind == tFloat:
		return p.number(t, "")
	case t.is("-") && !p.peekAt(1).space && (p.peekAt(1).kind == tInt || p.peekAt(1).kind == tFloat):
		p.next()
		n := p.peek()
		if n.bad != "" {
			return v, p.reject(n)
		}
		n.line, n.col = t.line, t.col
		return p.number(n, "-")
	case t.word("true"), t.word("false"):
		v.Kind, v.Bool = source.Bool, t.text == "true"
	case t.word("nil"):
		v.Kind = source.Null
	case t.kind == tIdent && p.isLoopVariable(t.text):
		v = p.vars[t.text]
		v.Pos = p.pos(t)
	case t.kind == tGVar, t.kind == tIdent && p.globals[t.text] != nil:
		p.next()
		return p.reference(t, depth)
	case t.is("["):
		return p.array(depth)
	case t.is("{"):
		return p.hash(depth)
	case t.is("("):
		p.next()
		p.skipNewlines()
		inner, err := p.value(depth + 1)
		if err != nil {
			return v, err
		}
		p.skipNewlines()
		if end := p.next(); !end.is(")") {
			return v, p.errorf(end, "expected %q", ")")
		}
		return inner, nil
	default:
		return v, p.reject(t)
	}
	p.next()
	return v, nil
}

// number reads the numeric token at the cursor, with sign in front.
func (p *parser) number(t token, sign string) (source.Value, error) {
	p.next()
	v := source.Value{Pos: p.pos(t)}
	var err error
	if t.kind == tFloat {
		v.Kind = source.Float
		v.Float, err = strconv.ParseFloat(sign+t.text, 64)
	} else {
		v.Kind = source.Int
		v.Int, err = strconv.ParseInt(sign+t.text, 0, 64)
	}
	if err != nil {
		return v, p.errorf(t, "invalid or too large number %s", sign+t.text)
	}
	return v, nil
}

func (p *parser) array(depth int) (source.Value, error) {
	open := p.next()
	v := source.Value{Kind: source.List, Pos: p.pos(open)}
	for {
		p.skipNewlines()
		if p.peek().is("]") {
			p.next()
			return v, nil
		}
		if t := p.peek(); t.is("*") {
			return v, p.errorf(t, "splat (*) in an array is not supported")
		}
		if t := p.peek(); t.kind == tLabel {
			return v, p.errorf(t, "write a hash inside an array with braces: [{%s: ...}]", t.text)
		}
		item, err := p.value(depth + 1)
		if err != nil {
			return v, err
		}
		v.List = append(v.List, item)
		p.skipNewlines()
		switch t := p.next(); {
		case t.is("]"):
			return v, nil
		case !t.is(","):
			return v, p.errorf(t, "expected %q or %q in an array", ",", "]")
		}
	}
}

func (p *parser) hash(depth int) (source.Value, error) {
	open := p.next()
	v := source.Value{Kind: source.Map, Pos: p.pos(open)}
	seen := map[string]int{}
	for {
		p.skipNewlines()
		t := p.peek()
		if t.is("}") {
			p.next()
			return v, nil
		}
		entry := source.Entry{Key: t.text, Pos: p.pos(t)}
		switch {
		case t.kind == tLabel:
			p.next()
		case t.is("**"):
			return v, p.errorf(t, "splat (**) in a hash is not supported")
		default:
			key, err := p.value(depth + 1)
			if err != nil {
				return v, err
			}
			if key.Kind != source.String && key.Kind != source.Symbol {
				return v, p.errorf(t, "a hash key must be a string or symbol")
			}
			if arrow := p.next(); !arrow.is("=>") {
				return v, p.errorf(arrow, "expected %q after a hash key", "=>")
			}
			entry.Key = key.Str
		}
		p.skipNewlines()
		value, err := p.value(depth + 1)
		if err != nil {
			return v, err
		}
		entry.Value = value
		p.addEntry(&v.Map, seen, entry)
		p.skipNewlines()
		switch t := p.next(); {
		case t.is("}"):
			return v, nil
		case !t.is(","):
			return v, p.errorf(t, "expected %q or %q in a hash", ",", "}")
		}
	}
}

// addEntry appends e. A repeated key replaces the value where the first one was.
func (p *parser) addEntry(entries *[]source.Entry, seen map[string]int, e source.Entry) {
	if i, ok := seen[e.Key]; ok {
		p.warnf(e.Pos, "key %q is repeated; the last value wins", e.Key)
		(*entries)[i].Value = e.Value
		return
	}
	seen[e.Key] = len(*entries)
	*entries = append(*entries, e)
}
