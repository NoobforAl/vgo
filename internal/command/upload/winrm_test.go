package upload

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/communicator/ssh"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/guest"
	"github.com/NoobforAl/vgo/test/fakes/harness"
	"github.com/NoobforAl/vgo/test/fakes/winrmfake"
)

// A Windows machine is reached with WinRM, whatever connects the others.
func TestUploadToWindows(t *testing.T) {
	server := winrmfake.Start(t, winrmfake.Options{
		User: "vagrant", Password: "vagrant",
		Handler: func(context.Context, winrmfake.Command) winrmfake.Result {
			return winrmfake.Result{Stdout: "vgo-ok 1\r\n"}
		},
	})
	h := harness.New(t, winrmfake.Vagrantfile(""))
	h.World.SetPorts(core.ForwardedPort{Guest: 5985, Host: server.Port})
	h.OK(up.Command(h.Registry))
	source := h.Write("a.txt", "one")

	h.OK(Command(h.Registry, ssh.Connect, guest.Detect), source, `C:\tmp\a.txt`)
	h.Expect("Upload has completed successfully!", "Destination: C:/tmp/a.txt")
	commands := server.Commands()
	if len(commands) != 1 || !strings.Contains(string(commands[0].Stdin), "\r\nF") {
		t.Errorf("ran %+v", commands)
	}

	for _, flag := range []string{"--temporary", "--compress"} {
		if _, err := h.Run(Command(h.Registry, ssh.Connect, guest.Detect), flag, source); !errors.Is(err, errNeedsPOSIX) {
			t.Errorf("%s: %v", flag, err)
		}
	}
	if len(server.Commands()) != 1 {
		t.Errorf("ran %d commands", len(server.Commands()))
	}
}
