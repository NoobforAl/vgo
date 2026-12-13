package virtualbox

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/box"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/hostcheck"
)

// checkResources makes sure, before a machine is made or started, that the
// computer has room for it, or that the user wants to go on (ADR-038). A
// machine that runs or is paused has its memory already.
func (p *provider) checkResources() action.Step {
	return step("check_resources", func(ctx context.Context, r *action.Run, s *session) error {
		budget, ok := core.ResourcesKey.Get(r)
		// A machine that was just made was checked before it was imported.
		if !ok || budget == nil || s.sized {
			return nil
		}
		need, err := s.size(ctx)
		if err != nil {
			return err
		}
		// A saved machine goes on with the memory it was saved with.
		got, err := budget.Admit(ctx, s.m.UI(), need, !started(r).saved)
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

// size is what the machine takes when it runs: what it was made with, or what
// its box was made with, changed by the configuration.
func (s *session) size(ctx context.Context) (hostcheck.Size, error) {
	var own hostcheck.Size
	if s.id() != "" {
		info, err := s.d.Info(ctx, s.id())
		if err != nil {
			return own, err
		}
		own = hostcheck.Size{CPUs: info.CPUs, MemoryMB: info.MemoryMB}
	} else if s.box != nil {
		cpus, memory, err := box.Hardware(s.box.Dir)
		if err != nil {
			s.m.UI().Warn(fmt.Sprintf("Cannot tell how much memory the box needs: %v", err))
		}
		own = hostcheck.Size{CPUs: cpus, MemoryMB: memory}
	}
	need := configuredSize(own, s.m.Config().VM.VirtualBox)
	if s.id() == "" && own.MemoryMB > need.MemoryMB {
		s.m.UI().Detail(fmt.Sprintf("The project gives this machine %d MB of memory; its box was made with %d MB.",
			need.MemoryMB, own.MemoryMB))
	}
	return need, nil
}

// configuredSize applies to size what the customizations before the boot set.
// The last one wins, as when they run.
func configuredSize(size hostcheck.Size, v *config.VirtualBox) hostcheck.Size {
	if v == nil {
		return size
	}
	for _, c := range v.Customizations {
		if c.Event != "pre-import" && c.Event != "pre-boot" {
			continue
		}
		if len(c.Command) == 0 || c.Command[0].Text != "modifyvm" {
			continue
		}
		for i, a := range c.Command {
			name, value, joined := strings.Cut(a.Text, "=")
			if !joined && i+1 < len(c.Command) {
				value = c.Command[i+1].Text
			}
			n, err := strconv.Atoi(value)
			if err != nil || n <= 0 {
				continue
			}
			switch name {
			case "--memory":
				size.MemoryMB = n
			case "--cpus":
				size.CPUs = n
			}
		}
	}
	return size
}

// applySize gives the machine the smaller size the user chose, after the
// configuration has given it its own.
func (p *provider) applySize() action.Step {
	return step("apply_size", func(ctx context.Context, _ *action.Run, s *session) error {
		if s.smaller == nil {
			return nil
		}
		var settings []string
		if s.smaller.MemoryMB > 0 {
			settings = append(settings, "--memory", strconv.Itoa(s.smaller.MemoryMB))
		}
		if s.smaller.CPUs > 0 {
			settings = append(settings, "--cpus", strconv.Itoa(s.smaller.CPUs))
		}
		if len(settings) == 0 {
			return nil
		}
		s.m.UI().Info(fmt.Sprintf("Using a smaller size: %s. The project file is not changed.",
			strings.ReplaceAll(strings.Join(settings, " "), "--", "")))
		return s.d.Modify(ctx, s.id(), settings...)
	})
}
