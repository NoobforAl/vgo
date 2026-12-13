// Package doctor is the "vgo doctor" command.
package doctor

import (
	"context"
	"fmt"

	"github.com/spf13/pflag"

	"github.com/NoobforAl/vgo/internal/cli"
	checks "github.com/NoobforAl/vgo/internal/doctor"
)

const usage = "Usage: vgo doctor [options]"

// Command returns the command table entry.
func Command() cli.Command {
	return cli.Command{
		Name:     "doctor",
		Synopsis: "checks that this machine can run vgo environments",
		Primary:  true,
		Run:      run,
	}
}

func run(ctx context.Context, inv *cli.Invocation) (int, error) {
	args, done, err := inv.Parse(pflag.NewFlagSet("doctor", pflag.ContinueOnError), usage)
	if err != nil {
		return 1, err
	}
	if done {
		return 0, nil
	}
	if len(args) > 0 {
		return 1, cli.ErrInvalidOptions.With("help", usage)
	}

	results := checks.Doctor{Platform: inv.Platform, Runner: inv.Runner, PluginTypes: inv.PluginTypes}.Run(ctx)
	// An interrupted run would report every program as broken.
	if err := ctx.Err(); err != nil {
		return 1, fmt.Errorf("doctor: %w", err)
	}

	count := make(map[checks.Status]int)
	for _, r := range results {
		count[r.Status]++
		line := fmt.Sprintf("%-6s %s: %s", "["+string(r.Status)+"]", r.ID, r.Message)
		switch r.Status {
		case checks.OK:
			inv.UI.Success(line)
		case checks.Warn:
			inv.UI.Warn(line)
		case checks.Fail:
			inv.UI.Error(line)
		default:
			inv.UI.Output(line)
		}
		if r.Fix != "" {
			inv.UI.Detail("       fix: " + r.Fix)
		}
		inv.UI.Machine("doctor-check", r.ID, string(r.Status), r.Message)
	}
	inv.UI.Output(fmt.Sprintf("\n%d ok, %d warnings, %d failed, %d skipped",
		count[checks.OK], count[checks.Warn], count[checks.Fail], count[checks.Skip]))

	if count[checks.Fail] > 0 {
		return 1, nil
	}
	return 0, nil
}
