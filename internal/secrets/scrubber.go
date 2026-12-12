// Package secrets masks sensitive values in output and logs.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package secrets

import (
	"regexp"
	"sort"
	"strings"
	"sync"
)

const mask = "*****"

// urlUserInfo matches the credentials part of a URL.
var urlUserInfo = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)[^/\s@"']+@`)

// Scrubber replaces registered secrets and URL credentials with "*****".
// The zero value is ready to use, and a nil *Scrubber still scrubs URLs.
type Scrubber struct {
	mu     sync.RWMutex
	values []string // longest first
}

// Add registers a secret. Empty values are ignored.
func (s *Scrubber) Add(value string) {
	if value == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values = append(s.values, value)
	sort.SliceStable(s.values, func(i, j int) bool { return len(s.values[i]) > len(s.values[j]) })
}

// Scrub returns text with secrets masked.
func (s *Scrubber) Scrub(text string) string {
	if s != nil {
		s.mu.RLock()
		defer s.mu.RUnlock()
		for _, v := range s.values {
			text = strings.ReplaceAll(text, v, mask)
		}
	}
	return urlUserInfo.ReplaceAllString(text, "${1}"+mask+"@")
}
