// SPDX-License-Identifier: MIT

package rubyfile

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

const interpolation = "string interpolation (#{...})"

// decode turns the inside of a quoted string into its value. The second result
// names what the subset does not accept, or is empty.
func decode(raw string, quote byte) (text, bad string) {
	if quote == '\'' {
		return decodeSingle(raw), ""
	}
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; {
		case c == '#' && interpolates(raw[i+1:]):
			return "", interpolation
		case c != '\\' || i+1 == len(raw):
			b.WriteByte(c)
		default:
			n, problem := escape(&b, raw[i+1:])
			if problem != "" {
				return "", problem
			}
			i += n
		}
	}
	return b.String(), ""
}

func decodeSingle(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' && i+1 < len(raw) && (raw[i+1] == '\\' || raw[i+1] == '\'') {
			i++
		}
		b.WriteByte(raw[i])
	}
	return b.String()
}

// interpolates reports whether the text after a "#" makes it an interpolation.
func interpolates(rest string) bool {
	if len(rest) < 2 {
		return len(rest) == 1 && rest[0] == '{'
	}
	switch rest[0] {
	case '{':
		return true
	case '@':
		return isNameStart(rest[1]) || rest[1] == '@'
	case '$':
		return isName(rest[1]) || strings.IndexByte("~*$?!@/\\;,.=:<>&`'+", rest[1]) >= 0
	}
	return false
}

// escape writes the character named by the escape in s, which follows a
// backslash, and returns how many bytes of s it used.
func escape(b *strings.Builder, s string) (n int, bad string) {
	const badEscape = "a malformed escape sequence in a string"
	switch c := s[0]; c {
	case 'n':
		b.WriteByte('\n')
	case 't':
		b.WriteByte('\t')
	case 'r':
		b.WriteByte('\r')
	case 's':
		b.WriteByte(' ')
	case 'e':
		b.WriteByte(0x1b)
	case 'a':
		b.WriteByte(0x07)
	case 'b':
		b.WriteByte(0x08)
	case 'f':
		b.WriteByte(0x0c)
	case 'v':
		b.WriteByte(0x0b)
	case '\n':
	case 'c', 'C', 'M':
		return 0, "a control or meta escape in a string"
	case '0', '1', '2', '3', '4', '5', '6', '7':
		n = 1
		for n < 3 && n < len(s) && s[n] >= '0' && s[n] <= '7' {
			n++
		}
		v, err := strconv.ParseUint(s[:n], 8, 8)
		if err != nil {
			return 0, badEscape
		}
		b.WriteByte(byte(v))
		return n, ""
	case 'x':
		n = 1
		for n < 3 && n < len(s) && isHex(s[n]) {
			n++
		}
		v, err := strconv.ParseUint(s[1:n], 16, 8)
		if err != nil {
			return 0, badEscape
		}
		b.WriteByte(byte(v))
		return n, ""
	case 'u':
		return unicodeEscape(b, s)
	default:
		b.WriteByte(c)
	}
	return 1, ""
}

// unicodeEscape handles "uXXXX" and "u{X ...}".
func unicodeEscape(b *strings.Builder, s string) (n int, bad string) {
	const badEscape = "a malformed \\u escape in a string"
	var codes []string
	switch {
	case len(s) > 1 && s[1] == '{':
		end := strings.IndexByte(s, '}')
		if end < 0 {
			return 0, badEscape
		}
		codes, n = strings.Fields(s[2:end]), end+1
	case len(s) >= 5:
		codes, n = []string{s[1:5]}, 5
	}
	if len(codes) == 0 {
		return 0, badEscape
	}
	for _, code := range codes {
		v, err := strconv.ParseInt(code, 16, 32)
		if err != nil || v < 0 || !utf8.ValidRune(rune(v)) {
			return 0, badEscape
		}
		b.WriteRune(rune(v))
	}
	return n, ""
}

func isHex(c byte) bool {
	return isDigit(c) || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}
