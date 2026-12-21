package autocomplete

import (
	"strings"
	"testing"
)

func TestBlockRoundTrip(t *testing.T) {
	for _, original := range []string{"", "a", "a\n", "a\r\n", "\n\n", "a\nb"} {
		with, changed, err := withBlock(original, "body")
		if err != nil || !changed {
			t.Fatalf("%q: changed %v, err %v", original, changed, err)
		}
		again, changed, err := withBlock(with, "body")
		if err != nil || changed || again != with {
			t.Errorf("%q: the second add changed it (%v)", original, err)
		}
		without, found, err := withoutBlock(with)
		if err != nil || !found || without != original {
			t.Errorf("%q: removed gives %q (found %v, err %v)", original, without, found, err)
		}
	}
}

// An editor may turn every line ending into CRLF after the block was added.
func TestBlockAfterCRLFConversion(t *testing.T) {
	original := "a\r\nb\r\n"
	with, _, err := withBlock(original, "body")
	if err != nil {
		t.Fatal(err)
	}
	converted := strings.ReplaceAll(strings.ReplaceAll(with, "\r\n", "\n"), "\n", "\r\n")
	without, found, err := withoutBlock(converted)
	if err != nil || !found || without != original {
		t.Errorf("got %q (found %v, err %v), want %q", without, found, err, original)
	}
}

func TestNoBlock(t *testing.T) {
	without, found, err := withoutBlock("a\n")
	if err != nil || found || without != "a\n" {
		t.Errorf("got %q, %v, %v", without, found, err)
	}
}
