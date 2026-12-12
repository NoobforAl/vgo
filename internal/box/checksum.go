// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package box

import (
	"context"
	"crypto/md5"  // #nosec G501 -- boxes are published with md5 sums
	"crypto/sha1" // #nosec G505 -- and with sha1 sums
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"strings"

	"github.com/NoobforAl/vgo/internal/download"
)

func newHash(kind string) (hash.Hash, bool) {
	switch kind {
	case "md5":
		return md5.New(), true // #nosec G401 -- the user or the catalog chose it
	case "sha1":
		return sha1.New(), true // #nosec G401 -- the user or the catalog chose it
	case "sha256":
		return sha256.New(), true
	case "sha384":
		return sha512.New384(), true
	case "sha512":
		return sha512.New(), true
	default:
		return nil, false
	}
}

// normaliseChecksum checks a checksum and lowers its case. The zero value,
// which expects nothing, is valid.
func normaliseChecksum(c download.Checksum) (download.Checksum, error) {
	if c == (download.Checksum{}) {
		return c, nil
	}
	c.Type = strings.ToLower(strings.TrimSpace(c.Type))
	c.Value = strings.ToLower(strings.TrimSpace(c.Value))
	h, ok := newHash(c.Type)
	if !ok {
		return c, ErrChecksumInvalidType.With("type", c.Type)
	}
	sum, err := hex.DecodeString(c.Value)
	if err != nil || len(sum) != h.Size() {
		return c, ErrChecksumInvalid.With("value", c.Value).With("type", c.Type).With("length", 2*h.Size())
	}
	return c, nil
}

// ParseChecksum reads "type:value", such as "sha256:9f86d0...".
func ParseChecksum(spec string) (download.Checksum, error) {
	kind, value, _ := strings.Cut(spec, ":")
	if kind == "" || value == "" {
		return download.Checksum{}, ErrInvalidOptions.With("reason",
			"A checksum is written as type:value, such as sha256:0123...")
	}
	return normaliseChecksum(download.Checksum{Type: kind, Value: value})
}

// contextReader stops reading when the context is done.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, fmt.Errorf("stopped: %w", err)
	}
	n, err := c.r.Read(p)
	switch {
	case err == nil:
		return n, nil
	case errors.Is(err, io.EOF):
		return n, io.EOF // readers compare with it
	}
	return n, fmt.Errorf("read: %w", err)
}

func hashFile(ctx context.Context, path string, h hash.Hash) (sum string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	if _, err := io.Copy(h, contextReader{ctx, f}); err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// VerifyFile checks one file against a checksum written as "type:value".
func VerifyFile(ctx context.Context, path, spec string) error {
	want, err := ParseChecksum(spec)
	if err != nil {
		return err
	}
	return verifyChecksum(ctx, path, want)
}

func verifyChecksum(ctx context.Context, path string, want download.Checksum) error {
	h, ok := newHash(want.Type)
	if !ok {
		return ErrChecksumInvalidType.With("type", want.Type)
	}
	got, err := hashFile(ctx, path, h)
	if err != nil {
		return err
	}
	if got != want.Value {
		return ErrChecksumMismatch.With("expected", want.Value).With("actual", got)
	}
	return nil
}
