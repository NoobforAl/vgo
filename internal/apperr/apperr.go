// Package apperr defines vgo's typed errors and exit codes.
//
// Each package declares the errors it raises; tests compare codes, never text.
//
// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT
package apperr

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Code is a stable identifier for an error.
type Code string

// Codes shared by more than one package.
const (
	CodeInvalidOptions Code = "cli_invalid_options"
	CodeNotImplemented Code = "not_implemented"
	CodeUnsupported    Code = "unsupported"
	CodeInterrupted    Code = "interrupted"
	CodeInternal       Code = "internal"
)

// Error is a domain error.
type Error struct {
	Code Code
	// Class is the name reported by machine-readable "error-exit". It keeps
	// Vagrant's class names where Vagrant has an equivalent.
	Class string
	// Message is a template with %{name} placeholders filled from Data.
	Message string
	Data    map[string]any
	Cause   error
	// Exit is the process exit status. Zero means 1.
	Exit int
	// NotImplemented says that a feature vgo does not have yet caused an error
	// with another code. It then matches CodeNotImplemented too.
	NotImplemented bool
}

// New returns an error with the default class for its code.
func New(code Code, message string) *Error {
	return &Error{Code: code, Class: "VGo::Errors::" + string(code), Message: message}
}

// WithClass returns a copy that reports the given class name.
func (e *Error) WithClass(class string) *Error {
	c := *e
	c.Class = class
	return &c
}

// With returns a copy with one placeholder value set.
func (e *Error) With(key string, value any) *Error {
	c := *e
	c.Data = make(map[string]any, len(e.Data)+1)
	maps.Copy(c.Data, e.Data)
	c.Data[key] = value
	return &c
}

// Wrap returns a copy with the given cause.
func (e *Error) Wrap(cause error) *Error {
	c := *e
	c.Cause = cause
	return &c
}

// Error renders the message and appends the cause, if any.
func (e *Error) Error() string {
	pairs := make([]string, 0, 2*len(e.Data))
	for _, k := range slices.Sorted(maps.Keys(e.Data)) {
		pairs = append(pairs, "%{"+k+"}", fmt.Sprint(e.Data[k]))
	}
	msg := strings.NewReplacer(pairs...).Replace(e.Message)
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns the cause.
func (e *Error) Unwrap() error { return e.Cause }

// Is matches errors by code.
func (e *Error) Is(target error) bool {
	t, ok := errors.AsType[*Error](target)
	return ok && (t.Code == e.Code || e.NotImplemented && t.Code == CodeNotImplemented)
}

// ExitCode returns the process exit status for err.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	if e, ok := errors.AsType[*Error](err); ok && e.Exit != 0 {
		return e.Exit
	}
	return 1
}

// Class returns the machine-readable class name for err.
func Class(err error) string {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Class
	}
	return "VGo::Errors::" + string(CodeInternal)
}
