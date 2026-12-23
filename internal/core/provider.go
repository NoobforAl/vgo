// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package core

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/action"
)

// DefaultProvider chooses the provider for a machine that does not exist yet and
// was given none, in Vagrant's order:
//
//  1. VAGRANT_DEFAULT_PROVIDER, whether or not it is usable;
//  2. the first configured provider that is usable and in
//     VAGRANT_PREFERRED_PROVIDERS;
//  3. the first configured provider that is usable;
//  4. the first preferred provider that is usable;
//  5. the usable provider with the highest priority, then by name.
//
// A provider that is not Defaultable counts only if the machine configures it.
// One that is Costly counts as usable without being asked.
func (e *Environment) DefaultProvider(ctx context.Context, machine string) (string, error) {
	if name := e.opts.Platform.Getenv("VAGRANT_DEFAULT_PROVIDER"); name != "" {
		return name, nil
	}
	cfg, err := e.configured(machine)
	if err != nil {
		return "", err
	}
	configured := cfg.Config.VM.ProviderOrder

	candidates := slices.DeleteFunc(e.opts.Registry.Providers(), func(d ProviderDescriptor) bool {
		return !d.Defaultable && !slices.Contains(configured, d.Name)
	})
	slices.SortFunc(candidates, func(a, b ProviderDescriptor) int {
		return cmp.Or(cmp.Compare(b.Priority, a.Priority), cmp.Compare(a.Name, b.Name))
	})

	var usable []string
	e.mu.Lock()
	for _, d := range candidates {
		if d.Costly || e.checkUsable(ctx, d) == nil {
			usable = append(usable, d.Name)
		}
	}
	e.mu.Unlock()
	if ctx.Err() != nil {
		return "", action.ErrInterrupted.Wrap(ctx.Err())
	}

	var preferred []string
	for p := range strings.SplitSeq(e.opts.Platform.Getenv("VAGRANT_PREFERRED_PROVIDERS"), ",") {
		if p = strings.TrimSpace(p); p != "" {
			preferred = append(preferred, p)
		}
	}

	isUsable := func(name string) bool { return slices.Contains(usable, name) }
	for _, name := range configured {
		if isUsable(name) && slices.Contains(preferred, name) {
			return name, nil
		}
	}
	for _, list := range [][]string{configured, preferred, usable} {
		if i := slices.IndexFunc(list, isUsable); i >= 0 {
			return list[i], nil
		}
	}
	return "", ErrNoDefaultProvider
}
