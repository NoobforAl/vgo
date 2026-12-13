package hyperv

import (
	"context"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/hostcheck"
)

// checkResources makes sure, before a machine is made or started, that the
// computer has room for it, or that the user wants to go on (ADR-038). Only the
// size the configuration gives is known: a machine or box without one is not
// checked. configure applies a smaller size the user chose.
func (p *provider) checkResources() action.Step {
	return step("check_resources", func(ctx context.Context, r *action.Run, s *session) error {
		budget, ok := core.ResourcesKey.Get(r)
		// A machine that was just made was checked before it was imported.
		if !ok || budget == nil || s.sized {
			return nil
		}
		h := s.m.Config().VM.HyperV
		need := hostcheck.Size{CPUs: h.CPUs.V, MemoryMB: h.Memory.V}
		// A saved machine goes on with the memory it was saved with.
		at, _ := upStartKey.Get(r)
		got, err := budget.Admit(ctx, s.m.UI(), need, !at.saved)
		if err != nil {
			return err
		}
		s.sized = true
		if got != need {
			s.smaller = &got
		}
		return nil
	})
}
