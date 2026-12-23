// Command vgo is a Go implementation of Vagrant.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/term"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	"github.com/NoobforAl/vgo/internal/command/autocomplete"
	"github.com/NoobforAl/vgo/internal/command/box"
	"github.com/NoobforAl/vgo/internal/command/doctor"
	"github.com/NoobforAl/vgo/internal/command/download"
	"github.com/NoobforAl/vgo/internal/command/install"
	plugincmd "github.com/NoobforAl/vgo/internal/command/plugin"
	"github.com/NoobforAl/vgo/internal/command/push"
	"github.com/NoobforAl/vgo/internal/command/validate"
	"github.com/NoobforAl/vgo/internal/command/verify"
	"github.com/NoobforAl/vgo/internal/communicator/ssh"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/guest"
	"github.com/NoobforAl/vgo/internal/logging"
	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/pluginstore"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/secrets"
	"github.com/NoobforAl/vgo/internal/ui"
)

// version is replaced at build time with -ldflags "-X main.version=...".
var version = "0.1.0-dev"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(argv []string) int {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt)
	done := make(chan struct{})
	defer close(done)
	stopping := newInterrupts(cancel)

	globals, args, err := cli.ParseGlobal(argv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return apperr.ExitCode(err)
	}

	host := platform.Host()
	scrubber := &secrets.Scrubber{}
	addEnvSecrets(scrubber, os.Environ())

	// Everything written to the terminal goes through the progress display,
	// which keeps its bar below the messages.
	stderrTTY := term.IsTerminal(int(os.Stderr.Fd()))
	progress := ui.NewProgress(ui.ProgressConfig{
		Style:    progressStyle(host, globals, stderrTTY),
		Err:      os.Stderr,
		Color:    barColor(host, globals, platform.EnableColor(os.Stderr)),
		Unicode:  unicodeTerminal(host),
		Width:    stderrWidth,
		Scrubber: scrubber,
	})
	defer progress.Close()
	stderr := progress.Writer(os.Stderr)
	stdout := io.Writer(os.Stdout)
	stdoutTTY := term.IsTerminal(int(os.Stdout.Fd()))
	if stdoutTTY {
		stdout = progress.Writer(os.Stdout)
	}

	opts := logOptions(host, globals)
	opts.Stderr = stderr
	opts.Scrubber = scrubber
	log, closer, err := logging.Setup(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, scrubber.Scrub(err.Error()))
		return apperr.ExitCode(err)
	}
	defer func() {
		if err := closer.Close(); err != nil {
			fmt.Fprintln(os.Stderr, "vgo: closing the log file:", scrubber.Scrub(err.Error()))
		}
	}()
	logStartup(log, argv, os.Environ())

	go stopping.watch(signals, done,
		func(message string) { _, _ = fmt.Fprintln(stderr, message) },
		func() { signal.Stop(signals) })

	mode := ui.SelectMode(ui.Selection{
		NoColor:         globals.NoColor || host.IsSet("VAGRANT_NO_COLOR"),
		Color:           globals.Color || host.IsSet("VAGRANT_FORCE_COLOR"),
		MachineReadable: globals.MachineReadable,
		NoTTY:           globals.NoTTY,
		ColorSupported:  platform.EnableColor(os.Stdout),
		StdoutTTY:       stdoutTTY,
	})

	console := ui.New(mode, ui.Config{
		In:       os.Stdin,
		Out:      stdout,
		Err:      stderr,
		InTTY:    term.IsTerminal(int(os.Stdin.Fd())),
		Scrubber: scrubber,
	})

	// Reading the store starts no plugin: one is started when something of it
	// is used.
	plugins := pluginstore.New(pluginstore.Options{Platform: host, Runner: process.Exec{}})

	// These start their plugins when a machine needs them.
	external := plugins.Providers()
	providers, closePlugins, wireErr := registry(host, scrubber, progress, console.Warn, func(line string) { log.Info(line) }, plugins, external)
	defer closePlugins()
	if wireErr != nil {
		fmt.Fprintln(os.Stderr, scrubber.Scrub(wireErr.Error()))
		return apperr.ExitCode(wireErr)
	}
	// Secrets held for the run are wiped before the process ends.
	defer secrets.Purge()

	// Completion is made from the whole table, plugin commands included, so
	// it reads the table when it runs.
	var app *cli.App
	commands := append(machineCommands(providers),
		doctor.Command(), install.Command(), validate.Command(), verify.Command(),
		download.Command(), box.Command(), plugincmd.Command(providers, plugins), push.Command(),
		autocomplete.Command(autocomplete.Sources{
			Commands: func() []cli.Command { return app.Commands() }, Registry: providers, Plugins: plugins,
		}))
	app = cli.NewApp(commands...)
	// "plugin list" shows these to the user; other commands only log them.
	for _, warning := range plugincmd.Register(app, plugins, providers, ssh.Connect, guest.Detect) {
		log.Warn(warning)
	}
	return app.Run(ctx, globals, args, cli.Invocation{
		UI:         console,
		Progress:   progress,
		Interrupt:  stopping.safe,
		StopSafely: stopping.stopSafely,
		Log:        log,
		Platform:   host,
		Runner:     process.Exec{},
		Version:    version,
		Scrubber:   scrubber,
		PluginTypes: config.PluginTypes{
			Provisioners: plugins.ProvisionerTypes(), SyncedFolders: plugins.FolderTypes(),
			Providers: providerTypes(external),
		},
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
	})
}

