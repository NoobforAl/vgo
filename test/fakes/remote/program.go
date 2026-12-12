package remote

import (
	"context"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"

	"github.com/NoobforAl/vgo/internal/process"
)

// Programs is a process.Runner that knows which programs exist and records the
// runs. "rsync --version" answers with Version.
type Programs struct {
	// Missing lists the programs that LookPath does not find.
	Missing []string
	// Version is the version rsync says it has; empty means 3.2.7.
	Version string
	// Run answers any other run. Nil answers with status 0.
	Answer func(c process.Command) (process.Result, error)

	mu   sync.Mutex
	runs []process.Command
}

var _ process.Runner = (*Programs)(nil)

// LookPath returns "/bin/<name>" for a program that is not missing.
func (p *Programs) LookPath(name string) (string, error) {
	base := name[strings.LastIndexAny(name, `/\`)+1:]
	if slices.Contains(p.Missing, base) {
		return "", fmt.Errorf("%s: %w", name, fs.ErrNotExist)
	}
	return "/bin/" + base, nil
}

// Run records the command.
func (p *Programs) Run(_ context.Context, c process.Command) (process.Result, error) {
	if slices.Equal(c.Args, []string{"--version"}) {
		version := p.Version
		if version == "" {
			version = "3.2.7"
		}
		return process.Result{Stdout: []byte("rsync  version " + version + "  protocol version 31\n")}, nil
	}
	p.mu.Lock()
	p.runs = append(p.runs, c)
	p.mu.Unlock()
	if p.Answer != nil {
		return p.Answer(c)
	}
	return process.Result{}, nil
}

// Runs returns the runs other than the questions for a version.
func (p *Programs) Runs() []process.Command {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.runs)
}
