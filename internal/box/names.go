// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package box

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/NoobforAl/vgo/internal/version"
)

// The architectures a request may name besides a real one.
const (
	// ArchAuto prefers the architecture of this computer. It is also what an
	// empty architecture in a request means.
	ArchAuto = "auto"
	// ArchNone means a box without an architecture, as old catalogs have. It
	// is what `config.vm.box_architecture = nil` asks for.
	ArchNone = "none"
)

// The text that stands for characters a directory name cannot hold.
const (
	encodedSlash = "-VAGRANTSLASH-"
	encodedColon = "-VAGRANTCOLON-"
)

var plainName = regexp.MustCompile(`^[0-9A-Za-z_][0-9A-Za-z_.+-]*$`)

// encodeName returns the directory of a box name. Colons are only replaced on
// Windows, as Vagrant does.
func encodeName(goos, name string) (string, error) {
	bad := ErrInvalidName.With("name", scrub(name)).With("what", "name")
	forbidden := "\\<>\"|?*"
	encoded := name
	if goos == "windows" {
		encoded = strings.ReplaceAll(encoded, ":", encodedColon)
	}
	encoded = strings.ReplaceAll(encoded, "/", encodedSlash)
	switch {
	case name == "", strings.HasPrefix(encoded, "."),
		strings.ContainsAny(name, forbidden),
		strings.ContainsFunc(name, unicode.IsControl),
		!filepath.IsLocal(encoded),
		goos == "windows" && strings.TrimRight(encoded, ". ") != encoded:
		return "", bad
	}
	return encoded, nil
}

func decodeName(dir string) string {
	return strings.ReplaceAll(strings.ReplaceAll(dir, encodedColon, ":"), encodedSlash, "/")
}

// validPlain checks a provider or architecture, which become directory names.
func validPlain(what, value string) error {
	if !plainName.MatchString(value) || strings.HasSuffix(value, ".") || !filepath.IsLocal(value) {
		return ErrInvalidName.With("name", value).With("what", what)
	}
	return nil
}

// validVersion reports whether a version can be a directory name.
func validVersion(text string) bool {
	if text == "" || strings.TrimSpace(text) != text || !filepath.IsLocal(text) {
		return false
	}
	_, err := version.Parse(text)
	return err == nil && !strings.HasSuffix(text, ".")
}

// archSelector is the architecture a lookup wants. Without auto and with an
// empty name it wants no architecture.
type archSelector struct {
	name string
	auto bool
}

func (s *Store) selectArch(requested string) (archSelector, error) {
	switch requested {
	case "", ArchAuto:
		return archSelector{name: s.HostArchitecture(), auto: true}, nil
	case ArchNone:
		return archSelector{}, nil
	}
	if err := validPlain("architecture", requested); err != nil {
		return archSelector{}, err
	}
	return archSelector{name: requested}, nil
}

// HostArchitecture returns the architecture of this computer as boxes name it.
// VAGRANT_HOST_ARCHITECTURE overrides it.
func (s *Store) HostArchitecture() string {
	if v := s.platform.Getenv("VAGRANT_HOST_ARCHITECTURE"); v != "" {
		return v
	}
	if s.platform.Arch == "386" {
		return "i386"
	}
	return s.platform.Arch
}
