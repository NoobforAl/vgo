// SPDX-License-Identifier: MIT

package rubyfile

import (
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// A libvirt block often has code vgo cannot read. The rest of it still counts,
// and what was left out is kept, for when the provider is used.
func TestLibvirtBlockIsReadAsFarAsPossible(t *testing.T) {
	text := `Vagrant.configure("2") do |config|
  config.vm.provider :libvirt do |v, override|
    v.memory = 2048
    if Vagrant.version?(">= 2.0")
      v.video_type = "vga"
    end
    v.channel :type => "unix", :target_name => "x"
    v.cpus = 2
  end
  config.vm.hostname = "after"
end`
	file, err := Parse("Vagrantfile", []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	var block *source.Block
	after := false
	for _, n := range file.Configs[0] {
		switch n := n.(type) {
		case source.Call:
			if n.Block != nil {
				block = n.Block
			}
		case source.Setting:
			after = after || strings.Join(n.Path, ".") == "vm.hostname"
		}
	}
	if block == nil || !after {
		t.Fatalf("read %+v", file.Configs)
	}
	if len(block.Unread) != 1 || block.Unread[0].Pos.Line != 4 {
		t.Errorf("unread %+v", block.Unread)
	}
	var names []string
	for _, n := range block.Body {
		switch n := n.(type) {
		case source.Setting:
			names = append(names, strings.Join(n.Path, "."))
		case source.Call:
			names = append(names, strings.Join(n.Path, ".")+"()")
		}
	}
	if got := strings.Join(names, " "); got != "memory channel() cpus" {
		t.Errorf("read %q", got)
	}
}
