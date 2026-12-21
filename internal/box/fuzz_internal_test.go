package box

import (
	"strings"
	"testing"
)

// A box name comes from a catalog or the command line and becomes a
// directory. What is accepted must be one local name that reads back the same.
func FuzzName(f *testing.F) {
	f.Add("hashicorp/bionic64")
	f.Add("a:b/c")
	f.Add("../x")
	f.Add("x-VAGRANTSLASH-y")
	f.Add("con. ")
	f.Fuzz(func(t *testing.T, name string) {
		for _, goos := range []string{"windows", "linux"} {
			dir, err := encodeName(goos, name)
			if err != nil {
				continue
			}
			if strings.ContainsAny(dir, `/\`) || dir == "." || dir == ".." {
				t.Fatalf("%s: %q became %q, which is not one directory", goos, name, dir)
			}
			if goos == "windows" && strings.Contains(dir, ":") {
				t.Fatalf("%q became %q, with a colon", name, dir)
			}
			// A name that already holds the encoded text cannot read back.
			if strings.Contains(name, encodedSlash) || strings.Contains(name, encodedColon) {
				continue
			}
			if back := decodeName(dir); back != name {
				t.Fatalf("%s: %q became %q, read back as %q", goos, name, dir, back)
			}
		}
	})
}

// metadata.json comes from inside a box file.
func FuzzBoxMetadata(f *testing.F) {
	f.Add([]byte(`{"provider":"virtualbox"}`))
	f.Add([]byte(`{"provider":1}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`[]`))
	f.Fuzz(func(t *testing.T, data []byte) {
		m, err := parseBoxMetadata("x", data)
		if err != nil {
			return
		}
		if p, ok := m["provider"].(string); !ok || p == "" {
			t.Fatalf("%s accepted without a provider", data)
		}
	})
}

// A checksum comes from a catalog or the command line.
func FuzzParseChecksum(f *testing.F) {
	f.Add("sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08")
	f.Add("MD5: D41D8CD98F00B204E9800998ECF8427E ")
	f.Add("sha1:")
	f.Add(":abc")
	f.Fuzz(func(t *testing.T, spec string) {
		c, err := ParseChecksum(spec)
		if err != nil {
			return
		}
		if c.Type != strings.ToLower(c.Type) || c.Value != strings.ToLower(c.Value) ||
			strings.TrimSpace(c.Value) != c.Value {
			t.Fatalf("%q gave %+v, which is not normalised", spec, c)
		}
		again, err := ParseChecksum(c.Type + ":" + c.Value)
		if err != nil || again != c {
			t.Fatalf("%q gave %+v, which reads back as %+v, %v", spec, c, again, err)
		}
	})
}
