// SPDX-License-Identifier: MIT

package rubyfile

// skipBlock passes over a block without reading it: the cursor is on its "do"
// or "{" and ends after the matching "end" or "}". The body may be any Ruby, so
// only what opens and closes blocks is looked at.
func (p *parser) skipBlock() error { return p.skip("") }

// skipStatement passes over one statement of a block that ends with term: up to
// the end of its line, or of the last block it opened.
func (p *parser) skipStatement(term string) error { return p.skip(term) }

// skip is skipBlock without a term and skipStatement with one.
func (p *parser) skip(term string) error {
	open := p.peek()
	var braces []bool // one per open block: true for "{"
	loopDo := false   // the next "do" belongs to a while, until or for
	var prev token
	prev.kind = tNewline
	for {
		if at := p.peek(); term != "" && len(braces) == 0 &&
			(at.kind == tNewline || at.is(term) || at.word(term) && !prev.is(".")) {
			return nil
		}
		t := p.next()
		switch {
		case t.kind == tEOF:
			return p.errorf(open, "the block starting here has no matching end")
		case t.kind == tNewline:
			loopDo = false
		case t.is("{"):
			braces = append(braces, true)
		case t.is("}"):
			if len(braces) == 0 || !braces[len(braces)-1] {
				return p.errorf(t, "unexpected %q", "}")
			}
			braces = braces[:len(braces)-1]
		case t.kind != tIdent || prev.is(".") || prev.is("&.") || prev.is("::") || prev.word("def"):
		case t.text == "end":
			if len(braces) == 0 || braces[len(braces)-1] {
				return p.errorf(t, "unexpected \"end\"")
			}
			braces = braces[:len(braces)-1]
		case t.text == "do":
			if loopDo {
				loopDo = false
			} else {
				braces = append(braces, false)
			}
		case t.text == "case" || t.text == "begin" || t.text == "class" || t.text == "module":
			braces = append(braces, false)
		case t.text == "for":
			braces = append(braces, false)
			loopDo = true
		case (t.text == "if" || t.text == "unless") && startsExpression(prev):
			braces = append(braces, false)
		case (t.text == "while" || t.text == "until") && startsExpression(prev):
			braces = append(braces, false)
			loopDo = true
		case t.text == "def" && !p.endlessMethod():
			braces = append(braces, false)
		}
		if term == "" && len(braces) == 0 {
			return nil
		}
		prev = t
	}
}

// startsExpression reports whether a keyword after prev opens a block rather
// than modifying the statement before it.
func startsExpression(prev token) bool {
	switch prev.kind {
	case tNewline, tLabel:
		return true
	case tPunct:
		return !prev.is(")") && !prev.is("]") && !prev.is("}")
	case tIdent:
		return prev.text == "then" || prev.text == "else" || prev.text == "do" ||
			prev.text == "and" || prev.text == "or" || prev.text == "not"
	}
	return false
}

// endlessMethod reports whether the "def" just read has the form
// "def name(args) = expression", which has no "end".
func (p *parser) endlessMethod() bool {
	i := 1
	if p.peekAt(i).is(".") {
		i += 2
	}
	if p.peekAt(i).is("(") {
		// Parameters are looked for on one line, which keeps this linear.
		for depth := 0; p.peekAt(i).kind != tEOF && p.peekAt(i).kind != tNewline; i++ {
			if p.peekAt(i).is("(") {
				depth++
			} else if p.peekAt(i).is(")") {
				depth--
				if depth == 0 {
					i++
					break
				}
			}
		}
		return p.peekAt(i).is("=")
	}
	// Without parentheses, "def x = 1" has a space and "def x=(v)" has none.
	return p.peekAt(i).is("=") && p.peekAt(i).space
}
