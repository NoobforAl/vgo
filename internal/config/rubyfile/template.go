// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package rubyfile

import (
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// packageTemplate is the code of templates/package_Vagrantfile.erb, the file
// that "vagrant package" writes into a box. It is version 1 syntax with Ruby
// outside the subset, so it is recognised as a whole.
const packageTemplate = `Vagrant::Config.run do |config|
  config.vm.base_mac = "MAC"
end

include_vagrantfile = File.expand_path("../include/_Vagrantfile", __FILE__)
load include_vagrantfile if File.exist?(include_vagrantfile)
`

// packageInclude is the file the template loads, relative to the box file.
const packageInclude = "include/_Vagrantfile"

// PackageKeyFile is the private key of the machine in a packaged box, beside the
// Vagrantfile of the box.
const PackageKeyFile = "vagrant_private_key"

// packageKeyBlock is the code "vagrant package" appends to the template when the
// box carries the key of the machine. It is outside the subset too.
const packageKeyBlock = `
Vagrant.configure("2") do |config|
  config.ssh.private_key_path = File.expand_path("../` + PackageKeyFile + `", __FILE__)
end
`

// ParseBox reads the Vagrantfile inside a box. It is Parse, and also accepts the
// package template followed by the block for the key of the box, which only a
// box may hold: it names a file beside itself, and nothing else.
func ParseBox(path string, src []byte) (*source.File, error) {
	if file, ok := keyedTemplate(path, src); ok {
		return file, nil
	}
	return Parse(path, src)
}

// keyedTemplate reports true when src is the package template with the key block
// after it.
func keyedTemplate(path string, src []byte) (*source.File, bool) {
	if len(src) > maxSize {
		return nil, false
	}
	text := strings.ReplaceAll(strings.TrimPrefix(string(src), "\ufeff"), "\r\n", "\n")
	if !utf8.ValidString(text) {
		return nil, false
	}
	toks, err := lex(path, text)
	if err != nil {
		return nil, false
	}
	p := &parser{path: path, toks: toks, file: &source.File{Path: path}}
	mac, ok := p.matches(packageTemplate + packageKeyBlock)
	if !ok {
		return nil, false
	}
	p.templateResult(mac)
	at := p.file.Configs[0][0].(source.Setting).Pos
	p.file.Configs = append(p.file.Configs, []source.Node{source.Setting{
		Path:  []string{"ssh", "private_key_path"},
		Value: source.Value{Kind: source.String, Str: filepath.Join(filepath.Dir(path), PackageKeyFile), Pos: at},
		Pos:   at,
	}})
	return p.file, true
}

// boxTemplate fills in the result and reports true when the file is the package
// template, ignoring comments and layout within lines.
func (p *parser) boxTemplate() bool {
	mac, ok := p.matches(packageTemplate)
	if ok {
		p.templateResult(mac)
	}
	return ok
}

// matches reports whether the file is the code, ignoring comments and layout
// within lines, and returns the string that stands where the code has "MAC".
func (p *parser) matches(code string) (mac token, ok bool) {
	want, err := lex("", code)
	if err != nil {
		return token{}, false
	}
	// A leading comment leaves no token, but a missing final newline does.
	got := p.toks
	if n := len(got); n > 1 && got[n-2].kind != tNewline {
		want = append(want[:len(want)-2], want[len(want)-1])
	}
	if len(got) != len(want) {
		return token{}, false
	}
	for i, w := range want {
		g := got[i]
		if g.kind != w.kind || g.bad != "" {
			return token{}, false
		}
		if w.kind == tString && w.text == "MAC" {
			mac = g
			continue
		}
		if g.text != w.text {
			return token{}, false
		}
	}
	return mac, true
}

// templateResult records what the package template sets and loads.
func (p *parser) templateResult(mac token) {
	p.file.Configs = [][]source.Node{{source.Setting{
		Path:  []string{"vm", "base_mac"},
		Value: source.Value{Kind: source.String, Str: mac.text, Pos: p.pos(mac)},
		Pos:   p.pos(mac),
	}}}
	p.file.Includes = []string{packageInclude}
}