// progressStyle combines the flags, the environment and the terminal.
func progressStyle(host platform.Platform, g cli.Globals, stderrTTY bool) ui.ProgressStyle {
	return ui.SelectProgress(ui.ProgressSelection{
		MachineReadable: g.MachineReadable,
		NoTTY:           g.NoTTY,
		NoProgress:      g.NoProgress || host.IsSet("VGO_NO_PROGRESS"),
		StderrTTY:       stderrTTY,
	})
}

// barColor reports whether the progress bar is colored. As for messages, forced
// color wins over the reasons to have none.
func barColor(host platform.Platform, g cli.Globals, supported bool) bool {
	if g.Color || host.IsSet("VAGRANT_FORCE_COLOR") {
		return true
	}
	return supported && !g.NoColor && !host.IsSet("VAGRANT_NO_COLOR")
}

// unicodeTerminal reports whether block characters can be shown. The Windows
// console takes Unicode; elsewhere the locale says, as POSIX orders it.
func unicodeTerminal(host platform.Platform) bool {
	if host.OS == "windows" {
		return true
	}
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if value := strings.ToUpper(host.Getenv(name)); value != "" {
			return strings.Contains(value, "UTF-8") || strings.Contains(value, "UTF8")
		}
	}
	return false
}

// stderrWidth is read at each redraw, so a resized terminal is followed. Zero
// means unknown.
func stderrWidth() int {
	width, _, err := term.GetSize(int(os.Stderr.Fd()))
	if err != nil {
		return 0
	}
	return width
}

// logOptions combines the flags and environment variables. Asking for a log file
// without a level logs at "info", so the request is never silently ignored.
func logOptions(host platform.Platform, g cli.Globals) logging.Options {
	o := logging.Options{
		Level:     host.Getenv("VAGRANT_LOG"),
		File:      host.Getenv("VAGRANT_LOG_FILE"),
		Timestamp: g.Timestamp || host.IsSet("VAGRANT_LOG_TIMESTAMP"),
	}
	if g.LogFile != "" {
		o.File = g.LogFile
	}
	if g.Debug {
		o.Level = "debug"
	}
	if o.Level == "" && o.File != "" {
		o.Level = "info"
	}
	return o
}

// addEnvSecrets registers the values of variables whose names say they are
// secret, because the environment is written to the log.
func addEnvSecrets(s *secrets.Scrubber, environ []string) {
	for _, kv := range environ {
		name, value, _ := strings.Cut(kv, "=")
		upper := strings.ToUpper(name)
		if !isVgoVariable(upper) {
			continue
		}
		for _, word := range []string{"TOKEN", "PASSWORD", "SECRET", "KEY"} {
			if strings.Contains(upper, word) {
				s.Add(value)
				break
			}
		}
	}
}

func isVgoVariable(name string) bool {
	return strings.HasPrefix(name, "VAGRANT_") || strings.HasPrefix(name, "VGO_") ||
		strings.HasPrefix(name, "ATLAS_")
}

func logStartup(log *slog.Logger, argv, environ []string) {
	global := log.With(logging.NameKey, "vagrant::global")
	global.Info(fmt.Sprintf("vgo version: %s", version))
	global.Info(fmt.Sprintf("Go version: %s %s/%s", runtime.Version(), runtime.GOOS, runtime.GOARCH))
	sorted := slices.Sorted(slices.Values(environ))
	for _, kv := range sorted {
		name, value, _ := strings.Cut(kv, "=")
		if isVgoVariable(strings.ToUpper(name)) {
			global.Info(fmt.Sprintf("%s=%q", name, value))
		}
	}
	// %q escapes line breaks, so arguments cannot forge log lines.
	log.With(logging.NameKey, "vagrant::bin::vagrant").Info(fmt.Sprintf("`vgo` invoked: %q", argv)) // #nosec G706
}
