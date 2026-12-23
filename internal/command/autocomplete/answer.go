// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package autocomplete

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/project"
)

// helperName is the subcommand that the scripts run when the user asks for
// completion. The help does not list it: it is not for people.
//
//	vgo autocomplete complete bash|zsh|fish -- <words after "vgo">...
//	vgo autocomplete complete powershell <the words, joined by NUL, in base64>
//
// The last word is the one being completed. For PowerShell the words are
// encoded because Windows PowerShell drops empty arguments and breaks quotes.
//
// The answer has one line for each word: the word, a tab and a description. It
// is the line "files", without a tab, where the shell completes file names. For
// PowerShell, which does that by itself, it is one line of ASCII JSON for each
// word, so that no console encoding can change it. Anything that goes wrong
// gives an empty answer and status 0.
const helperName = "complete"

// patience is how long the user may wait. A project can lie on a dead network
// drive.
const patience = 2 * time.Second

func answer(ctx context.Context, inv *cli.Invocation, from Sources) (int, error) {
	bad := project.ErrInvalidUsage.With("help", usage)
	if len(inv.Args) < 2 {
		return 1, bad
	}
	s, ok := findShell(inv.Args[0])
	if !ok {
		return 1, bad
	}
	words := inv.Args[2:]
	if s.name == "powershell" {
		raw, err := base64.StdEncoding.DecodeString(inv.Args[1])
		if err != nil || len(words) > 0 {
			return 1, bad
		}
		words = strings.Split(string(raw), "\x00")
	} else if inv.Args[1] != "--" {
		return 1, bad
	}
	if s.name == "bash" {
		for i := range words {
			words[i] = unquote(words[i])
		}
	}

	ready := make(chan offer, 1)
	go func() {
		o := complete(ctx, inv, from, words)
		o.items = names{inv: inv}.safe(o.items)
		ready <- o
	}()
	select {
	case o := <-ready:
		if _, err := io.WriteString(inv.Stdout, s.answer(o, words[len(words)-1])); err != nil {
			return 1, fmt.Errorf("write the answer: %w", err)
		}
	case <-time.After(patience):
	case <-ctx.Done():
	}
	return 0, nil
}

// answer writes o for the shell. zsh and fish choose the words that fit the
// current one themselves, by the rules the user set; the others take them all.
func (s shell) answer(o offer, current string) string {
	var out strings.Builder
	if s.name == "powershell" {
		for _, i := range o.items {
			if len(i.word) >= len(current) && strings.EqualFold(i.word[:len(current)], current) {
				out.WriteString(asciiJSON(i) + "\n")
			}
		}
		return out.String()
	}
	if o.files {
		return "files\n"
	}
	for _, i := range o.items {
		// fish leaves a "~" at the start of a word as it is, and then expands it.
		if s.name == "fish" && strings.HasPrefix(i.word, "~") {
			continue
		}
		if s.name != "bash" || strings.HasPrefix(i.word, current) {
			out.WriteString(i.word + "\t" + i.desc + "\n")
		}
	}
	return out.String()
}

// asciiJSON is {"w": word, "d": description} in ASCII.
func asciiJSON(i item) string {
	data, err := json.Marshal(struct {
		W string `json:"w"`
		D string `json:"d"`
	}{i.word, i.desc})
	if err != nil { // two strings always encode
		return ""
	}
	var out strings.Builder
	for _, r := range string(data) {
		if r < 0x80 {
			out.WriteRune(r)
			continue
		}
		for _, unit := range utf16.Encode([]rune{r}) {
			fmt.Fprintf(&out, `\u%04x`, unit)
		}
	}
	return out.String()
}

// unquote takes the quotes and backslashes of bash away. Nothing is expanded. A
// quote may be open, as the user is still typing.
func unquote(word string) string {
	var out []rune
	var quote rune
	escaped := false
	for _, r := range word {
		switch {
		case escaped:
			// Between double quotes a backslash is kept before most characters.
			if quote == '"' && !slices.Contains([]rune("$`\"\\"), r) {
				out = append(out, '\\')
			}
			out, escaped = append(out, r), false
		case r == '\\' && quote != '\'':
			escaped = true
		case quote == 0 && (r == '\'' || r == '"'):
			quote = r
		case quote != 0 && r == quote:
			quote = 0
		default:
			out = append(out, r)
		}
	}
	return string(out)
}
