package main

import (
	"fmt"
	"path/filepath"

	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/destroy"
	"github.com/NoobforAl/vgo/internal/command/dockerexec"
	"github.com/NoobforAl/vgo/internal/command/dockerlogs"
	"github.com/NoobforAl/vgo/internal/command/dockerrun"
	"github.com/NoobforAl/vgo/internal/command/globalstatus"
	"github.com/NoobforAl/vgo/internal/command/halt"
	"github.com/NoobforAl/vgo/internal/command/initcmd"
	"github.com/NoobforAl/vgo/internal/command/packagecmd"
	"github.com/NoobforAl/vgo/internal/command/port"
	"github.com/NoobforAl/vgo/internal/command/powershell"
	"github.com/NoobforAl/vgo/internal/command/provider"
	provisioncmd "github.com/NoobforAl/vgo/internal/command/provision"
	"github.com/NoobforAl/vgo/internal/command/rdp"
	"github.com/NoobforAl/vgo/internal/command/reload"
	"github.com/NoobforAl/vgo/internal/command/resume"
	"github.com/NoobforAl/vgo/internal/command/rsync"
	"github.com/NoobforAl/vgo/internal/command/rsyncauto"
	"github.com/NoobforAl/vgo/internal/command/snapshot"
	sshcmd "github.com/NoobforAl/vgo/internal/command/ssh"
	"github.com/NoobforAl/vgo/internal/command/sshconfig"
	"github.com/NoobforAl/vgo/internal/command/status"
	"github.com/NoobforAl/vgo/internal/command/suspend"
	"github.com/NoobforAl/vgo/internal/command/up"
	"github.com/NoobforAl/vgo/internal/command/upload"
	winrmcmd "github.com/NoobforAl/vgo/internal/command/winrm"
	"github.com/NoobforAl/vgo/internal/communicator/ssh"
	"github.com/NoobforAl/vgo/internal/communicator/winrm"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/download"
	"github.com/NoobforAl/vgo/internal/guest"
	"github.com/NoobforAl/vgo/internal/keys"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/plugin"
	"github.com/NoobforAl/vgo/internal/pluginstore"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/provider/docker"
	"github.com/NoobforAl/vgo/internal/provider/hyperv"
	"github.com/NoobforAl/vgo/internal/provider/virtualbox"
	"github.com/NoobforAl/vgo/internal/provision"
	"github.com/NoobforAl/vgo/internal/secrets"
	"github.com/NoobforAl/vgo/internal/state"
	"github.com/NoobforAl/vgo/internal/syncedfolder"
	"github.com/NoobforAl/vgo/internal/ui"
)

// registry holds the built-in providers. warn reports what a download has to
// say. plugins is where the types that installed plugins add come from.
func registry(host platform.Platform, scrubber *secrets.Scrubber, progress ui.Progress,
	warn func(string), plugins *pluginstore.Store,
) (*plugin.Registry, error) {
	r := &plugin.Registry{}
	home, err := state.NewHome(host)
	if err != nil {
		// Every command that needs a provider looks for the home first and
		// says why there is none.
		return r, nil //nolint:nilerr // reported by the command
	}
	manager := download.New(download.Options{
		Dir:      filepath.Join(home.Dir(), "tmp"),
		Progress: progress,
		Notify:   warn,
	})
	boxes := box.New(box.Options{Home: home, Platform: host, Fetcher: manager, Progress: progress})
	insecureKeys := func() ([]string, error) { return keys.Insecure(home) }
	folders := syncedfolder.New(syncedfolder.Options{Platform: host, Runner: process.Exec{}, Plugins: plugins})
	provisioning := provision.New(provision.Options{
		Platform: host, Fetcher: manager, Scrubber: scrubber, Plugins: plugins,
		// For the ansible provisioner, which runs on this computer.
		Runner: process.Exec{},
	})

	for _, d := range []core.ProviderDescriptor{
		virtualbox.Descriptor(virtualbox.Options{
			Platform: host, Runner: process.Exec{}, Home: home, Boxes: boxes, Progress: progress, Scrubber: scrubber,
			Connect: ssh.Connect, DetectGuest: guest.Detect, SecureAccess: ssh.SecureAccess,
			InsecureKeys: insecureKeys, Folders: folders, Provisioning: provisioning,
			ConnectWinRM: winrm.Connect,
		}),
		docker.Descriptor(docker.Options{
			Platform: host, Runner: process.Exec{}, Home: home, Progress: progress, Scrubber: scrubber,
			Connect: ssh.Connect, DetectGuest: guest.Detect, SecureAccess: ssh.SecureAccess,
			InsecureKeys: insecureKeys, Provisioning: provisioning,
		}),
		hyperv.Descriptor(hyperv.Options{
			Platform: host, Runner: process.Exec{}, Home: home, Boxes: boxes, Progress: progress,
			Connect: ssh.Connect, DetectGuest: guest.Detect, SecureAccess: ssh.SecureAccess,
			InsecureKeys: insecureKeys, Folders: folders, Provisioning: provisioning,
		}),
	} {
		if err := r.RegisterProvider(d); err != nil {
			return nil, fmt.Errorf("register the providers: %w", err)
		}
	}
	return r, nil
}

// machineCommands are the commands that work on the machines of a project.
func machineCommands(r *plugin.Registry) []cli.Command {
	return []cli.Command{
		initcmd.Command(), up.Command(r), halt.Command(r), destroy.Command(r),
		status.Command(r), sshcmd.Command(r), sshconfig.Command(r), provider.Command(r),
		provisioncmd.Command(r), upload.Command(r, ssh.Connect, guest.Detect),
		rsync.Command(r, ssh.Connect, guest.Detect), rsyncauto.Command(r, ssh.Connect, guest.Detect),
		reload.Command(r), suspend.Command(r), resume.Command(r), snapshot.Command(r),
		port.Command(r), globalstatus.Command(r), packagecmd.Command(r),
		dockerexec.Command(r), dockerlogs.Command(r), dockerrun.Command(r),
		winrmcmd.Command(r), winrmcmd.ConfigCommand(r), powershell.Command(r), rdp.Command(r, ssh.Connect),
	}
}
