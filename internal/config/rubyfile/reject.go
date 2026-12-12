// SPDX-License-Identifier: MIT

package rubyfile

import (
	"slices"
)

// constructs names the Ruby words that the subset does not have.
var constructs = map[string]string{
	"if": "conditional (if)", "unless": "conditional (unless)", "case": "conditional (case)",
	"else": "conditional (else)", "elsif": "conditional (elsif)", "when": "conditional (when)", "then": "conditional (then)",
	"while": "loop (while)", "until": "loop (until)", "for": "loop (for)", "loop": "loop (loop)",
	"def": "method definition (def)", "class": "class definition", "module": "module definition",
	"begin": "exception handling (begin)", "rescue": "exception handling (rescue)", "ensure": "exception handling (ensure)",
	"require": "loading Ruby code (require)", "require_relative": "loading Ruby code (require_relative)",
	"load": "loading Ruby code (load)",
	"ENV":  "reading environment variables (ENV)", "File": "file access (File)", "Dir": "file access (Dir)",
	"IO": "file access (IO)", "__FILE__": "__FILE__", "__dir__": "__dir__",
	"proc": "Ruby code (proc)", "lambda": "Ruby code (lambda)",
	"and": "operator \"and\"", "or": "operator \"or\"", "not": "operator \"not\"",
	"return": "return", "next": "next", "break": "break", "yield": "yield", "raise": "raise",
	"self": "self", "defined?": "defined?",
}

func keyword(s string) bool {
	if s == "do" || s == "end" || s == "true" || s == "false" || s == "nil" {
		return true
	}
	_, ok := constructs[s]
	return ok
}

func loopMethod(name string) bool {
	return slices.Contains([]string{
		"each", "each_with_index", "each_with_object", "each_pair", "each_key", "each_value",
		"each_slice", "times", "upto", "downto", "step", "map", "flat_map", "collect", "cycle",
	}, name)
}

// loopOnLine returns the loop method called in the rest of the line, if any.
func (p *parser) loopOnLine() (token, bool) {
	for i := p.i; i+1 < len(p.toks); i++ {
		t := p.toks[i]
		if t.kind == tNewline || t.word("do") {
			break
		}
		if t.is(".") && loopMethod(p.toks[i+1].text) {
			return p.toks[i+1], true
		}
	}
	return token{}, false
}

// rejectStatement reports a statement that the subset does not have.
func (p *parser) rejectStatement(sc *scope, t token) error {
	if name, ok := p.loopOnLine(); ok {
		return p.errorf(name, "loop (.%s) is not supported: write each item out", name.text)
	}
	after := p.peekAt(1)
	if t.kind == tIdent && !keyword(t.text) {
		switch {
		case after.is("="), after.is("||="), after.is(","):
			return p.errorf(t, "local variable assignment (%s = ...) is not supported; write the value where it is used or use $%s", t.text, t.text)
		case after.is(".") && !constant(t.text) && len(sc.params) > 0:
			return p.errorf(t, "%q is not a variable here; %s", t.text, usable(sc))
		}
	}
	return p.reject(t)
}

// reject reports the construct that starts at t.
func (p *parser) reject(t token) error {
	if t.bad != "" {
		return p.errorf(t, "%s is not supported", t.bad)
	}
	switch t.kind {
	case tEOF:
		return p.errorf(t, "unexpected end of file")
	case tNewline:
		return p.errorf(t, "unexpected end of line: expected a value")
	case tIVar:
		return p.errorf(t, "instance variable %s is not supported", t.text)
	case tGVar:
		return p.errorf(t, "global variable %s is not supported here", t.text)
	case tString, tSymbol, tInt, tFloat, tLabel:
		return p.errorf(t, "unexpected literal %q: expected a setting or a configuration call", t.text)
	case tPunct:
		switch t.text {
		case "->":
			return p.errorf(t, "Ruby code (->) is not supported")
		case "(", "[", "{":
			return p.errorf(t, "expression starting with %q is not supported", t.text)
		}
		return p.errorf(t, "operator %q is not supported here", t.text)
	case tBad, tIdent:
	}
	if name, ok := constructs[t.text]; ok {
		return p.errorf(t, "%s is not supported: a Vagrantfile is read, never run", name)
	}
	if t.text == "end" {
		return p.errorf(t, "unexpected \"end\"")
	}
	after := p.peekAt(1)
	member := p.peekAt(2).text
	switch {
	case constant(t.text) && (after.is(".") || after.is("::")):
		return p.errorf(t, "constant and method call %s%s%s is not supported", t.text, after.text, member)
	case constant(t.text):
		return p.errorf(t, "constant %s is not supported: only constants assigned a literal earlier in the file can be used", t.text)
	}
	return p.errorf(t, "method call or local variable %q is not supported: only literals and configuration calls are", t.text)
}

// rejectTrailing reports what follows a complete statement.
func (p *parser) rejectTrailing(t token) error {
	switch {
	case t.word("if"), t.word("unless"):
		return p.errorf(t, "conditional (modifier %s) is not supported", t.text)
	case t.word("while"), t.word("until"):
		return p.errorf(t, "loop (modifier %s) is not supported", t.text)
	case t.word("do"), t.is("{"):
		return p.errorf(t, "a block is not supported here")
	case t.is("["):
		return p.errorf(t, "index access [...] is not supported")
	case t.is("="):
		return p.errorf(t, "this assignment is not supported")
	case t.kind == tPunct:
		return p.errorf(t, "operator %q is not supported", t.text)
	case t.kind == tIdent && constructs[t.text] != "":
		return p.errorf(t, "%s is not supported", constructs[t.text])
	case t.kind == tNewline || t.kind == tEOF:
		return p.errorf(t, "incomplete statement")
	}
	return p.errorf(t, "expected the end of the line, found %q", t.text)
}

// rejectBare reports "a.b" with no argument, value or block.
func (p *parser) rejectBare(name token) error {
	t := p.peek()
	ends := t.kind == tNewline || t.kind == tEOF || t.word("end") || t.is("}")
	if !ends {
		return p.rejectTrailing(t)
	}
	return p.errorf(name, "%q does nothing: assign it a value or call it with arguments", name.text)
}
