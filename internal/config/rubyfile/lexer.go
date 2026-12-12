// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package rubyfile

import (
	"strings"
	"unicode/utf8"

	"github.com/NoobforAl/vgo/internal/config/source"
)

type tokenKind int

const (
	tEOF     tokenKind = iota
	tNewline           // end of line or ";"
	tIdent             // names, keywords and constants
	tLabel             // "name:" before a value
	tString            // quoted string or heredoc, decoded
	tSymbol            // ":name"
	tInt
	tFloat
	tGVar  // "$name", including the "$"
	tIVar  // "@name" or "@@name"
	tPunct // operators and brackets
	tBad   // a literal outside the subset
)

type token struct {
	kind  tokenKind
	text  string // name, operator, decoded string or number as written
	bad   string // why the subset does not accept this token, or empty
	line  int
	col   int
	space bool // whitespace came before
}

func (t token) is(punct string) bool { return t.kind == tPunct && t.text == punct }

func (t token) word(name string) bool { return t.kind == tIdent && t.text == name }

// maxInterpolation bounds nested strings inside "#{...}".
const maxInterpolation = 32

// puncts lists the operators, longest first.
var puncts = []string{
	"**=", "<=>", "===", "...", "&&=", "||=", "<<=", ">>=",
	"==", "!=", ">=", "<=", "&&", "||", "<<", ">>", "**", "..", "::", "->", "=>",
	"+=", "-=", "*=", "/=", "|=", "&=", "%=", "^=", "=~", "!~", "&.",
	"=", "+", "-", "*", "/", "%", "<", ">", "!", "&", "|", "^", "~", "?", ":", ".", ",",
	"(", ")", "[", "]", "{", "}",
}

type heredoc struct {
	id       string
	indented bool // "<<-" or "<<~": the terminator may be indented
	squiggly bool // "<<~": common indentation is removed
	quote    byte // 0, '\'', '"' or '`'
	tok      int  // index of the token that receives the body
}

type lexer struct {
	path      string
	src       string
	off       int
	line      int
	lineStart int
	colOff    int // offset up to which colRunes counts the current line
	colRunes  int
	space     bool
	toks      []token
	pending   []heredoc
}

// lex splits src into tokens. It fails only on text that has no end or no
// meaning at all; constructs outside the subset become tokens that say so, so
// that the blocks of unknown providers can be skipped.
func lex(path, src string) ([]token, error) {
	l := &lexer{path: path, src: src, line: 1}
	for l.off < len(l.src) {
		if err := l.step(); err != nil {
			return nil, err
		}
	}
	if len(l.pending) > 0 {
		t := l.toks[l.pending[0].tok]
		return nil, source.Errorf(source.Pos{File: path, Line: t.line, Column: t.col},
			"unterminated heredoc: no line holds only %q", l.pending[0].id)
	}
	line, col := l.position(l.off)
	l.toks = append(l.toks, token{kind: tEOF, line: line, col: col})
	return l.toks, nil
}

// position returns the line and column of off, which must be on the current line
// and not before the last offset asked for.
func (l *lexer) position(off int) (line, col int) {
	if off > l.colOff {
		l.colRunes += utf8.RuneCountInString(l.src[l.colOff:off])
		l.colOff = off
	}
	return l.line, l.colRunes + 1
}

// advance moves to end, counting the lines passed.
func (l *lexer) advance(end int) {
	for {
		i := strings.IndexByte(l.src[l.off:end], '\n')
		if i < 0 {
			break
		}
		l.off += i + 1
		l.newLine()
	}
	l.off = end
}

func (l *lexer) newLine() {
	l.line++
	l.lineStart, l.colOff, l.colRunes = l.off, l.off, 0
}

func (l *lexer) errorf(format string, args ...any) error {
	line, col := l.position(l.off)
	return source.Errorf(source.Pos{File: l.path, Line: line, Column: col}, format, args...)
}

func (l *lexer) at(i int) byte {
	if i < 0 || i >= len(l.src) {
		return 0
	}
	return l.src[i]
}

