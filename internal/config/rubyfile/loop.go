// SPDX-License-Identifier: MIT

package rubyfile

import (
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// The one loop of the subset is "[literal, ...].each do |name| ... end". Its
// body is read once for each item, so the work is bounded.
const (
	// maxLoopItems bounds the list of one loop.
	maxLoopItems = 100
	// maxLoopDepth bounds loops inside loops.
	maxLoopDepth = 3
	// maxLoopTokens bounds what all loops of a file read, counting a body once
	// for each item.
	maxLoopTokens = 1 << 18
)

const loopForm = `[...].each do |name| ... end`

// startsLoop reports whether the statement at the cursor is "[...].each".
func (p *parser) startsLoop() bool {
	if !p.peek().is("[") {
		return false
	}
	depth := 0
	for i := 0; ; i++ {
		switch t := p.peekAt(i); {
		case t.kind == tEOF:
			return false
		case t.is("["):
			depth++
		case t.is("]"):
			depth--
			if depth == 0 {
				return p.peekAt(i+1).is(".") && p.peekAt(i+2).word("each")
			}
		}
	}
}

// loop reads a loop over literal strings and symbols. Its body sets what the
// enclosing block would set, with the loop variable standing for the item.
func (p *parser) loop(sc *scope) error {
	open := p.peek()
	list, err := p.array(0)
	if err != nil {
		return err
	}
	p.next() // "."
	p.next() // "each"
	switch {
	case len(list.List) == 0:
		return p.errorf(open, "a loop over an empty list is not supported")
	case len(list.List) > maxLoopItems:
		return p.errorf(open, "a loop over more than %d items is not supported", maxLoopItems)
	case len(p.vars) >= maxLoopDepth:
		return p.errorf(open, "loops are nested more than %d deep", maxLoopDepth)
	case sc.depth >= maxBlockDepth:
		return p.errorf(open, "blocks are nested more than %d deep", maxBlockDepth)
	}
	for _, item := range list.List {
		if item.Kind != source.String && item.Kind != source.Symbol {
			return source.Errorf(item.Pos, "a loop can only go over strings and symbols")
		}
	}
	name, err := p.loopVariable(sc)
	if err != nil {
		return err
	}

	body, end := p.i, -1
	defer delete(p.vars, name)
	for _, item := range list.List {
		p.i = body
		p.vars[name] = item
		inner := &scope{params: sc.params, outer: sc.outer, depth: sc.depth + 1, nodes: sc.nodes}
		if err := p.statements(inner, "end"); err != nil {
			return err
		}
		sc.nodes = inner.nodes
		p.loopBudget -= p.i - body
		if p.loopBudget < 0 {
			return p.errorf(open, "loops read too much: write the items out or use fewer")
		}
		// A block of an unknown provider is skipped, not read, so a mixed
		// list could find another "end" for the loop.
		if end >= 0 && p.i != end {
			return p.errorf(open, "the body of this loop reads differently for different items")
		}
		end = p.i
	}
	return nil
}

// loopVariable reads "do |name|".
func (p *parser) loopVariable(sc *scope) (string, error) {
	if t := p.next(); !t.word("do") {
		return "", p.errorf(t, "loop (.each) is only supported as %s", loopForm)
	}
	if t := p.next(); !t.is("|") {
		return "", p.errorf(t, "a loop needs one variable: %s", loopForm)
	}
	name := p.next()
	if name.kind != tIdent || keyword(name.text) || constant(name.text) || strings.ContainsAny(name.text, "?!") {
		return "", p.errorf(name, "expected the name of the loop variable")
	}
	if p.isLoopVariable(name.text) || slices.Contains(sc.params, name.text) || slices.Contains(sc.outer, name.text) {
		return "", p.errorf(name, "%q is already a variable here; give the loop variable another name", name.text)
	}
	if t := p.next(); !t.is("|") {
		return "", p.errorf(t, "a loop takes one variable: %s", loopForm)
	}
	return name.text, nil
}

func (p *parser) isLoopVariable(name string) bool {
	_, ok := p.vars[name]
	return ok
}
