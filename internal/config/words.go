package config

import (
	"errors"
	"fmt"
	"strings"
)

// shellWords splits a string into the words a POSIX shell makes of it, and does
// nothing else a shell does. What a shell would expand or act on is an error,
// because vgo quotes every word, which would silently change its meaning.
func shellWords(s string) ([]string, error) {
	var (
		out    []string
		word   strings.Builder
		inWord bool
		quoted rune // the quote that is open, or 0
	)
	refuse := func(r rune) error {
		return fmt.Errorf("%q is shell syntax, which vgo does not run here; "+
			"put it in single quotes to pass it as written", r)
	}
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == 0:
			return nil, errors.New("a NUL character is not accepted")
		case quoted == '\'':
			if r == '\'' {
				quoted = 0
			} else {
				word.WriteRune(r)
			}
		case quoted == '"':
			switch {
			case r == '"':
				quoted = 0
			case r == '\\' && i+1 < len(runes) && strings.ContainsRune("\"\\$`\n", runes[i+1]):
				i++
				if runes[i] != '\n' {
					word.WriteRune(runes[i])
				}
			case r == '$' || r == '`':
				return nil, refuse(r)
			default:
				word.WriteRune(r)
			}
		case r == ' ' || r == '\t':
			if inWord {
				out = append(out, word.String())
				word.Reset()
				inWord = false
			}
		case r == '\\':
			if i+1 == len(runes) {
				return nil, errors.New("it ends with a backslash that escapes nothing")
			}
			i++
			// A backslash before the end of a line joins the lines.
			if runes[i] != '\n' {
				word.WriteRune(runes[i])
				inWord = true
			}
		case r == '\'' || r == '"':
			quoted, inWord = r, true
		case strings.ContainsRune("$`;&|<>()*?\n\r", r), !inWord && (r == '~' || r == '#'):
			return nil, refuse(r)
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	if quoted != 0 {
		return nil, fmt.Errorf("a %c quote is not closed", quoted)
	}
	if inWord {
		out = append(out, word.String())
	}
	return out, nil
}
