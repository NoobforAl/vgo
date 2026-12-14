// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package core

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"
	"sync"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/trigger"
)

// MachineError is the failure of one machine in a batch.
type MachineError struct {
	Machine string
	Err     error
}

// BatchError is the failure of a parallel batch. It matches ErrBatch and the
// failure of every machine.
type BatchError struct {
	Failures []MachineError // in the order of the batch
}

func (e *BatchError) summary() *apperr.Error {
	parts := make([]string, 0, len(e.Failures))
	for _, f := range e.Failures {
		var format string
		if _, ok := errors.AsType[*apperr.Error](f.Err); ok {
			format = "An error occurred while executing the action on the '%s'\n" +
				"machine. Please handle this error then try again:\n\n%s"
		} else {
			format = "An unexpected error occurred when executing the action on the\n" +
				"'%s' machine. Please report this as a bug:\n\n%s"
		}
		parts = append(parts, fmt.Sprintf(format, f.Machine, f.Err))
	}
	return ErrBatch.With("message", strings.Join(parts, "\n\n"))
}

// Error lists every failure.
func (e *BatchError) Error() string { return e.summary().Error() }

// Unwrap returns ErrBatch, which gives the error its class, then the causes.
func (e *BatchError) Unwrap() []error {
	out := []error{e.summary()}
	for _, f := range e.Failures {
		out = append(out, f.Err)
	}
	return out
}

// RunBatch calls do for each machine. The calls run at the same time if
// allowParallel is true, VAGRANT_NO_PARALLEL is unset and the provider of every
// machine allows it. Parallel calls all run to their end and every failure is
// reported in a *BatchError. Otherwise the calls run in order and the first
// failure ends the batch and is returned as it is.
func (e *Environment) RunBatch(ctx context.Context, machines []*Machine, allowParallel bool,
	do func(ctx context.Context, m *Machine) error,
) error {
	parallel := allowParallel && len(machines) > 1 && !e.opts.Platform.IsSet("VAGRANT_NO_PARALLEL") &&
		!slices.ContainsFunc(machines, func(m *Machine) bool { return !m.desc.Parallel })

	if !parallel {
		for _, m := range machines {
			select {
			case <-e.opts.Interrupt:
				return action.ErrInterrupted
			default:
			}
			if ctx.Err() != nil {
				return action.ErrInterrupted.Wrap(ctx.Err())
			}
			if err := do(ctx, m); err != nil {
				return err
			}
		}
		return nil
	}

	errs := make([]error, len(machines))
	var wg sync.WaitGroup
	for i, m := range machines {
		wg.Go(func() {
			// A panic here would end the process without the other machines
			// getting to clean up.
			defer func() {
				if v := recover(); v != nil {
					errs[i] = fmt.Errorf("panic: %v", v)
					e.opts.Logger.Error("panic in a batch", "machine", m.name, "panic", v, "stack", string(debug.Stack()))
				}
				switch {
				case errors.Is(errs[i], trigger.ErrAbort):
					m.ui.Warn("A trigger is configured to abort. vgo ends after the other running actions.")
				case errs[i] != nil:
					m.ui.Error("An error occurred. The error will be shown after all tasks complete.")
				}
			}()
			errs[i] = do(ctx, m)
		})
	}
	wg.Wait()

	var failed []MachineError
	var aborted error
	for i, err := range errs {
		switch {
		case errors.Is(err, trigger.ErrAbort):
			// As in Vagrant, the first abort gives the exit status, unless
			// another machine failed.
			if aborted == nil {
				aborted = err
			}
		case err != nil:
			failed = append(failed, MachineError{Machine: machines[i].name, Err: err})
		}
	}
	if len(failed) > 0 {
		return &BatchError{Failures: failed}
	}
	return aborted
}
