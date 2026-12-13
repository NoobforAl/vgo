package validate

import (
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/command/project"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/test/fakes/harness"
)

// The types of the installed plugins reach the configuration of a command.
func TestPluginTypes(t *testing.T) {
	h := harness.New(t, file(`c.vm.box = "a"
c.vm.provision "greet", text: "x"
c.vm.synced_folder ".", "/data", type: "myfs"`))
	code, err := h.Run(Command())
	if code != 1 || err == nil || !strings.Contains(err.Error(), "greet") {
		t.Fatalf("without the plugin: %d %v", code, err)
	}
	h.PluginTypes = config.PluginTypes{Provisioners: []string{"greet"}, SyncedFolders: []string{"myfs"}}
	h.OK(Command())
	h.Expect("Vagrantfile validated successfully.")

	// --provision-with takes the type of a plugin, also one no machine uses.
	if err := project.CheckProvisionWith(nil, []string{"greet"}, h.PluginTypes.Provisioners); err != nil {
		t.Error(err)
	}
	if err := project.CheckProvisionWith(nil, []string{"greet"}, nil); err == nil {
		t.Error("a type that no plugin provides was accepted")
	}
}
