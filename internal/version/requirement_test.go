package version

import (
	"strings"
	"testing"
)

func TestRequirementCheck(t *testing.T) {
	tests := []struct {
		requirement string
		version     string
		want        bool
	}{
		{"1.0", "1", true},
		{"1.0", "1.0.1", false},
		{"= 1.0", "1.0.0", true},
		{"=1.0", "1.0.a", false},
		{"!= 1.0", "1", false},
		{"!= 1.0", "1.1", true},
		{"> 1.0", "1.0.0", false},
		{"> 1.0", "1.0.1", true},
		{"< 1.0", "1.0.a", true},
		{"< 1.0", "1.0", false},
		{">= 1.0", "1", true},
		{">= 1.0", "1.0.a", false},
		{">= 1.0.a", "1.0", true},
		{"<= 1.0", "1.0.0", true},
		{"<= 1.0", "1.0.1", false},
		{">= 0", "0", true},
		{">= 0", "0.a", false},
		{">= 0.a", "0.a", true},
		{"~> 1", "1.9", true},
		{"~> 1", "2.0", false},
		{"~> 1.2", "1.2", true},
		{"~> 1.2", "1.9.9", true},
		{"~> 1.2", "1.1.9", false},
		{"~> 1.2", "2.0", false},
		{"~> 1.2", "2.0.a", false},
		{"~> 1.2.3", "1.2.3", true},
		{"~> 1.2.3", "1.2.99", true},
		{"~> 1.2.3", "1.3.0", false},
		{"~> 1.2.3", "1.3.0.rc1", false},
		{"~> 1.2.3", "1.2.3.a", false},
		{"~> 1.0.a", "1.0.b", true},
		{"~> 1.0.a", "1.5", true},
		{"~> 1.0.a", "2.0.a", false},
		{">= 1.0, < 2", "1.5", true},
		{">= 1.0, < 2", "2.0", false},
		{" >=  2.0 ,<3 ", "2.4.10", true},
		{">= 2.0, != 2.4.10", "2.4.10", false},
		{"~>\t2.4", "2.4.10", true},
	}
	for _, tt := range tests {
		r, err := ParseRequirement(tt.requirement)
		if err != nil {
			t.Fatalf("ParseRequirement(%q): %v", tt.requirement, err)
		}
		if got := r.Check(mustParse(t, tt.version)); got != tt.want {
			t.Errorf("%q.Check(%q) = %v, want %v", tt.requirement, tt.version, got, tt.want)
		}
	}
}

func TestRequirementString(t *testing.T) {
	tests := []struct {
		in   []string
		want string
	}{
		{nil, ">= 0"},
		{[]string{}, ">= 0"},
		{[]string{"1.0"}, "= 1.0"},
		{[]string{"~>1.2"}, "~> 1.2"},
		{[]string{">= 1.0, < 2"}, ">= 1.0, < 2"},
		{[]string{">= 1.0", "< 2"}, ">= 1.0, < 2"},
		{[]string{"> 1.0-rc1", "!=1.5,<= 3"}, "> 1.0.pre.rc1, != 1.5, <= 3"},
		{[]string{"< 2", " < 2 "}, "< 2"},
	}
	for _, tt := range tests {
		r, err := ParseRequirement(tt.in...)
		if err != nil {
			t.Fatalf("ParseRequirement(%q): %v", tt.in, err)
		}
		if got := r.String(); got != tt.want {
			t.Errorf("ParseRequirement(%q).String() = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestZeroRequirement(t *testing.T) {
	var r Requirement
	if r.String() != ">= 0" || !r.Check(Version{}) || r.Check(mustParse(t, "0.a")) {
		t.Errorf("zero Requirement = %q, want it to behave as >= 0", r)
	}
}

func TestParseRequirementErrors(t *testing.T) {
	for _, in := range [][]string{
		{""},
		{" "},
		{">="},
		{"== 1"},
		{"=> 1"},
		{"~ 1"},
		{"^1.0"},
		{">= 1.0,"},
		{">= 1.0,, < 2"},
		{">= 1.0 < 2"},
		{">= abc"},
		{">= > 1"},
		{"1.0", "nope"},
	} {
		r, err := ParseRequirement(in...)
		if err == nil {
			t.Errorf("ParseRequirement(%q) = %q, want an error", in, r)
			continue
		}
		if !strings.Contains(err.Error(), "~>") {
			t.Errorf("ParseRequirement(%q) error %q does not say what is accepted", in, err)
		}
	}
}