// emit adds a token that runs from the current offset to end.
func (l *lexer) emit(kind tokenKind, text, bad string, end int) {
	line, col := l.position(l.off)
	l.toks = append(l.toks, token{kind: kind, text: text, bad: bad, line: line, col: col, space: l.space})
	l.space = false
	l.advance(end)
}

// newline ends a statement; several in a row count once.
func (l *lexer) newline() {
	if n := len(l.toks); n > 0 && l.toks[n-1].kind != tNewline {
		line, col := l.position(l.off)
		l.toks = append(l.toks, token{kind: tNewline, line: line, col: col})
	}
	l.space = true
}

func (l *lexer) step() error {
	c := l.src[l.off]
	switch {
	case c == ' ' || c == '\t' || c == '\r' || c == '\f' || c == '\v':
		l.off++
		l.space = true
	case c == '\\' && l.at(l.off+1) == '\n':
		l.off += 2
		l.newLine()
		l.space = true
		return l.heredocBodies()
	case c == '\n':
		l.newline()
		l.off++
		l.newLine()
		return l.heredocBodies()
	case c == '#':
		if i := strings.IndexByte(l.src[l.off:], '\n'); i >= 0 {
			l.off += i
		} else {
			l.off = len(l.src)
		}
	case c == '=' && l.off == l.lineStart && l.marker("=begin"):
		return l.blockComment()
	case c == '_' && l.off == l.lineStart && l.marker("__END__"):
		l.emit(tBad, "__END__", "an __END__ section", len(l.src))
	case c == ';':
		l.newline()
		l.off++
	case c == '"' || c == '\'' || c == '`':
		return l.quoted(c)
	case isDigit(c):
		l.number()
	case isNameStart(c):
		l.name()
	case c == '$':
		return l.global()
	case c == '@':
		return l.instanceVariable()
	case c == ':' && l.at(l.off+1) != ':':
		return l.symbol()
	default:
		return l.operator()
	}
	return nil
}

