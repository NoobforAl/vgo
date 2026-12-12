package version

import (
	"strings"
	"testing"
)

func FuzzVersion(f *testing.F) {
	f.Add("1.0", "1.0.0", "1.a")
	f.Add("1.0.a.0.b", "1.a.b", "0.a")
	f.Add("2.0-rc1", " 99999999999999999999.9 ", "")
	f.Add("1--", "~> 1.2, < 3", "00.00a0.0b")
	f.Fuzz(func(t *testing.T, x, y, z string) {
		// Any input must give a result or an error, never a panic.
		if r, err := ParseRequirement(x, y); err == nil {
			_ = r.String()
			_ = r.Check(Version{})
		}

		var versions []Version
		for _, in := range []string{x, y, z} {
			v, err := Parse(in)
			if err != nil {
				continue
			}
			versions = append(versions, v)
			checkOne(t, in, v)
		}
		checkOrder(t, versions)
	})
}

// checkOne tests what must hold for any single version.
func checkOne(t *testing.T, in string, v Version) {
	t.Helper()
	if same := v; v.Compare(same) != 0 {
		t.Errorf("%q does not equal itself", in)
	}
	if v.release().Compare(v) < 0 {
		t.Errorf("release of %q is older than it", in)
	}
	if v.bump().Compare(v) <= 0 {
		t.Errorf("bump of %q is not newer than it", in)
	}
	// RubyGems turns "1--" into text that it cannot read back.
	if s := v.String(); !strings.Contains(s, "..") && !strings.HasSuffix(s, ".") {
		again, err := Parse(s)
		if err != nil || again.Compare(v) != 0 || again.String() != s {
			t.Errorf("%q does not survive String: %q, %v", in, s, err)
		}
	}
	if strings.Trim(in, spaces) == "" {
		return
	}
	for _, op := range []string{"", "=", ">=", "<=", "~>"} {
		r, err := ParseRequirement(op + in)
		if err != nil || !r.Check(v) {
			t.Errorf("%q does not satisfy %q: %v", in, op+in, err)
		}
	}
}

// checkOrder tests that Compare is a consistent order.
func checkOrder(t *testing.T, versions []Version) {
	t.Helper()
	for _, a := range versions {
		for _, b := range versions {
			if a.Compare(b) != -b.Compare(a) {
				t.Errorf("Compare of %q and %q is not antisymmetric", a, b)
			}
			for _, c := range versions {
				if a.Compare(b) <= 0 && b.Compare(c) <= 0 && a.Compare(c) > 0 {
					t.Errorf("Compare is not transitive for %q, %q, %q", a, b, c)
				}
			}
		}
	}
}
