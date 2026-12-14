// Package heroku is the "heroku" push: it sends the current branch of a git
// repository to Heroku.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package heroku

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/push"
)

// Errors this package raises.
var (
	ErrGitNotFound = apperr.New("push_heroku_git_not_found",
		"The push needs git, and %{bin} was not found. Install git or set git_bin.")
	ErrNotARepository = apperr.New("push_heroku_not_a_repository",
		"The directory of the push is not a git repository:\n\n%{path}")
	ErrNoBranch = apperr.New("push_heroku_no_branch",
		"git named no current branch in %{path}. Check out a branch before pushing.\n\n%{output}")
	ErrAppName = apperr.New("push_heroku_app_name",
		"The name of the directory, %{app}, cannot be the name of a Heroku application.\n"+
			"Set app in the push definition.")
	ErrCommand = apperr.New("push_heroku_command",
		"A git command of the push ended with status %{status}:\n\n%{command}")
)

// Run pushes the current branch of the repository in cfg.Dir to the branch
// "master" of the Heroku remote, adding the remote first if it is missing.
func Run(ctx context.Context, env push.Env, cfg config.HerokuPush) error {
	bin := cfg.GitBin.V
	// A path is taken from the project, a bare name from PATH.
	if strings.ContainsAny(bin, `/\`) {
		bin = env.Path(bin)
	}
	git, err := env.Runner.LookPath(bin)
	if err != nil {
		return ErrGitNotFound.With("bin", cfg.GitBin.V).Wrap(err)
	}
	dir := env.Path(cfg.Dir.V)
	if _, err = os.Stat(filepath.Join(dir, ".git")); err != nil {
		return ErrNotARepository.With("path", dir).Wrap(err)
	}
	g := repository{env: env, git: git, dir: dir}

	head, err := g.output(ctx, "symbolic-ref", "HEAD")
	if err != nil {
		return err
	}
	branch := strings.TrimSpace(string(head.Stdout))
	if head.ExitCode != 0 || !strings.HasPrefix(branch, "refs/") {
		return ErrNoBranch.With("path", dir).With("output", strings.TrimSpace(string(head.Stderr)))
	}

	remotes, err := g.output(ctx, "remote")
	if err != nil {
		return err
	}
	if remotes.ExitCode != 0 {
		return g.failed(remotes.ExitCode, "remote")
	}
	if !slices.Contains(strings.Fields(string(remotes.Stdout)), cfg.Remote.V) {
		app, ok := cfg.App.Get()
		if !ok {
			app = filepath.Base(dir)
		}
		if !config.ValidAppName(app) {
			return ErrAppName.With("app", app)
		}
		// Heroku no longer takes git over SSH, which Vagrant used.
		url := "https://git.heroku.com/" + app + ".git"
		env.UI.Info("Adding the git remote " + cfg.Remote.V + ": " + url)
		if err = g.run(ctx, "remote", "add", cfg.Remote.V, url); err != nil {
			return err
		}
	}

	env.UI.Info("Pushing " + branch + " to " + cfg.Remote.V)
	return g.run(ctx, "push", cfg.Remote.V, branch+":master")
}

type repository struct {
	env      push.Env
	git, dir string
}

func (r repository) command(args []string) process.Command {
	return process.Command{Path: r.git, Args: append([]string{"-C", r.dir}, args...), Stdin: r.env.Stdin}
}

// output runs git and keeps what it prints.
func (r repository) output(ctx context.Context, args ...string) (process.Result, error) {
	c := r.command(args)
	c.Stdin = nil
	return r.env.Runner.Run(ctx, c) //nolint:wrapcheck // the runner names the program
}

// run runs git, showing what it prints.
func (r repository) run(ctx context.Context, args ...string) error {
	res, err := r.env.Stream(ctx, r.command(args))
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return r.failed(res.ExitCode, args...)
	}
	return nil
}

func (r repository) failed(status int, args ...string) error {
	return ErrCommand.With("status", status).With("command", "git "+strings.Join(args, " "))
}