// marker reports whether the current line starts with word followed by a space
// or the end of the line.
func (l *lexer) marker(word string) bool {
	if !strings.HasPrefix(l.src[l.off:], word) {
		return false
	}
	c := l.at(l.off + len(word))
	return c == 0 || c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

func (l *lexer) blockComment() error {
	rest := l.src[l.off:]
	for from := 0; ; {
		i := strings.Index(rest[from:], "\n=end")
		if i < 0 {
			return l.errorf("unterminated =begin comment: expected a line starting with =end")
		}
		end := from + i + len("\n=end")
		if end < len(rest) && !strings.ContainsRune(" \t\r\n", rune(rest[end])) {
			from = end
			continue
		}
		if nl := strings.IndexByte(rest[end:], '\n'); nl >= 0 {
			end += nl
		} else {
			end = len(rest)
		}
		l.advance(l.off + end)
		return nil
	}
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isNameStart(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

func isName(c byte) bool { return isNameStart(c) || isDigit(c) }

// nameEnd returns the end of the name characters starting at i.
func (l *lexer) nameEnd(i int) int {
	for i < len(l.src) && isName(l.src[i]) {
		i++
	}
	return i
}

func (l *lexer) name() {
	end := l.nameEnd(l.off)
	if c := l.at(end); (c == '?' || c == '!') && l.at(end+1) != '=' {
		end++
	}
	text := l.src[l.off:end]
	if l.at(end) == ':' && l.at(end+1) != ':' {
		l.emit(tLabel, text, "", end+1)
		return
	}
	l.emit(tIdent, text, "", end)
}

func (l *lexer) number() {
	i := l.off
	digits := func() {
		for isDigit(l.at(i)) || l.at(i) == '_' {
			i++
		}
	}
	kind := tInt
	if l.at(i) == '0' && strings.IndexByte("xXbBoO", l.at(i+1)) >= 0 {
		i = l.nameEnd(i + 2)
	} else {
		digits()
		if l.at(i) == '.' && isDigit(l.at(i+1)) {
			kind = tFloat
			i++
			digits()
		}
		if c := l.at(i); c == 'e' || c == 'E' {
			j := i + 1
			if s := l.at(j); s == '+' || s == '-' {
				j++
			}
			if isDigit(l.at(j)) {
				kind = tFloat
				i = j
				digits()
			}
		}
	}
	bad := ""
	if end := l.nameEnd(i); end != i {
		i, bad = end, "a number with a suffix"
	}
	text := l.src[l.off:i]
	if strings.Contains(text, "__") || strings.HasSuffix(text, "_") {
		bad = "a number with a misplaced underscore"
	}
	l.emit(kind, strings.ReplaceAll(text, "_", ""), bad, i)
}

func (l *lexer) global() error {
	end := l.nameEnd(l.off + 1)
	if end == l.off+1 {
		if strings.IndexByte("~*$?!@/\\;,.=:<>\"&`'+-0", l.at(end)) < 0 || l.at(end) == 0 {
			return l.errorf("unexpected character %q", "$")
		}
		end++
	}
	l.emit(tGVar, l.src[l.off:end], "", end)
	return nil
}

func (l *lexer) instanceVariable() error {
	i := l.off + 1
	if l.at(i) == '@' {
		i++
	}
	end := l.nameEnd(i)
	if end == i {
		return l.errorf("unexpected character %q", "@")
	}
	l.emit(tIVar, l.src[l.off:end], "", end)
	return nil
}

func (l *lexer) symbol() error {
	switch c := l.at(l.off + 1); {
	case c == '"' || c == '\'':
		end, err := l.stringEnd(l.off+1, c, 0)
		if err != nil {
			return err
		}
		text, bad := decode(l.src[l.off+2:end-1], c)
		l.emit(tSymbol, text, bad, end)
	case isNameStart(c):
		end := l.nameEnd(l.off + 1)
		if s := l.at(end); (s == '?' || s == '!' || s == '=') && l.at(end+1) != '=' && l.at(end+1) != '>' {
			end++
		}
		l.emit(tSymbol, l.src[l.off+1:end], "", end)
	default:
		l.emit(tPunct, ":", "", l.off+1)
	}
	return nil
}

// stringEnd returns the offset after the closing quote of the string that opens
// at start.
func (l *lexer) stringEnd(start int, quote byte, depth int) (int, error) {
	for i := start + 1; i < len(l.src); i++ {
		switch c := l.src[i]; {
		case c == '\\':
			i++
		case c == quote:
			return i + 1, nil
		case c == '#' && quote != '\'' && l.at(i+1) == '{':
			end, err := l.interpolationEnd(i+2, depth+1)
			if err != nil {
				return 0, err
			}
			i = end - 1
		}
	}
	return 0, l.errorf("unterminated string: no closing %c", quote)
}

// interpolationEnd returns the offset after the "}" that closes an
// interpolation whose content starts at i.
func (l *lexer) interpolationEnd(i, depth int) (int, error) {
	if depth > maxInterpolation {
		return 0, l.errorf("string interpolation is nested too deeply")
	}
	for braces := 0; i < len(l.src); i++ {
		switch c := l.src[i]; c {
		case '\\':
			i++
		case '{':
			braces++
		case '}':
			if braces == 0 {
				return i + 1, nil
			}
			braces--
		case '"', '\'', '`':
			end, err := l.stringEnd(i, c, depth)
			if err != nil {
				return 0, err
			}
			i = end - 1
		}
	}
	return 0, l.errorf("unterminated string interpolation: no closing }")
}

func (l *lexer) quoted(quote byte) error {
	end, err := l.stringEnd(l.off, quote, 0)
	if err != nil {
		return err
	}
	raw := l.src[l.off+1 : end-1]
	if len(l.pending) > 0 && strings.Contains(raw, "\n") {
		return l.errorf("a multi-line string on the line that starts a heredoc is not supported")
	}
	text, bad := decode(raw, quote)
	if quote == '`' {
		bad = "running a command with backticks"
	}
	// "name": is a label, like name:.
	if bad == "" && l.at(end) == ':' && l.at(end+1) != ':' {
		l.emit(tLabel, text, "", end+1)
		return nil
	}
	l.emit(tString, text, bad, end)
	return nil
}

// valueExpected reports whether the next token starts an expression, which
// decides how "/", "%", "?" and "<<" read.
func (l *lexer) valueExpected() bool {
	if len(l.toks) == 0 {
		return true
	}
	switch t := l.toks[len(l.toks)-1]; t.kind {
	case tNewline, tLabel:
		return true
	case tPunct:
		return t.text != ")" && t.text != "]" && t.text != "}"
	case tIdent:
		switch t.text {
		case "if", "unless", "when", "and", "or", "not", "while", "until", "return", "then", "else", "elsif", "do", "case", "in":
			return true
		}
	}
	return false
}

// commandArgument reports whether the text at next looks like the argument of a
// call without parentheses, as in "puts /x/".
func (l *lexer) commandArgument(next byte) bool {
	n := len(l.toks)
	return n > 0 && l.toks[n-1].kind == tIdent && l.space && !strings.ContainsRune(" \t\n=\x00", rune(next))
}

func (l *lexer) operator() error {
	c, next := l.src[l.off], l.at(l.off+1)
	switch {
	case c == '<' && next == '<':
		if l.heredocStart() {
			return nil
		}
	case c == '/' && (l.valueExpected() || l.commandArgument(next)):
		return l.regexp()
	case c == '%' && (l.valueExpected() || l.commandArgument(next)):
		return l.percentLiteral()
	case c == '?' && l.valueExpected() && next != 0 && !strings.ContainsRune(" \t\r\n", rune(next)):
		return l.charLiteral()
	}
	for _, p := range puncts {
		if !strings.HasPrefix(l.src[l.off:], p) {
			continue
		}
		// A line that starts with "." continues the line before it.
		if n := len(l.toks); (p == "." || p == "&.") && n > 0 && l.toks[n-1].kind == tNewline {
			l.toks = l.toks[:n-1]
		}
		l.emit(tPunct, p, "", l.off+len(p))
		return nil
	}
	r, _ := utf8.DecodeRuneInString(l.src[l.off:])
	return l.errorf("unexpected character %q", r)
}

func (l *lexer) regexp() error {
	class := false
	for i := l.off + 1; i < len(l.src) && l.src[i] != '\n'; i++ {
		switch l.src[i] {
		case '\\':
			i++
		case '[':
			class = true
		case ']':
			class = false
		case '/':
			if !class {
				l.emit(tBad, "/", "a regular expression", l.nameEnd(i+1))
				return nil
			}
		}
	}
	return l.errorf("unterminated regular expression")
}

func (l *lexer) percentLiteral() error {
	i := l.off + 1
	if strings.IndexByte("qQwWiIxrs", l.at(i)) >= 0 {
		i++
	}
	open := l.at(i)
	if open == 0 || isName(open) || open == ' ' || open == '\n' {
		l.emit(tPunct, "%", "", l.off+1)
		return nil
	}
	closing := open
	switch open {
	case '(':
		closing = ')'
	case '[':
		closing = ']'
	case '{':
		closing = '}'
	case '<':
		closing = '>'
	}
	for depth := 0; i+1 < len(l.src); {
		i++
		switch l.src[i] {
		case '\\':
			i++
		case closing:
			if depth == 0 {
				l.emit(tBad, "%", "a percent literal such as %w[...] (write the array or string out)", i+1)
				return nil
			}
			depth--
		case open:
			depth++
		}
	}
	return l.errorf("unterminated percent literal")
}

func (l *lexer) charLiteral() error {
	i := l.off + 1
	if l.at(i) == '\\' {
		i++
	}
	_, size := utf8.DecodeRuneInString(l.src[i:])
	end := i + size
	if end > len(l.src) || isName(l.at(i)) && isName(l.at(end)) {
		l.emit(tPunct, "?", "", l.off+1)
		return nil
	}
	l.emit(tBad, "?", "a character literal", end)
	return nil
}

// heredocStart reads "<<ID", "<<-ID" or "<<~ID". It reports false when "<<" is
// an operator.
func (l *lexer) heredocStart() bool {
	i := l.off + 2
	var h heredoc
	switch l.at(i) {
	case '~':
		h.indented, h.squiggly = true, true
		i++
	case '-':
		h.indented = true
		i++
	}
	if c := l.at(i); c == '"' || c == '\'' || c == '`' {
		end := strings.IndexByte(l.src[i+1:], c)
		if end <= 0 || strings.Contains(l.src[i+1:i+1+end], "\n") {
			return false
		}
		h.quote, h.id = c, l.src[i+1:i+1+end]
		i += end + 2
	} else {
		if !isNameStart(c) {
			return false
		}
		if !h.indented && (c >= 'a' && c <= 'z' || !l.valueExpected() && !l.space) {
			return false
		}
		end := l.nameEnd(i)
		h.id = l.src[i:end]
		i = end
	}
	h.tok = len(l.toks)
	l.emit(tString, "", "", i)
	l.pending = append(l.pending, h)
	return true
}

// heredocBodies reads the bodies of the heredocs opened on the line just ended.
func (l *lexer) heredocBodies() error {
	for _, h := range l.pending {
		var lines []string
		for {
			if l.off >= len(l.src) {
				t := l.toks[h.tok]
				return source.Errorf(source.Pos{File: l.path, Line: t.line, Column: t.col},
					"unterminated heredoc: no line holds only %q", h.id)
			}
			end := strings.IndexByte(l.src[l.off:], '\n')
			next := len(l.src)
			if end < 0 {
				end = len(l.src)
			} else {
				end += l.off
				next = end + 1
			}
			line := l.src[l.off:end]
			l.advance(next)
			term := line
			if h.indented {
				term = strings.TrimLeft(line, " \t")
			}
			if term == h.id {
				break
			}
			lines = append(lines, line)
		}
		t := &l.toks[h.tok]
		t.text, t.bad = heredocText(h, lines)
	}
	l.pending = l.pending[:0]
	return nil
}

// heredocText joins the lines of a heredoc, removing indentation and applying
// escapes as the form of the heredoc requires.
func heredocText(h heredoc, lines []string) (text, bad string) {
	if h.squiggly {
		dedent(lines, h.quote != '\'')
	}
	var b strings.Builder
	for _, line := range lines {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	switch h.quote {
	case '\'':
		return b.String(), ""
	case '`':
		return b.String(), "running a command with a backtick heredoc"
	}
	return decode(b.String(), '"')
}

// indented returns the width of indentation after adding c, a space or a tab,
// to width.
func indented(width int, c byte) int {
	if c == '\t' {
		return width + 8 - width%8
	}
	return width + 1
}

// dedent removes the indentation common to all lines that are not blank, as
// "<<~" does. With escapes, a line that continues another is left alone.
func dedent(lines []string, escapes bool) {
	continued := make([]bool, len(lines))
	if escapes {
		for i := 1; i < len(lines); i++ {
			prev := lines[i-1]
			continued[i] = (len(prev)-len(strings.TrimRight(prev, `\`)))%2 == 1
		}
	}
	common := -1
	for i, line := range lines {
		if continued[i] || strings.TrimLeft(line, " \t") == "" {
			continue
		}
		width := 0
		for _, c := range []byte(line) {
			if c != ' ' && c != '\t' {
				break
			}
			width = indented(width, c)
		}
		if common < 0 || width < common {
			common = width
		}
	}
	for i, line := range lines {
		if continued[i] {
			continue
		}
		width, n := 0, 0
		for n < len(line) && (line[n] == ' ' || line[n] == '\t') && indented(width, line[n]) <= common {
			width = indented(width, line[n])
			n++
		}
		lines[i] = line[n:]
	}
}
