// SPDX-License-Identifier: MIT

package rubyfile

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// keyLine is the statement of the key block that names the file.
const keyLine = `config.ssh.private_key_path = File.expand_path("../vagrant_private_key", __FILE__)`

// keyedBox is the box Vagrantfile as "vagrant package" writes it with a key.
const keyedBox = rubyTemplate + `
Vagrant.configure("2") do |config|
  ` + keyLine + `
end
`

func TestParseBoxReadsTheKeyBlock(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "boxes", "a")
	path := filepath.Join(dir, "Vagrantfile")
	for name, src := range map[string]string{
		"as written": keyedBox,
		// Vagrant writes the template as text and appends in binary mode.
		"mixed line ends":  strings.ReplaceAll(rubyTemplate, "\n", "\r\n") + keyedBox[len(rubyTemplate):],
		"no final newline": strings.TrimRight(keyedBox, "\n"),
		"no comments":      packageTemplate + packageKeyBlock,
	} {
		t.Run(name, func(t *testing.T) {
			f, err := ParseBox(path, []byte(src))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(f.Includes, []string{"include/_Vagrantfile"}) || len(f.Configs) != 2 {
				t.Fatalf("got %+v", f)
			}
			mac, ok := f.Configs[0][0].(source.Setting)
			if !ok || !reflect.DeepEqual(mac.Path, []string{"vm", "base_mac"}) {
				t.Fatalf("first: %+v", f.Configs[0][0])
			}
			key, ok := f.Configs[1][0].(source.Setting)
			if !ok || !reflect.DeepEqual(key.Path, []string{"ssh", "private_key_path"}) ||
				key.Value.Kind != source.String || key.Value.Str != filepath.Join(dir, "vagrant_private_key") {
				t.Fatalf("second: %+v", f.Configs[1][0])
			}
		})
	}
}

func TestParseBoxStillReadsOtherFiles(t *testing.T) {
	for name, src := range map[string]string{
		"template without a key": rubyTemplate,
		"subset":                 "Vagrant.configure(\"2\") do |c|\n  c.vm.box = \"x\"\nend\n",
	} {
		if _, err := ParseBox("Vagrantfile", []byte(src)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A project Vagrantfile may not name a file beside itself this way.
func TestParseRefusesTheKeyBlock(t *testing.T) {
	if _, err := Parse("Vagrantfile", []byte(keyedBox)); err == nil {
		t.Fatal("Parse accepted the key block of a box")
	}
}

func TestParseBoxRefusesNearMisses(t *testing.T) {
	replace := func(old, with string) string {
		out := strings.Replace(keyedBox, old, with, 1)
		if out == keyedBox {
			t.Fatalf("%q is not in the box file", old)
		}
		return out
	}
	const name = `"../vagrant_private_key"`
	block := keyedBox[len(rubyTemplate):]
	for label, src := range map[string]string{
		"parent of the box":    replace(name, `"../../vagrant_private_key"`),
		"another file":         replace(name, `"../id_rsa"`),
		"leaves the box":       replace(name, `"../vagrant_private_key/../../x"`),
		"absolute path":        replace(name, `"/etc/passwd"`),
		"interpolation":        replace(name, `"../#{x}"`),
		"__dir__":              replace(keyLine, `config.ssh.private_key_path = File.expand_path("vagrant_private_key", __dir__)`),
		"another setting":      replace("config.ssh.private_key_path", "config.ssh.proxy_command"),
		"second statement":     replace(keyLine, keyLine+"\n  config.ssh.forward_agent = true"),
		"a call before":        replace(keyLine, "system(\"x\")\n  "+keyLine),
		"same line":            replace(keyLine, keyLine+`; system("x")`),
		"version 1":            replace(`configure("2")`, `configure("1")`),
		"statement after":      keyedBox + "system(\"x\")\n",
		"block twice":          keyedBox + block,
		"block alone":          block,
		"block first":          block + rubyTemplate,
		"block after other":    "Vagrant.configure(\"2\") do |c|\nend\n" + block,
		"changed template":     replace("File.exist?(include_vagrantfile)", "true"),
		"another include":      replace(`"../include/_Vagrantfile"`, `"../../_Vagrantfile"`),
		"interpolated address": replace(`"080027ABCDEF"`, `"#{x}"`),
	} {
		if f, err := ParseBox("Vagrantfile", []byte(src)); err == nil {
			t.Errorf("%s was accepted: %+v", label, f.Configs)
		}
	}
}
