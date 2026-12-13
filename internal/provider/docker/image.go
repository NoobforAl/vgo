// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/jsonstream"
	"github.com/moby/moby/client"

	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/ui"
)

// image makes the image of the machine present and returns what a container is
// created from: the image of the configuration, or the one built of build_dir.
func (p *provider) image(ctx context.Context, api client.APIClient, u ui.UI) (string, error) {
	d := p.m.Config().VM.Docker
	if dir, ok := d.BuildDir.Get(); ok {
		return p.build(ctx, api, u, dir)
	}
	ref := d.Image.V
	if !d.Pull.V {
		_, err := api.ImageInspect(ctx, ref)
		if err == nil {
			return ref, nil
		}
		if !cerrdefs.IsNotFound(err) {
			return "", fmt.Errorf("look for the image %q: %w", ref, err)
		}
	}
	u.Info(fmt.Sprintf("Pulling image '%s'...", ref))
	response, err := api.ImagePull(ctx, ref, client.ImagePullOptions{})
	if err == nil {
		err = response.Wait(ctx)
		_ = response.Close()
	}
	if err != nil {
		return "", ErrPull.With("image", ref).With("reason", p.scrub(err.Error())).Wrap(err)
	}
	return ref, nil
}

func (p *provider) scrub(text string) string {
	if p.Scrubber != nil {
		return p.Scrubber.Scrub(text)
	}
	return text
}

// build makes the image of build_dir and remembers it. With build_args the
// docker program does it, else the classic builder of the engine.
func (p *provider) build(ctx context.Context, api client.APIClient, u ui.UI, configured string) (string, error) {
	dir, err := p.expand(configured)
	if err != nil {
		return "", err
	}
	d := p.m.Config().VM.Docker
	dockerfile := filepath.ToSlash(filepath.Clean(d.Dockerfile.Or("Dockerfile")))
	labels, err := p.labels()
	if err != nil {
		return "", err
	}
	// The labels say whose the image is, so that "destroy" removes no other.
	u.Info("Building the image from " + dir + "...")
	var id string
	if args := d.BuildArgs.V; len(args) > 0 {
		id, err = p.buildWithProgram(ctx, dir, d.Dockerfile.V, args, labels)
	} else {
		id, err = p.buildWithEngine(ctx, api, u, dir, dockerfile, labels)
	}
	if err != nil {
		return "", err
	}
	if _, err := api.ImageInspect(ctx, id); err != nil {
		return "", ErrBuild.With("dir", dir).With("reason",
			`the engine does not have the image that was built; add "--load" to build_args`).Wrap(err)
	}
	if err := p.write(imageFile, id); err != nil {
		return "", err
	}
	u.Detail("Image: " + short(strings.TrimPrefix(id, "sha256:")))
	return id, nil
}

var builtLine = regexp.MustCompile(`^Successfully built ([0-9a-f]+)`)

func (p *provider) buildWithEngine(ctx context.Context, api client.APIClient, u ui.UI,
	dir, dockerfile string, labels map[string]string,
) (string, error) {
	fail := func(reason string, cause error) (string, error) {
		if strings.Contains(reason, "BuildKit") {
			reason += "\nSet build_args, for example [\"--pull\"], and vgo builds with `docker build`, which uses BuildKit."
		}
		return "", ErrBuild.With("dir", dir).With("reason", p.scrub(reason)).Wrap(cause)
	}
	files, err := buildContext(dir, dockerfile, p.stateDirs(dir))
	if err != nil {
		return fail(err.Error(), err)
	}
	defer func() { _ = files.Close() }()

	res, err := api.ImageBuild(ctx, files, client.ImageBuildOptions{
		Dockerfile: dockerfile, Labels: labels, Remove: true, ForceRemove: true,
	})
	if err != nil {
		return fail(err.Error(), err)
	}
	defer func() { _ = res.Body.Close() }()

	var id, partial string
	decoder := json.NewDecoder(res.Body)
	for {
		var m jsonstream.Message
		switch err := decoder.Decode(&m); {
		case errors.Is(err, io.EOF):
			if id == "" {
				return fail("the engine did not name the image it built", nil)
			}
			return id, nil
		case err != nil:
			return fail("the answer of the engine broke off: "+err.Error(), err)
		}
		if m.Error != nil {
			return fail(m.Error.Message, m.Error)
		}
		if m.Aux != nil {
			var aux struct{ ID string }
			if json.Unmarshal(*m.Aux, &aux) == nil && aux.ID != "" {
				id = aux.ID
			}
		}
		lines := strings.Split(partial+m.Stream, "\n")
		partial = lines[len(lines)-1]
		for _, line := range lines[:len(lines)-1] {
			if found := builtLine.FindStringSubmatch(line); found != nil && id == "" {
				id = found[1]
			}
			if line != "" {
				u.Detail(p.scrub(line))
			}
		}
	}
}

