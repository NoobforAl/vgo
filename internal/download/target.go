// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package download

import (
	"crypto/md5"  // #nosec G501 -- box catalogs still publish MD5 checksums
	"crypto/sha1" // #nosec G505 -- box catalogs still publish SHA-1 checksums
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/secrets"
)

const (
	privateURL    = "its URL had credentials, which are not saved"
	privateHeader = "it was requested with extra headers, which are not saved"
)

// secretParam matches the names of query parameters that carry credentials.
var secretParam = regexp.MustCompile(
	`(?i)token|secret|passw|signature|credential|api[-_]?key|^(sig|key|auth|pwd)$`)

// safeHeaders may be sent to any host: none of them identifies the user.
var safeHeaders = []string{
	"Accept", "Accept-Encoding", "Accept-Language", "User-Agent",
	"Range", "If-Range", "If-None-Match",
}

// ownHeaders are set by the manager, so a caller's value would be lost.
var ownHeaders = []string{
	"Range", "If-Range", "If-Match", "If-None-Match", "If-Modified-Since", "If-Unmodified-Since",
}

// target is a Request that has been checked.
type target struct {
	req    Request
	url    *url.URL    // without credentials
	header http.Header // includes Authorization made from the URL
	host   string      // the Host header the caller asked for
	id     string
	shown  string // the URL with its secrets masked
	label  string
	// private says why the request cannot be repeated from saved data.
	private  string
	sum      checksum
	scrubber *secrets.Scrubber
}

// checksum is a validated Checksum.
type checksum struct {
	kind  string
	value string
	new   func() hash.Hash
}

func (c checksum) set() bool { return c.new != nil }

// of returns the digest of the file at path in the type of c.
func (c checksum) of(path string) (sum string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("checksum: %w", err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	h := c.new()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("checksum %q: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func parseChecksum(c Checksum) (checksum, error) {
	kind := strings.ToLower(strings.TrimSpace(c.Type))
	value := strings.ToLower(strings.TrimSpace(c.Value))
	if kind == "" && value == "" {
		return checksum{}, nil
	}
	var newHash func() hash.Hash
	switch kind {
	case "md5":
		newHash = md5.New
	case "sha1":
		newHash = sha1.New
	case "sha256":
		newHash = sha256.New
	case "sha384":
		newHash = sha512.New384
	case "sha512":
		newHash = sha512.New
	default:
		return checksum{}, ErrChecksumType.With("type", fmt.Sprintf("%q", c.Type))
	}
	if raw, err := hex.DecodeString(value); err != nil || len(raw) != newHash().Size() {
		return checksum{}, ErrBadRequest.With("url", "the file").
			With("reason", "the "+kind+" checksum is not the right number of hexadecimal digits")
	}
	return checksum{kind: kind, value: value, new: newHash}, nil
}

// prepare checks a request before anything is sent or written.
func prepare(req Request) (*target, error) {
	scrubber := &secrets.Scrubber{}
	u, err := url.Parse(req.URL)
	if err != nil {
		// The parse error repeats the URL, which may hold a password.
		return nil, ErrBadRequest.With("url", "the URL").With("reason", "it cannot be parsed")
	}
	t := &target{req: req, header: http.Header{}, scrubber: scrubber}
	refuse := func(reason string) error {
		return ErrBadRequest.With("url", redact(u)).With("reason", reason)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, refuse("only http and https URLs can be downloaded")
	}
	if u.Host == "" {
		return nil, refuse("the URL has no host")
	}
	u.Fragment, u.RawFragment = "", ""

	for name, values := range req.Header {
		name = http.CanonicalHeaderKey(name)
		switch {
		case slices.Contains(ownHeaders, name):
			return nil, refuse("the header " + name + " is set by vgo and cannot be changed")
		case name == "Host":
			if len(values) > 0 {
				t.host = values[0]
			}
			t.private = privateHeader
			continue
		}
		for _, value := range values {
			t.header.Add(name, value)
			if name == "Accept" || name == "User-Agent" {
				continue
			}
			t.private = privateHeader
			// Only values that are clearly secrets are masked: masking a header
			// such as "X-Version: 2" would garble every message.
			if name != "Authorization" && name != "Proxy-Authorization" && name != "Cookie" && !secretName(name) {
				continue
			}
			scrubber.Add(value)
			if _, token, ok := strings.Cut(value, " "); ok && name == "Authorization" {
				scrubber.Add(token)
			}
		}
	}

	shown := redact(u) // before the credentials leave the URL
	if user := u.User; user != nil {
		if t.header.Get("Authorization") != "" {
			return nil, refuse("it has credentials both in the URL and in an Authorization header")
		}
		password, _ := user.Password()
		basic := base64.StdEncoding.EncodeToString([]byte(user.Username() + ":" + password))
		t.header.Set("Authorization", "Basic "+basic)
		scrubber.Add(basic)
		scrubber.Add(password)
		if password == "" {
			scrubber.Add(user.Username()) // a token given as the user name
		}
		u.User = nil
		t.private = privateURL
	}
	for _, value := range secretValues(u) {
		scrubber.Add(value)
		t.private = privateURL
	}

	if t.sum, err = parseChecksum(req.Checksum); err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(u.String()))
	t.url, t.id, t.shown = u, hex.EncodeToString(sum[:8]), shown
	t.label = req.Label
	if t.label == "" {
		if t.label = path.Base(u.Path); t.label == "." || t.label == "/" {
			t.label = u.Host
		}
	}
	t.label = t.scrub(t.label)
	return t, nil
}

// scrub masks the secrets of the request in text.
func (t *target) scrub(text string) string { return t.scrubber.Scrub(text) }

// secretValues returns the values of the query parameters that are secrets.
func secretValues(u *url.URL) []string {
	var found []string
	for pair := range strings.SplitSeq(u.RawQuery, "&") {
		name, value, _ := strings.Cut(pair, "=")
		if value == "" || !secretName(name) {
			continue
		}
		found = append(found, value)
		if plain, err := url.QueryUnescape(value); err == nil && plain != value {
			found = append(found, plain)
		}
	}
	return found
}

func secretName(name string) bool {
	if plain, err := url.QueryUnescape(name); err == nil {
		name = plain
	}
	return secretParam.MatchString(name)
}

// redact returns u as text with its credentials masked.
func redact(u *url.URL) string {
	c := *u
	c.User = nil
	if c.Opaque != "" {
		c.Opaque = "..." // "user:password@host" without "//" ends up here
	}
	pairs := strings.Split(c.RawQuery, "&")
	for i, pair := range pairs {
		if name, value, _ := strings.Cut(pair, "="); value != "" && secretName(name) {
			pairs[i] = name + "=*****"
		}
	}
	c.RawQuery = strings.Join(pairs, "&")
	text := c.String()
	if u.User != nil {
		text = strings.Replace(text, "://", "://*****@", 1)
	}
	return text
}
