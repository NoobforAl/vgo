package version

import "testing"

func mustParse(t *testing.T, s string) Version {
	t.Helper()
	v, err := Parse(s)
	if err != nil {
		t.Fatalf("Parse(%q): %v", s, err)
	}
	return v
}

func TestParse(t *testing.T) {
	tests := []struct {
		in         string
		want       string
		prerelease bool
	}{
		{"1", "1", false},
		{"1.2.3", "1.2.3", false},
		{" \t1.0\n", "1.0", false},
		{"", "0", false},
		{"  ", "0", false},
		{"01.002", "01.002", false},
		{"1.0.0.beta1", "1.0.0.beta1", true},
		{"5.3a", "5.3a", true},
		{"2.0-rc1", "2.0.pre.rc1", true},
		{"1.0-1", "1.0.pre.1", true},
		{"1-a-b.c", "1.pre.a.pre.b.c", true},
		{"20240101.0.0", "20240101.0.0", false},
	}
	for _, tt := range tests {
		v := mustParse(t, tt.in)
		if v.String() != tt.want || v.Prerelease() != tt.prerelease {
			t.Errorf("Parse(%q) = %q prerelease %v, want %q prerelease %v",
				tt.in, v.String(), v.Prerelease(), tt.want, tt.prerelease)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for _, in := range []string{
		"a", "v1.0", "1.", ".1", "1..2", "1.0 beta", "1.0-", "1.0+build",
		"1_0", ">= 1", "1,2", "-1", "1.é", "1.0\x00", " 1",
	} {
		if v, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) = %q, want an error", in, v)
		}
	}
}

func TestCompare(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"1", "1", 0},
		{"1", "1.0", 0},
		{"1", "1.0.0", 0},
		{"0", "0.0", 0},
		{"1.01", "1.1", 0},
		{"1.0.a", "1.a", 0},
		{"1.a.0", "1.a", 0},
		{"1.a0", "1.a", 0},
		{"1.a.0.b", "1.a.b", 0},
		{"1.0-beta", "1.0.pre.beta", 0},
		{"1.0.0", "2.0.0", -1},
		{"1.9", "1.10", -1},
		{"1.2", "1.2.1", -1},
		{"1.0.a", "1.0", -1},
		{"1.0.a", "1", -1},
		{"1.0.a", "1.0.b", -1},
		{"1.0.B", "1.0.a", -1},
		{"1.0.a9", "1.0.a10", -1},
		{"1.0.a.2", "1.0.b1", -1},
		{"1.0.pre1", "1.0.rc1", -1},
		{"1.0.rc1", "1.0", -1},
		{"1.0", "1.0.1.a", -1},
		{"0.9", "1.0.a", -1},
		{"0.a", "0", -1},
		{"0.a", "0.0.1", -1},
		{"1.0.0-alpha", "1.0.0", -1},
		{"5.a", "5.0.0.rc2", -1},
		{"1.0.0.1", "1.0", 1},
		{"99999999999999999999999", "99999999999999999999998", 1},
		{"100000000000000000000000", "99999999999999999999999", 1},
	}
	for _, tt := range tests {
		a, b := mustParse(t, tt.a), mustParse(t, tt.b)
		if got := a.Compare(b); got != tt.want {
			t.Errorf("%q.Compare(%q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
		if got := b.Compare(a); got != -tt.want {
			t.Errorf("%q.Compare(%q) = %d, want %d", tt.b, tt.a, got, -tt.want)
		}
	}
}

func TestZeroVersion(t *testing.T) {
	var v Version
	if v.String() != "0" || v.Prerelease() || v.Compare(mustParse(t, "0.0")) != 0 {
		t.Errorf("zero Version = %q, want it to behave as 0", v)
	}
	if v.bump().String() != "1" || v.release().String() != "0" {
		t.Errorf("zero Version bumps to %q", v.bump())
	}
}

func TestReleaseAndBump(t *testing.T) {
	tests := []struct{ in, release, bump string }{
		{"1", "1", "2"},
		{"1.2", "1.2", "2"},
		{"1.2.3", "1.2.3", "1.3"},
		{"1.9.9", "1.9.9", "1.10"},
		{"99.0", "99.0", "100"},
		{"5.2.4.a.1", "5.2.4", "5.3"},
		{"1.0-rc1", "1.0", "2"},
	}
	for _, tt := range tests {
		v := mustParse(t, tt.in)
		if got := v.release().String(); got != tt.release {
			t.Errorf("release(%q) = %q, want %q", tt.in, got, tt.release)
		}
		if got := v.bump().String(); got != tt.bump {
			t.Errorf("bump(%q) = %q, want %q", tt.in, got, tt.bump)
		}
	}
}