// program returns the docker program.
func (p *provider) program() (string, error) {
	path, err := p.Runner.LookPath("docker")
	if err != nil {
		return "", ErrProgramMissing.With("reason", err.Error()).Wrap(err)
	}
	return path, nil
}

// runProgram runs docker and returns what it wrote to its output.
func (p *provider) runProgram(ctx context.Context, args ...string) (string, error) {
	path, err := p.program()
	if err != nil {
		return "", err
	}
	subcommand := ""
	if len(args) > 0 {
		subcommand = args[0]
	}
	res, err := p.Runner.Run(ctx, process.Command{Path: path, Args: args})
	if err != nil {
		return "", fmt.Errorf("run docker %s: %w", subcommand, err)
	}
	if res.ExitCode != 0 {
		return "", ErrProgram.With("command", subcommand).With("code", res.ExitCode).
			With("output", p.scrub(tail(string(res.Stderr)+string(res.Stdout), 20)))
	}
	return strings.TrimSpace(string(res.Stdout)), nil
}

func (p *provider) buildWithProgram(ctx context.Context, dir, dockerfile string,
	extra []string, labels map[string]string,
) (string, error) {
	tmp, err := p.Home.Ensure("tmp")
	if err != nil {
		return "", fmt.Errorf("make a temporary directory: %w", err)
	}
	work, err := os.MkdirTemp(tmp, "docker-build-")
	if err != nil {
		return "", fmt.Errorf("make a temporary directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(work) }()
	idFile := filepath.Join(work, "id")

	args := []string{"build", "--iidfile", idFile}
	for _, k := range []string{labelMachine, labelOwner, labelProject} {
		args = append(args, "--label", k+"="+labels[k])
	}
	if dockerfile != "" {
		args = append(args, "--file", filepath.Join(dir, filepath.FromSlash(dockerfile)))
	}
	args = append(args, extra...)
	args = append(args, dir)
	if _, err = p.runProgram(ctx, args...); err != nil {
		return "", ErrBuild.With("dir", dir).With("reason", err.Error()).Wrap(err)
	}
	data, err := os.ReadFile(idFile)
	id := strings.TrimSpace(string(data))
	if err != nil || id == "" {
		return "", ErrBuild.With("dir", dir).With("reason", "docker build did not name the image it built")
	}
	return id, nil
}

// removeImage removes an image vgo built for this machine. One that is in use
// stays, and the user is told.
func (p *provider) removeImage(ctx context.Context, api client.APIClient, u ui.UI, id string) error {
	if id == "" {
		return nil
	}
	info, err := api.ImageInspect(ctx, id)
	if cerrdefs.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("look for the image vgo built: %w", err)
	}
	token, err := p.read(ownerFile)
	if err != nil {
		return err
	}
	if token == "" || info.Config == nil || info.Config.Labels[labelOwner] != token {
		return nil
	}
	u.Info("Removing built image...")
	switch _, err := api.ImageRemove(ctx, id, client.ImageRemoveOptions{PruneChildren: true}); {
	case err == nil || cerrdefs.IsNotFound(err):
		return nil
	case cerrdefs.IsConflict(err):
		u.Warn(fmt.Sprintf("The image %s is in use and was not removed.", short(strings.TrimPrefix(id, "sha256:"))))
		return nil
	default:
		return fmt.Errorf("remove the image vgo built: %w", err)
	}
}

// tail returns the last n lines of a text.
func tail(text string, n int) string {
	lines := strings.Split(strings.TrimRight(text, "\r\n"), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

// stateDirs returns the directories of vgo and Vagrant inside dir, which hold
// private keys and never belong in an image.
func (p *provider) stateDirs(dir string) []string {
	// The data directory is <dot directory>/machines/<name>/<provider>.
	candidates := []string{
		filepath.Dir(filepath.Dir(filepath.Dir(p.m.Data().Dir()))),
		filepath.Join(p.m.ProjectDir(), ".vgo"),
		filepath.Join(p.m.ProjectDir(), ".vagrant"),
	}
	var out []string
	for _, c := range candidates {
		rel, err := filepath.Rel(dir, c)
		if err != nil || rel == "." || !filepath.IsLocal(rel) {
			continue
		}
		if rel = filepath.ToSlash(rel); !slices.Contains(out, rel) {
			out = append(out, rel)
		}
	}
	return out
}
