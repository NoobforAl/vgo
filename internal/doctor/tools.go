package doctor

import (
	"context"
	"strings"

	"github.com/NoobforAl/vgo/internal/process"
)

const dockerFormat = "{{.Server.Version}}"

// checkDocker reports on the Docker CLI and then on the daemon it talks to.
func (d Doctor) checkDocker(ctx context.Context, h *host) (cli, daemon Result) {
	cli = Result{ID: "docker-cli", Status: Warn}
	daemon = Result{ID: "docker-daemon", Status: Skip, Message: "needs the Docker CLI"}
	path, err := d.Runner.LookPath("docker")
	if err != nil {
		cli.Message = "the Docker CLI was not found"
		cli.Fix = d.installFix("docker", "install Docker Engine with your package manager")
		return cli, daemon
	}

	version, err := d.output(ctx, process.Command{Path: path, Args: []string{"--version"}})
	if err != nil || version == "" {
		h.docker = unknown
		cli.Message = "could not run " + path
		if err != nil {
			cli.Message += ": " + err.Error()
		}
		cli.Fix = "reinstall Docker"
	} else {
		cli.Status = OK
		cli.Message = firstLine(version)
	}

	daemon.Status = Warn
	server, err := d.output(ctx, process.Command{Path: path, Args: []string{"version", "--format", dockerFormat}})
	if err != nil || server == "" {
		h.docker = unavailable
		daemon.Message = "the Docker daemon did not answer"
		if err != nil {
			daemon.Message += ": " + err.Error()
			if err.Error() == "timed out" {
				h.docker = unknown
			}
		}
		if d.Platform.OS == "linux" {
			daemon.Fix = "start it (\"sudo systemctl start docker\") and check that your user may use it"
		} else {
			daemon.Fix = "start Docker Desktop"
		}
		return cli, daemon
	}
	h.docker = available
	daemon.Status = OK
	daemon.Message = "Docker daemon " + server
	return cli, daemon
}

// tool checks an optional program by asking for its version.
func (d Doctor) tool(ctx context.Context, id, name, versionArg, fix string) Result {
	r := Result{ID: id, Status: Warn, Fix: fix}
	path, err := d.Runner.LookPath(name)
	if err != nil {
		r.Message = name + " was not found"
		return r
	}
	res, err := d.run(ctx, process.Command{Path: path, Args: []string{versionArg}})
	// ssh writes its version to standard error.
	line := firstLine(string(res.Stdout))
	if line == "" {
		line = firstLine(string(res.Stderr))
	}
	switch {
	case err != nil:
		r.Message = "could not run " + path + ": " + err.Error()
	case res.ExitCode != 0 || line == "":
		r.Message = path + " did not report a version"
	default:
		return Result{ID: id, Status: OK, Message: strings.TrimSpace(line)}
	}
	return r
}

func (d Doctor) checkSSH(ctx context.Context) Result {
	return d.tool(ctx, "ssh", "ssh", "-V", d.installFix("openssh", "install the OpenSSH client with your package manager"))
}

func (d Doctor) checkRsync(ctx context.Context) Result {
	fix := "install rsync with your package manager"
	if d.Platform.OS == "windows" {
		fix = "install rsync (for example through MSYS2) if you use rsync synced folders"
	}
	return d.tool(ctx, "rsync", "rsync", "--version", fix)
}

// checkGo never fails: Go is only needed to write plugins.
func (d Doctor) checkGo(ctx context.Context) Result {
	r := Result{ID: "go", Status: Warn, Fix: "only needed to write plugins: install Go from https://go.dev/dl/"}
	path, err := d.Runner.LookPath("go")
	if err != nil {
		r.Message = "the Go toolchain was not found"
		return r
	}
	// GOTOOLCHAIN=local stops go from downloading another toolchain because of a
	// go.mod in the working directory.
	version, err := d.output(ctx, process.Command{Path: path, Args: []string{"version"}, Env: []string{"GOTOOLCHAIN=local"}})
	if err != nil || version == "" {
		r.Message = "could not get the Go version"
		if err != nil {
			r.Message += ": " + err.Error()
		}
		return r
	}
	return Result{ID: "go", Status: OK, Message: firstLine(version)}
}
