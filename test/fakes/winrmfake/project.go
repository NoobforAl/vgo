// SPDX-License-Identifier: MIT

package winrmfake

import (
	"context"
	"sync"

	"github.com/NoobforAl/vgo/internal/process"
)

// Vagrantfile is a project of one Windows machine that the endpoint takes, with
// the lines added.
func Vagrantfile(lines string) string {
	return "Vagrant.configure(\"2\") do |c|\n  c.vm.box = \"b\"\n  c.vm.communicator = \"winrm\"\n" +
		"  c.winrm.transport = :plaintext\n" + lines + "\nend\n"
}

// Recorder is a process.Runner that records the programs it is asked for and
// runs none. Every program is found.
type Recorder struct {
	mu    sync.Mutex
	calls []process.Command
	// Exit is the status each program ends with.
	Exit int
}

// LookPath returns the name itself.
func (r *Recorder) LookPath(name string) (string, error) { return name, nil }

// Run records the command.
func (r *Recorder) Run(_ context.Context, c process.Command) (process.Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, c)
	return process.Result{ExitCode: r.Exit}, nil
}

// Calls returns the commands run so far.
func (r *Recorder) Calls() []process.Command {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]process.Command(nil), r.calls...)
}
