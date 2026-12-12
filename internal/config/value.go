// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import "github.com/NoobforAl/vgo/internal/config/source"

// State says whether a setting was written.
type State int

// The three states. An explicit null differs from an absent setting: it
// overrides what an earlier layer said.
const (
	Unset State = iota
	Null
	Set
)

// Value is one setting. After Resolve, a setting that has a default is Set; any
// other one that is Unset or Null means "nothing".
type Value[T any] struct {
	State State
	V     T // the zero value unless State is Set
	Pos   source.Pos
}

// Get returns the value and whether there is one.
func (v Value[T]) Get() (T, bool) {
	return v.V, v.State == Set
}

// Or returns the value, or other when there is none.
func (v Value[T]) Or(other T) T {
	if v.State != Set {
		return other
	}
	return v.V
}

// set makes a written value.
func set[T any](value T, pos source.Pos) Value[T] {
	return Value[T]{State: Set, V: value, Pos: pos}
}

// fallback gives a setting its default when it is unset or null.
func fallback[T any](v *Value[T], value T) {
	if v.State != Set {
		*v = set(value, v.Pos)
	}
}

// boolDefault gives a boolean its default when unset. An explicit null stays
// false, as nil does in Ruby.
func boolDefault(v *Value[bool], value bool) {
	switch v.State {
	case Unset:
		*v = set(value, v.Pos)
	case Null:
		*v = set(false, v.Pos)
	case Set:
	}
}
