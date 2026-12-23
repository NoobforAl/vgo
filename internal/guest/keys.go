// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package guest

import (
	"context"
	"strings"

	xssh "golang.org/x/crypto/ssh"

	"github.com/NoobforAl/vgo/internal/core"
)

// homeKeys is the directory of the authorized_keys of most systems, as text of
// a shell.
const homeKeys = "~/.ssh"

// keyLine checks an authorized_keys line and returns it without its line ending,
// with the key itself in base64.
func keyLine(publicKey string) (line, blob string, err error) {
	line = strings.TrimRight(publicKey, "\r\n")
	if strings.ContainsAny(line, "\r\n\x00") {
		return "", "", ErrPublicKey.With("reason", "it has several lines")
	}
	key, _, _, _, err := xssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		return "", "", ErrPublicKey.With("reason", err.Error())
	}
	fields := strings.Fields(string(xssh.MarshalAuthorizedKey(key)))
	if len(fields) < 2 {
		return "", "", ErrPublicKey.With("reason", "it has no key")
	}
	return line, fields[1], nil
}

// loginKeys are the keys of the login user in ~/.ssh.
type loginKeys struct{}

// InsertPublicKey adds the key to ~/.ssh/authorized_keys of the login user,
// once.
func (loginKeys) InsertPublicKey(ctx context.Context, c core.Communicator, publicKey string) error {
	return insertKey(ctx, c, homeKeys, publicKey)
}

// RemovePublicKey takes every line with the key out of
// ~/.ssh/authorized_keys, whatever its comment.
func (loginKeys) RemovePublicKey(ctx context.Context, c core.Communicator, publicKey string) error {
	return removeKey(ctx, c, homeKeys, publicKey)
}

// insertKey adds the key to the authorized_keys in a directory, which is text of
// a shell and never comes from outside vgo.
func insertKey(ctx context.Context, c core.Communicator, directory, publicKey string) error {
	line, _, err := keyLine(publicKey)
	if err != nil {
		return err
	}
	q := quote(line)
	// Not every directory takes a mode, such as those of ESXi and SmartOS; a login
	// with the key is tried before any other is removed.
	// A file whose last line has no ending would swallow the new key.
	script := "d=" + directory + `
f="$d/authorized_keys"
mkdir -p "$d" && { chmod 0700 "$d" || true; } &&
{ test ! -s "$f" || test -z "$(tail -c 1 "$f")" || echo >> "$f"; } &&
{ grep -qxF -- ` + q + ` "$f" 2>/dev/null || printf '%s\n' ` + q + ` >> "$f"; } &&
chmod 0600 "$f"`
	return run(ctx, c, "insert a public key", core.GuestCommand{Line: script})
}

// removeKey takes every line with the key out of the authorized_keys in a
// directory.
func removeKey(ctx context.Context, c core.Communicator, directory, publicKey string) error {
	_, blob, err := keyLine(publicKey)
	if err != nil {
		return err
	}
	// grep ends with 1 when no line is left, which is fine; with more, it
	// failed and the file must stay as it is.
	script := "d=" + directory + `
f="$d/authorized_keys"
if test -f "$f"; then
  (umask 077; grep -vF -- ` + quote(blob) + ` "$f" > "$f.vgo-tmp"; test $? -le 1) && mv "$f.vgo-tmp" "$f" && chmod 0600 "$f"
fi`
	return run(ctx, c, "remove a public key", core.GuestCommand{Line: script})
}
