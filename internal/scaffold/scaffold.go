// Package scaffold writes new plugin projects: what "vgo plugin create" leaves
// for its user to build on.
package scaffold

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"text/template"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/pluginproto"
	"github.com/NoobforAl/vgo/internal/pluginstore"
)

// Module is the module a plugin imports pkg/sdk from.
const Module = "github.com/NoobforAl/vgo"

// The version a require line needs when a replace directive says where the
// module is: the zero pseudo-version, which names no real release.
const replacedVersion = "v0.0.0-00010101000000-000000000000"

//go:embed templates
var templates embed.FS

// Errors to compare with errors.Is.
var (
	ErrName = apperr.New("plugin_create_name",
		"%{name} cannot be the name of a plugin: use up to 64 lower-case letters,\n"+
			"digits, \"-\" and \"_\", starting with a letter or digit.")
	ErrBuiltin = apperr.New("plugin_create_builtin",
		"The %{kind} '%{name}' is one of vgo itself, which a plugin cannot replace.\n"+
			"Choose another name.")
	ErrKind = apperr.New("plugin_create_type",
		"'%{kind}' is not a type of plugin. The types are: command, provisioner,\n"+
			"synced-folder, provider.")
	ErrNotEmpty = apperr.New("plugin_create_not_empty",
		"%{path} is not an empty directory, and nothing was written.")
	ErrSDK = apperr.New("plugin_create_sdk",
		"%{path} is not a checkout of vgo: %{reason}.")
	ErrWrite = apperr.New("plugin_create_failed",
		"The plugin project could not be written: %{reason}.")
)

// Options says what to write.
type Options struct {
	// Dir is the directory of the project. It is created if it is missing and
	// must otherwise be empty.
	Dir  string
	Name string
	Kind pluginstore.Kind
	// SDK is a checkout of vgo to build against. Empty means the released
	// module, which "go mod tidy" fetches.
	SDK string
}

// Check refuses options that no project can be written for. Create calls it.
func Check(o Options) error {
	switch o.Kind {
	case pluginstore.Command, pluginstore.Provisioner, pluginstore.SyncedFolder, pluginstore.Provider:
	default:
		return ErrKind.With("kind", o.Kind)
	}
	if !pluginproto.ValidName(o.Name) || !filepath.IsLocal(o.Name) {
		return ErrName.With("name", strconv.Quote(o.Name))
	}
	if pluginstore.Builtin(o.Kind, o.Name) {
		return ErrBuiltin.With("kind", o.Kind).With("name", o.Name)
	}
	return nil
}

// Create writes the project and returns the names of its files. It changes
// nothing if it refuses.
func Create(o Options) ([]string, error) {
	if err := Check(o); err != nil {
		return nil, err
	}
	module, err := goMod(o)
	if err != nil {
		return nil, err
	}
	if err := empty(o.Dir); err != nil {
		return nil, err
	}

	files := []struct{ name, content string }{{name: "go.mod", content: module}}
	data := struct {
		Name, Kind string
		LocalSDK   bool
	}{o.Name, string(o.Kind), o.SDK != ""}
	for _, f := range []struct{ name, template string }{
		{"main.go", string(o.Kind) + "/main.go.tmpl"},
		{"main_test.go", string(o.Kind) + "/main_test.go.tmpl"},
		{"README.md", "README.md.tmpl"},
	} {
		content, err := render("templates/"+f.template, data)
		if err != nil {
			return nil, ErrWrite.With("reason", err.Error())
		}
		files = append(files, struct{ name, content string }{f.name, content})
	}

	if err := os.MkdirAll(o.Dir, 0o755); err != nil { // #nosec G301 -- the user's own project
		return nil, ErrWrite.With("reason", err.Error())
	}
	var written []string
	for _, f := range files {
		if err := write(filepath.Join(o.Dir, f.name), f.content); err != nil {
			return written, ErrWrite.With("reason", err.Error())
		}
		written = append(written, f.name)
	}
	return written, nil
}

func render(name string, data any) (string, error) {
	t, err := template.New(path.Base(name)).Delims("<%", "%>").ParseFS(templates, name)
	if err != nil {
		return "", fmt.Errorf("read the template: %w", err)
	}
	var out bytes.Buffer
	if err := t.Execute(&out, data); err != nil {
		return "", fmt.Errorf("fill the template: %w", err)
	}
	// A checkout on Windows may have CRLF endings, which gofmt does not want.
	return strings.ReplaceAll(out.String(), "\r\n", "\n"), nil
}

// empty reports whether a project may be written to dir.
func empty(dir string) error {
	f, err := os.Open(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return ErrWrite.With("reason", err.Error())
	}
	_, readErr := f.Readdirnames(1)
	closeErr := f.Close()
	// Only a directory that holds nothing ends at once. Reading a file fails in
	// another way.
	if !errors.Is(readErr, io.EOF) {
		return ErrNotEmpty.With("path", dir)
	}
	if closeErr != nil {
		return ErrWrite.With("reason", closeErr.Error())
	}
	return nil
}

func write(path, content string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) // #nosec G302 -- the user's own source
	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	_, writeErr := f.WriteString(content)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// goMod is the go.mod of the project. The module name is not the bare plugin
// name, which could be that of a standard package.
func goMod(o Options) (string, error) {
	out := "module vgo-plugin-" + o.Name + "\n\ngo 1.27\n"
	if o.SDK == "" {
		return out, nil
	}
	path, err := checkout(o.SDK)
	if err != nil {
		return "", err
	}
	return out + "\nrequire " + Module + " " + replacedVersion +
		"\n\nreplace " + Module + " => " + quotePath(path) + "\n", nil
}

// checkout checks that dir holds vgo and returns its absolute path.
func checkout(dir string) (string, error) {
	fail := func(reason string) error { return ErrSDK.With("path", dir).With("reason", reason) }
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fail(err.Error())
	}
	data, err := os.ReadFile(filepath.Join(abs, "go.mod"))
	if err != nil {
		return "", fail("it has no go.mod that can be read")
	}
	declared := false
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		declared = declared || (len(fields) >= 2 && fields[0] == "module" && strings.Trim(fields[1], `"`) == Module)
	}
	if !declared {
		return "", fail("its go.mod is not that of " + Module)
	}
	if info, err := os.Stat(filepath.Join(abs, "pkg", "sdk")); err != nil || !info.IsDir() {
		return "", fail("it has no pkg/sdk directory")
	}
	return abs, nil
}

// quotePath writes a directory as go.mod takes it.
func quotePath(path string) string {
	path = filepath.ToSlash(path)
	if strings.ContainsAny(path, " \t\"'`()[]{},") || strings.Contains(path, "//") {
		return strconv.Quote(path)
	}
	return path
}
