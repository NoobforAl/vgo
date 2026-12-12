// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package action

import (
	"context"
	"errors"
)

var errNoRunner = errors.New("action: a Branch only works inside Runner.Run")

// Branch is Vagrant's "Call": it runs Test to completion, then lets the result
// choose what follows.
//
// The chosen chain goes in front of the steps after the branch, so its steps
// wrap them like any other step, and a step there that does not call next ends
// the whole chain. Steps of Test and of the chosen chain are recovered like any
// other entered step.
type Branch struct {
	Test Chain
	// Cond reads what Test left in the Run and picks Then or Else.
	Cond       func(r *Run) bool
	Then, Else Chain
}

// Call implements Middleware.
func (b *Branch) Call(ctx context.Context, r *Run, next Next) error {
	x := executionFrom(ctx)
	if x == nil {
		return errNoRunner
	}
	if err := x.link(r, b.Test, nil)(ctx); err != nil {
		return err
	}
	chosen := b.Else
	if b.Cond(r) {
		chosen = b.Then
	}
	return x.link(r, chosen, next)(ctx)
}
