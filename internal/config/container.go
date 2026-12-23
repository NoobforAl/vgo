// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"errors"
	"slices"
	"strings"
	"unicode"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// Container configures the docker and podman provisioners, which do the same
// with another program.
type Container struct {
	Images     []string // to pull, each once, in the order first named
	Builds     []ContainerBuild
	Containers []ContainerRun // in the order first named
	Kubic      Value[bool]    // podman only; true is refused
}

// ContainerBuild is one image to build in the machine.
type ContainerBuild struct {
	Path string   // of the build context, in the machine
	Args []string // of "build", one word each
	Pos  source.Pos
}

// ContainerRun is one container to keep running in the machine.
type ContainerRun struct {
	Name           string
	Image          Value[string]   // the name when not set
	Cmd            Value[[]string] // one word each
	Args           Value[[]string] // of "run", one word each
	Restart        Value[string]   // "always" when not set; empty means no --restart
	AutoAssignName Value[bool]     // whether --name is given
	Daemonize      Value[bool]
	Pos            source.Pos
}

func isContainer(kind string) bool { return kind == "docker" || kind == "podman" }

// readWords reads one string that is split like a shell does, or a list of
// words.
func readWords(v source.Value) ([]string, error) {
	switch v.Kind {
	case source.String:
		return shellWords(v.Str)
	case source.List:
		out, err := readTexts(v)
		if err == nil && slices.ContainsFunc(out, func(s string) bool { return strings.ContainsRune(s, 0) }) {
			err = errors.New("a NUL character is not accepted")
		}
		return out, err
	case source.Null, source.Bool, source.Int, source.Float, source.Symbol, source.Map, source.Range:
	}
	return nil, wrongKind("a string or a list of strings", v)
}

func readRestart(v source.Value) (string, error) {
	if v.Kind == source.Bool && !v.Bool {
		return "", nil
	}
	if v.Kind != source.String && v.Kind != source.Symbol {
		return "", wrongKind("a restart policy or false", v)
	}
	return v.Str, nil
}

var containerRunFields = fields[ContainerRun]{
	key("image", func(r *ContainerRun) *Value[string] { return &r.Image }, readName),
	key("cmd", func(r *ContainerRun) *Value[[]string] { return &r.Cmd }, readWords),
	key("args", func(r *ContainerRun) *Value[[]string] { return &r.Args }, readWords),
	key("restart", func(r *ContainerRun) *Value[string] { return &r.Restart }, readRestart),
	key("auto_assign_name", func(r *ContainerRun) *Value[bool] { return &r.AutoAssignName }, readBool),
	key("daemonize", func(r *ContainerRun) *Value[bool] { return &r.Daemonize }, readBool),
}

var containerBuildFields = fields[ContainerBuild]{
	{
		name: "args",
		set: func(b *ContainerBuild, v source.Value, _ source.Pos) error {
			if v.Kind == source.Null {
				b.Args = nil
				return nil
			}
			args, err := readWords(v)
			b.Args = args
			return err
		},
		merge: func(dst, src *ContainerBuild) { dst.Args = src.Args },
	},
}

// containerOption reads a setting of a docker or podman provisioner.
func (d *decoder) containerOption(p *Provisioner, e source.Entry) {
	scope := p.Type
	switch {
	case e.Key == "images" || e.Key == "pull_images":
		var names []string
		if e.Value.Kind != source.Null {
			var err error
			if names, err = readNames(e.Value); err != nil {
				d.errorf(e.Pos, "%s.%s: %v", scope, e.Key, err)
				return
			}
		}
		// As in Vagrant, "images =" replaces and "pull_images" adds.
		if e.Key == "images" {
			p.Container.Images = nil
		}
		d.addImages(p, e.Pos, names)
	case e.Key == "kubic" && scope == "podman":
		kubic, err := readBool(e.Value)
		switch {
		case e.Value.Kind == source.Null:
		case err != nil:
			d.errorf(e.Pos, "%s.%s: %v", scope, e.Key, err)
			return
		case kubic:
			d.missingf(e.Pos, "podman.kubic is not implemented yet: the Kubic repository that Vagrant installs from "+
				"is not maintained any more")
			return
		}
		p.Container.Kubic = set(false, e.Pos)
	case e.Key == "run" || e.Key == "build_image":
		d.errorf(e.Pos, "%s.%s is a method: write %s \"NAME\", ... in Ruby or %s \"NAME\" { ... } in HCL",
			scope, e.Key, e.Key, e.Key)
	case strings.HasPrefix(e.Key, "post_install_provision"):
		d.missingf(e.Pos, "%s.%s is not implemented yet; add another provisioner after this one", scope, e.Key)
	default:
		accepted := "images"
		if scope == "podman" {
			accepted += ", kubic"
		}
		d.errorf(e.Pos, "unknown key %q in %s; accepted: %s, and the methods pull_images, build_image and run",
			e.Key, scope, accepted)
	}
}

