// Package install implements "vgo install".
package install

import (
	"context"
	"strings"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/cli"
	installer "github.com/NoobforAl/vgo/internal/install"
)

// ErrConfirmationRequired is raised when there is nobody to ask and --yes was
// not given.
var ErrConfirmationRequired = apperr.New("install_confirmation_required",
	"vgo cannot ask for confirmation because this session is not interactive.\n"+
		"Nothing was installed. To install anyway, add --yes.")

const usage = `Usage: vgo install <virtualbox|docker|hyperv|openssh> [--yes] [--accept-license] [--dry-run]
       vgo install --list`

// resultRecord is the machine-readable record: tool name, then status.
const resultRecord = "install-result"

// Command returns the "install" command.
func Command() cli.Command {
	return cli.Command{
		Name:     "install",
		Synopsis: "installs a missing tool such as VirtualBox or Docker",
		Run:      run,
	}
}

func run(ctx context.Context, inv *cli.Invocation) (int, error) {
	fs := pflag.NewFlagSet("install", pflag.ContinueOnError)
	list := fs.Bool("list", false, "List the tools that can be installed")
	yes := fs.Bool("yes", false, "Do not ask for confirmation")
	accept := fs.Bool("accept-license", false, "Accept winget's package and source agreements")
	dryRun := fs.Bool("dry-run", false, "Show the command without running it")

	args, done, err := inv.Parse(fs, usage)
	if err != nil {
		return 1, err
	}
	if done {
		return 0, nil
	}
	if *list && len(args) == 0 {
		printList(inv)
		return 0, nil
	}
	if *list || len(args) != 1 {
		return 1, cli.ErrInvalidOptions.With("help", usage)
	}

	tool, err := installer.Lookup(args[0])
	if err != nil {
		return 1, err
	}
	report := func(status string) { inv.UI.Machine(resultRecord, tool.Name, status) }

	err = tool.CheckOS(inv.Platform.OS)
	if err != nil {
		report("unsupported")
		return 1, err
	}

	// If the rights cannot be read, ask for elevation.
	admin, adminErr := inv.Platform.IsAdmin()
	interactive := inv.UI.Interactive()
	plan := tool.Plan(installer.Options{
		AcceptLicense:  *accept,
		NonInteractive: !interactive,
		Admin:          admin && adminErr == nil,
	})

	show(inv, plan)
	if *dryRun {
		inv.UI.Info("Dry run: nothing was run.")
		report("dry-run")
		return 0, nil
	}

	// Find the program first, so nobody confirms a command that cannot run.
	job, err := plan.Prepare(inv.Runner)
	if err != nil {
		report("failed")
		return 1, err
	}

	if !*yes {
		if !interactive {
			report("refused")
			return 1, ErrConfirmationRequired
		}
		answer, askErr := inv.UI.Ask("Run this command now? [y/N] ")
		if askErr != nil {
			report("refused")
			return 1, ErrConfirmationRequired.Wrap(askErr)
		}
		if !isYes(answer) {
			inv.UI.Warn("Cancelled. Nothing was installed.")
			report("declined")
			return 1, nil
		}
	}

	outcome, err := job.Run(ctx, inv.Stdin, inv.Stdout, inv.Stderr)
	if err != nil {
		report("failed")
		return apperr.ExitCode(err), err
	}
	switch outcome {
	case installer.AlreadyInstalled:
		inv.UI.Success(tool.Summary + " is already installed.")
	case installer.RebootRequired:
		inv.UI.Success(tool.Summary + " was installed.")
		inv.UI.Warn("Restart Windows to finish. vgo does not restart it for you.")
	default:
		inv.UI.Success(tool.Summary + " was installed.")
	}
	report(string(outcome))
	return 0, nil
}

// show prints the licence, the caveats and the exact command.
func show(inv *cli.Invocation, plan installer.Plan) {
	inv.UI.Info(plan.Tool.Summary)
	for _, note := range plan.Tool.Notes {
		inv.UI.Detail(note)
	}
	inv.UI.Output("Command:\n\n    " + plan.Display() + "\n")
	if plan.Elevates() {
		inv.UI.Detail("It runs in an administrator PowerShell: Windows will ask for permission,\n" +
			"and the output appears in that separate window.")
	}
}

func printList(inv *cli.Invocation) {
	var b strings.Builder
	b.WriteString("Tools vgo can install:\n")
	for _, tool := range installer.Tools() {
		b.WriteString("\n" + tool.Name + " - " + tool.Summary + "\n")
		for _, note := range tool.Notes {
			b.WriteString("    " + note + "\n")
		}
	}
	if inv.Platform.OS != "windows" {
		b.WriteString("\nInstalling is not supported on " + inv.Platform.OS + " yet.\n")
	}
	inv.UI.Output(strings.TrimRight(b.String(), "\n"))
}

func isYes(answer string) bool {
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true
	}
	return false
}
