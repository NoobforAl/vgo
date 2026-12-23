package libvirt

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/process"
)

const virshName = "virsh"

// virsh runs the command line client of libvirt. No shell is involved, options
// are written as "--name=value" so that no value is read as an option, and what
// describes a machine, a network or a disk is XML on standard input.
type virsh struct {
	runner process.Runner
	path   string
	uri    string
}

// virsh finds the program and says which libvirt it is to talk to.
func (b *backend) virsh(uri string) (virsh, error) {
	path, err := b.Runner.LookPath(virshName)
	if err != nil {
		return virsh{}, ErrNoVirsh.Wrap(err)
	}
	return virsh{runner: b.Runner, path: path, uri: uri}, nil
}

// arg writes one option with its value.
func arg(name, value string) string { return "--" + name + "=" + value }

// commandName is the command of virsh, for messages.
func commandName(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

// run runs one command of virsh and returns what it printed.
func (v virsh) run(ctx context.Context, stdin []byte, args ...string) (string, error) {
	res, err := v.try(ctx, stdin, args...)
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", ErrVirsh.With("command", commandName(args)).With("message", said(res))
	}
	return string(res.Stdout), nil
}

func (v virsh) try(ctx context.Context, stdin []byte, args ...string) (process.Result, error) {
	c := process.Command{
		Path: v.path, Args: append([]string{"--quiet", "--connect", v.uri}, args...),
		// Its words are read below.
		Env: []string{"LC_ALL=C", "LANGUAGE=C"},
		// An interrupt lets vgo finish what it is doing with libvirt. Without
		// the right to use libvirt, virsh would ask for a password on the
		// terminal, where a shielded program waits without end.
		NoTerminal: true,
	}
	if stdin != nil {
		c.Stdin = bytes.NewReader(stdin)
	}
	res, err := v.runner.Run(ctx, c)
	if err != nil {
		return res, fmt.Errorf("run virsh %s: %w", commandName(args), err)
	}
	return res, nil
}

// said is why virsh failed, in its own words.
func said(res process.Result) string {
	text := strings.TrimSpace(string(res.Stderr))
	if text == "" {
		text = fmt.Sprintf("virsh ended with status %d and gave no reason", res.ExitCode)
	}
	const most = 2000
	if len(text) > most {
		text = text[:most] + " ..."
	}
	return text
}

// lines runs a command that prints one item a line.
func (v virsh) lines(ctx context.Context, args ...string) ([]string, error) {
	out, err := v.run(ctx, nil, args...)
	if err != nil {
		return nil, err
	}
	var items []string
	for line := range strings.Lines(out) {
		if line = strings.TrimRight(line, "\r\n"); line != "" {
			items = append(items, line)
		}
	}
	return items, nil
}

// read runs a command that prints XML and decodes it into out.
func (v virsh) read(ctx context.Context, out any, args ...string) error {
	text, err := v.run(ctx, nil, args...)
	if err != nil {
		return err
	}
	if err := xml.Unmarshal([]byte(text), out); err != nil {
		return ErrVirsh.With("command", commandName(args)).With("message", "its answer cannot be read").Wrap(err)
	}
	return nil
}

// define hands XML to a command that takes a file.
func (v virsh) define(ctx context.Context, what any, args ...string) error {
	data, err := xml.MarshalIndent(what, "", "  ")
	if err != nil {
		return fmt.Errorf("describe it for libvirt: %w", err)
	}
	_, err = v.run(ctx, data, append(args, arg("file", "/dev/stdin"))...)
	return err
}

// domains returns the UUIDs of all machines of libvirt.
func (v virsh) domains(ctx context.Context) ([]string, error) {
	found, err := v.lines(ctx, "list", "--all", "--uuid")
	if err != nil {
		return nil, fmt.Errorf("list the machines of libvirt: %w", err)
	}
	for i := range found {
		found[i] = strings.TrimSpace(found[i])
	}
	return found, nil
}

// domain describes one machine as it will be the next time it starts.
func (v virsh) domain(ctx context.Context, uuid string) (domainView, error) {
	var out domainView
	if err := v.read(ctx, &out, "dumpxml", arg("domain", uuid), "--inactive"); err != nil {
		return out, fmt.Errorf("read the machine %s: %w", uuid, err)
	}
	return out, nil
}

// has reports whether libvirt has the machine.
func (v virsh) has(ctx context.Context, uuid string) (bool, error) {
	all, err := v.domains(ctx)
	return slices.Contains(all, uuid), err
}

// power runs a command that only names the machine.
func (v virsh) power(ctx context.Context, command, uuid string, options ...string) error {
	_, err := v.run(ctx, nil, append([]string{command, arg("domain", uuid)}, options...)...)
	return err
}