// addImages keeps the images to pull, refusing a name that docker or podman
// would read as something else.
func (d *decoder) addImages(p *Provisioner, pos source.Pos, names []string) {
	for _, name := range names {
		if why := argumentProblem(name); why != "" {
			d.errorf(pos, "%s: the image %q %s", p.Type, name, why)
			continue
		}
		p.Container.addImages(name)
	}
}

func (c *Container) addImages(names ...string) {
	for _, name := range names {
		if !slices.Contains(c.Images, name) {
			c.Images = append(c.Images, name)
		}
	}
}

// containerCall reads pull_images, build_image or run.
func (d *decoder) containerCall(p *Provisioner, c source.Call) {
	scope := p.Type
	method := strings.Join(c.Path, ".")
	d.noBlock(c)
	switch {
	case method == "pull_images":
		if len(c.Kwargs) > 0 {
			d.errorf(c.Kwargs[0].Pos, "%s.pull_images takes names of images only", scope)
		}
		for _, a := range c.Args {
			names, err := readNames(a)
			if err != nil {
				d.errorf(c.Pos, "%s.pull_images: %v", scope, err)
				return
			}
			d.addImages(p, c.Pos, names)
		}
	case method == "build_image" || method == "run":
		what := "the path of the build context"
		if method == "run" {
			what = "the name of the container"
		}
		if len(c.Args) != 1 {
			d.errorf(c.Pos, "%s.%s takes one argument, %s, and then options", scope, method, what)
			return
		}
		name, err := readName(c.Args[0])
		if err != nil || name == "" {
			d.errorf(c.Pos, "%s.%s: %s must be a non-empty string", scope, method, what)
			return
		}
		if method == "build_image" {
			build := ContainerBuild{Path: name, Pos: c.Pos}
			for _, e := range c.Kwargs {
				assign(d, containerBuildFields, &build, scope+".build_image", e.Key, e.Value, e.Pos)
			}
			p.Container.Builds = append(p.Container.Builds, build)
			return
		}
		run := ContainerRun{Name: name, Pos: c.Pos}
		for _, e := range c.Kwargs {
			assign(d, containerRunFields, &run, scope+".run", e.Key, e.Value, e.Pos)
		}
		// Within one definition a later "run" of a name replaces the earlier.
		if i := p.Container.find(name); i >= 0 {
			p.Container.Containers[i] = run
		} else {
			p.Container.Containers = append(p.Container.Containers, run)
		}
	case strings.HasPrefix(method, "post_install_provision"):
		d.missingf(c.Pos, "%s.%s is not implemented yet; add another provisioner after this one", scope, method)
	default:
		d.errorf(c.Pos, "unknown method %q of the %s provisioner; accepted: build_image, pull_images, run", method, scope)
	}
}

func (c *Container) find(name string) int {
	return slices.IndexFunc(c.Containers, func(r ContainerRun) bool { return r.Name == name })
}

// merge adds a later definition. It never changes src.
func (c *Container) merge(src *Container) {
	c.addImages(src.Images...)
	c.Builds = append(c.Builds, src.Builds...)
	for _, run := range src.Containers {
		i := c.find(run.Name)
		if i < 0 {
			c.Containers = append(c.Containers, run)
			continue
		}
		containerRunFields.merge(&c.Containers[i], &run)
	}
	if src.Kubic.State != Unset {
		c.Kubic = src.Kubic
	}
}

// finalized returns a copy with the defaults of Vagrant.
func (c *Container) finalized() *Container {
	out := *c
	out.Containers = slices.Clone(c.Containers)
	boolDefault(&out.Kubic, false)
	for i := range out.Containers {
		r := &out.Containers[i]
		fallback(&r.Image, r.Name)
		boolDefault(&r.AutoAssignName, true)
		boolDefault(&r.Daemonize, true)
		if r.Restart.State == Unset {
			r.Restart = set("always", r.Pos)
		}
	}
	return &out
}

// argumentProblem says why s cannot be given to a program as one argument that
// is not an option, or "".
func argumentProblem(s string) string {
	switch {
	case s == "":
		return "is empty"
	case strings.HasPrefix(s, "-"):
		return `starts with "-", so it would be read as an option`
	case strings.ContainsFunc(s, unicode.IsControl):
		return "holds a control character"
	}
	return ""
}

func (c *checker) container(p *Provisioner) {
	check := func(pos source.Pos, what, value string) {
		if why := argumentProblem(value); why != "" {
			c.errorf(pos, "%s provisioner: %s %q %s", p.Type, what, value, why)
		}
	}
	for _, b := range p.Container.Builds {
		check(b.Pos, "the build path", b.Path)
	}
	for _, r := range p.Container.Containers {
		check(r.Pos, "the container name", r.Name)
		// An image named after the container is checked as the name.
		if r.Image.V != r.Name {
			check(r.Pos, "the image", r.Image.V)
		}
	}
}
