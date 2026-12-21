package ui

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/NoobforAl/vgo/internal/secrets"
)

// A machine-readable record is one line of comma-separated fields, whatever
// the machine name and the data hold. Machine names come from the project
// file and from the global index.
func FuzzMachineRecord(f *testing.F) {
	f.Add("default", "ssh-config", "Host default\n  Port 22", "a,b")
	f.Add("web", "box", "x\r\ny", "%!(VAGRANT_COMMA)")
	f.Fuzz(func(t *testing.T, target, kind, a, b string) {
		var out bytes.Buffer
		u := New(MachineReadable, Config{
			In: strings.NewReader(""), Out: &out, Err: &out,
			Scrubber: &secrets.Scrubber{},
			Now:      func() time.Time { return time.Unix(1, 0) },
		})
		p := u.Prefixed(target)

		p.Machine(kind, a, b)
		checkRecord(t, out.String(), 5)
		out.Reset()

		p.Info(a)
		checkRecord(t, out.String(), 5)
	})
}

func checkRecord(t *testing.T, record string, fields int) {
	t.Helper()
	line, found := strings.CutSuffix(record, "\n")
	if !found || strings.ContainsAny(line, "\r\n") {
		t.Fatalf("%q is not one line", record)
	}
	if n := len(strings.Split(line, ",")); n != fields {
		t.Fatalf("%q has %d fields, not %d", record, n, fields)
	}
}
