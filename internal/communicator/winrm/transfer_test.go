// SPDX-License-Identifier: MIT

package winrm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/NoobforAl/vgo/test/fakes/winrmfake"
)

// uploads reads the input of uploadScript as the script would.
type uploads struct {
	mu    sync.Mutex
	root  string
	dirs  []string
	files map[string]string // below the root, or "?<name>" for the root itself
}

func (u *uploads) handle(_ context.Context, c winrmfake.Command) winrmfake.Result {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.files = map[string]string{}
	text := func(s string) string {
		data, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			panic(err)
		}
		return string(data)
	}
	name, content := "", []byte(nil)
	for line := range strings.SplitSeq(string(c.Stdin), "\r\n") {
		if line == "" {
			continue
		}
		switch rest := line[1:]; line[0] {
		case 'R':
			u.root = text(rest)
		case 'D':
			u.dirs = append(u.dirs, text(rest))
		case 'F':
			below, base, _ := strings.Cut(rest, " ")
			if name, content = text(below), nil; name == "" {
				name = "?" + text(base)
			}
		case '+':
			content = append(content, text(rest)...)
		case 'E':
			sum := sha256.Sum256(content)
			if hex.EncodeToString(sum[:]) != rest {
				return winrmfake.Result{Stderr: "not what was sent", Exit: 1}
			}
			u.files[name] = string(content)
		case '.':
			return winrmfake.Result{Stdout: "vgo-ok " + strconv.Itoa(len(u.files)) + "\r\n"}
		}
	}
	return winrmfake.Result{Stderr: "the data did not arrive whole", Exit: 1}
}

// tree writes files below a new directory and returns it.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "site")
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestUpload(t *testing.T) {
	big := strings.Repeat("0123456789abcdef", 20000) // several messages
	root := tree(t, map[string]string{"a.txt": "one", "sub/big.bin": big, "empty": ""})
	got := &uploads{}
	_, c, _ := fake(t, winrmfake.Options{Handler: got.handle})

	for _, tt := range []struct {
		from, to, root, files string
	}{
		{root, "C:/srv", "C:/srv/site", "a.txt,empty,sub/big.bin"},
		{root + "/.", "C:/srv", "C:/srv", "a.txt,empty,sub/big.bin"},
		{filepath.Join(root, "a.txt"), "~/x", "~/x", "?a.txt"},
		{filepath.Join(root, "a.txt"), `C:\dir\`, `C:\dir\a.txt`, "?a.txt"},
	} {
		if err := c.Upload(limited(t), tt.from, tt.to); err != nil {
			t.Fatalf("upload %s: %v", tt.from, err)
		}
		var names []string
		for name := range got.files {
			names = append(names, name)
		}
		if got.root != tt.root || sorted(names) != tt.files {
			t.Errorf("upload %s to %s: root %q, files %q", tt.from, tt.to, got.root, sorted(names))
		}
		if content, ok := got.files["sub/big.bin"]; ok && content != big {
			t.Errorf("the big file arrived with %d bytes", len(content))
		}
	}
}

func sorted(names []string) string {
	for i := range names {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	return strings.Join(names, ",")
}

func TestUploadFails(t *testing.T) {
	file := filepath.Join(tree(t, map[string]string{"a": "one"}), "a")
	for _, tt := range []struct {
		name   string
		result winrmfake.Result
		want   error
	}{
		{"denied", winrmfake.Result{Stderr: "Access to the path 'C:\\a' is denied.", Exit: 1}, ErrPermissionDenied},
		{"failed", winrmfake.Result{Stderr: "the disk is full", Exit: 1}, ErrTransfer},
		// A script that ends without saying that all arrived has not copied.
		{"silent", winrmfake.Result{}, ErrTransfer},
		{"fewer files", winrmfake.Result{Stdout: "vgo-ok 0"}, ErrTransfer},
	} {
		_, c, _ := fake(t, winrmfake.Options{Handler: says(tt.result)})
		if err := c.Upload(limited(t), file, "C:/a"); !errors.Is(err, tt.want) {
			t.Errorf("%s: %v", tt.name, err)
		}
	}
	_, c, _ := fake(t, winrmfake.Options{})
	if err := c.Upload(limited(t), file+"-is-not-there", "C:/a"); !errors.Is(err, ErrTransfer) {
		t.Errorf("a missing source: %v", err)
	}
}

// sends answers a download with the data and the sum of the claimed data.
func sends(data, claimed string) winrmfake.Result {
	sum := sha256.Sum256([]byte(claimed))
	return winrmfake.Result{Stdout: fmt.Sprintf("Greetings\r\n+%s\r\nE%s\r\n",
		base64.StdEncoding.EncodeToString([]byte(data)), hex.EncodeToString(sum[:]))}
}

func TestDownload(t *testing.T) {
	dir := t.TempDir()
	server, c, _ := fake(t, winrmfake.Options{Handler: says(sends("content\x00\r\n", "content\x00\r\n"))})
	if err := c.Download(limited(t), `C:\logs\app.log`, dir); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "app.log"))
	if err != nil || !bytes.Equal(got, []byte("content\x00\r\n")) {
		t.Errorf("got %q, %v", got, err)
	}
	if input := string(server.Commands()[0].Stdin); input != base64Text(`C:\logs\app.log`)+"\r\n" {
		t.Errorf("input = %q", input)
	}
}

func TestDownloadFails(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "kept")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, result := range map[string]winrmfake.Result{
		"damaged": sends("changed", "sent"),
		"no end":  {Stdout: "+YWJj\r\n"},
		"nothing": {},
		"failed":  {Stderr: "it is a directory", Exit: 1},
	} {
		_, c, _ := fake(t, winrmfake.Options{Handler: says(result)})
		if err := c.Download(limited(t), "C:/x", target); !errors.Is(err, ErrTransfer) {
			t.Errorf("%s: %v", name, err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Errorf("left %v, %v", entries, err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "old" {
		t.Errorf("the file is %q, %v", got, err)
	}
}
