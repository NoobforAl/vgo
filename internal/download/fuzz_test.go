package download

import (
	"strconv"
	"strings"
	"testing"
)

// The Content-Range header comes from the server, so any text must be read
// safely, and what is accepted must make sense.
func FuzzContentRange(f *testing.F) {
	f.Add("bytes 0-99/100")
	f.Add("bytes 100-199/*")
	f.Add("bytes */100")
	f.Add("bytes -5-10/-1")
	f.Fuzz(func(t *testing.T, value string) {
		start, total, ok := contentRange(value)
		if !ok {
			if start != -1 || total != -1 {
				t.Fatalf("%q: refused but gave %d, %d", value, start, total)
			}
			return
		}
		if start < -1 || total < -1 {
			t.Fatalf("%q: negative values %d, %d", value, start, total)
		}
		if start >= 0 && total >= 0 && start >= total {
			t.Fatalf("%q: start %d is not before the size %d", value, start, total)
		}
		// What is read is written only in digits.
		if start >= 0 && !strings.HasPrefix(value, "bytes "+strconv.FormatInt(start, 10)+"-") {
			t.Fatalf("%q: start %d is not written as plain digits", value, start)
		}
		if total >= 0 && !strings.HasSuffix(value, "/"+strconv.FormatInt(total, 10)) {
			t.Fatalf("%q: size %d is not written as plain digits", value, total)
		}
	})
}
