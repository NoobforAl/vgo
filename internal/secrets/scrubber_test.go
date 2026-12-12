package secrets

import "testing"

func TestScrub(t *testing.T) {
	s := &Scrubber{}
	s.Add("pass")
	s.Add("password123")
	s.Add("")

	tests := []struct{ name, in, want string }{
		{"longest first", "it is password123", "it is *****"},
		{"short secret", "pass!", "*****!"},
		{"url credentials", "get https://bob:hunter2@example.com/x", "get https://*****@example.com/x"},
		{"at sign in path is kept", "https://example.com/a@b", "https://example.com/a@b"},
		{"nothing to hide", "hello", "hello"},
	}
	for _, tt := range tests {
		if got := s.Scrub(tt.in); got != tt.want {
			t.Errorf("%s: Scrub(%q) = %q, want %q", tt.name, tt.in, got, tt.want)
		}
	}
}

func TestNilScrubberStillScrubsURLs(t *testing.T) {
	var s *Scrubber
	if got := s.Scrub("ftp://u:p@host"); got != "ftp://*****@host" {
		t.Errorf("got %q", got)
	}
}
