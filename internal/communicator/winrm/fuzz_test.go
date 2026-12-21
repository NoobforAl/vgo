package winrm

import (
	"strings"
	"testing"
)

// isQuote reports the characters PowerShell takes for a single quote.
func isQuote(r rune) bool {
	switch r {
	case '\'', '‘', '’', '‚', '‛':
		return true
	}
	return false
}

// readLiteral reads a single-quoted PowerShell string at the start of s, as
// PowerShell does: two quotes in a row are one. It returns the text and what
// follows the closing quote.
func readLiteral(s string) (text, rest string, ok bool) {
	runes := []rune(s)
	if len(runes) == 0 || !isQuote(runes[0]) {
		return "", "", false
	}
	var b strings.Builder
	for i := 1; i < len(runes); i++ {
		r := runes[i]
		if !isQuote(r) {
			b.WriteRune(r)
			continue
		}
		if i+1 < len(runes) && isQuote(runes[i+1]) {
			b.WriteRune(r)
			i++
			continue
		}
		return b.String(), string(runes[i+1:]), true
	}
	return "", "", false
}

// Quote must give one literal that PowerShell reads back as the text, so that
// a path or argument cannot end it early.
func FuzzQuote(f *testing.F) {
	f.Add("C:\\Users\\vagrant")
	f.Add("it's")
	f.Add("‘’‚‛''")
	f.Add("a'; Remove-Item C:\\ -Recurse; '")
	f.Add("\xff\xfe")
	f.Fuzz(func(t *testing.T, s string) {
		quoted := Quote(s)
		text, rest, ok := readLiteral(quoted)
		if !ok || rest != "" {
			t.Fatalf("Quote(%q) = %q, which is not one literal (rest %q)", s, quoted, rest)
		}
		// Text that is not UTF-8 cannot reach PowerShell as it is.
		if want := string([]rune(s)); text != want {
			t.Fatalf("Quote(%q) = %q, read back as %q", s, quoted, text)
		}
	})
}
