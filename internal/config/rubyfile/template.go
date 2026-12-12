// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package rubyfile

import "github.com/NoobforAl/vgo/internal/config/source"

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

// boxTemplate fills in the result and reports true when the file is the package
// template, ignoring comments and layout within lines.
func (p *parser) boxTemplate() bool {
	want, err := lex("", packageTemplate)
	if err != nil {
		return false
	}
	// A leading comment leaves no token, but a missing final newline does.
	got := p.toks
	if n := len(got); n > 1 && got[n-2].kind != tNewline {
		want = append(want[:len(want)-2], want[len(want)-1])
	}
	if len(got) != len(want) {
		return false
	}
	var mac token
	for i, w := range want {
		g := got[i]
		if g.kind != w.kind || g.bad != "" {
			return false
		}
		if w.kind == tString && w.text == "MAC" {
			mac = g
			continue
		}
		if g.text != w.text {
			return false
		}
	}
	p.file.Configs = [][]source.Node{{source.Setting{
		Path:  []string{"vm", "base_mac"},
		Value: source.Value{Kind: source.String, Str: mac.text, Pos: p.pos(mac)},
		Pos:   p.pos(mac),
	}}}
	p.file.Includes = []string{packageInclude}
	return true
}
