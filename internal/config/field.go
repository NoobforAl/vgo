// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// field is one accepted key of S: how to read it and how to merge it.
type field[S any] struct {
	name  string
	set   func(dst *S, v source.Value, pos source.Pos) error
	merge func(dst, src *S)
}

// fields is the key table of S. It is the single list of what S accepts.
type fields[S any] []field[S]

// key describes a setting stored in a Value. A later layer that wrote it wins.
func key[S, T any](name string, at func(*S) *Value[T], read func(source.Value) (T, error)) field[S] {
	return field[S]{
		name: name,
		set: func(dst *S, v source.Value, pos source.Pos) error {
			if v.Kind == source.Null {
				*at(dst) = Value[T]{State: Null, Pos: pos}
				return nil
			}
			value, err := read(v)
			if err != nil {
				return err
			}
			*at(dst) = set(value, pos)
			return nil
		},
		merge: func(dst, src *S) {
			if from := at(src); from.State != Unset {
				*at(dst) = *from
			}
		},
	}
}

// lift makes the keys of an embedded struct usable on the outer one.
func lift[S, E any](inner fields[E], at func(*S) *E) fields[S] {
	out := make(fields[S], 0, len(inner))
	for _, f := range inner {
		out = append(out, field[S]{
			name:  f.name,
			set:   func(dst *S, v source.Value, pos source.Pos) error { return f.set(at(dst), v, pos) },
			merge: func(dst, src *S) { f.merge(at(dst), at(src)) },
		})
	}
	return out
}

func (t fields[S]) find(name string) (field[S], bool) {
	i := slices.IndexFunc(t, func(f field[S]) bool { return f.name == name })
	if i < 0 {
		return field[S]{}, false
	}
	return t[i], true
}

func (t fields[S]) merge(dst, src *S) {
	for _, f := range t {
		f.merge(dst, src)
	}
}

func (t fields[S]) names() string {
	names := make([]string, len(t))
	for i, f := range t {
		names[i] = f.name
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}

var kindNames = map[source.Kind]string{
	source.Null: "nil", source.Bool: "a boolean", source.Int: "an integer",
	source.Float: "a float", source.String: "a string", source.Symbol: "a symbol",
	source.List: "a list", source.Map: "a hash", source.Range: "a range",
}

// wrongKind reports a value of the wrong type without repeating it, which could
// be a secret.
func wrongKind(want string, v source.Value) error {
	got, ok := kindNames[v.Kind]
	if !ok {
		got = "an unknown value"
	}
	return fmt.Errorf("expected %s, got %s", want, got)
}

func readString(v source.Value) (string, error) {
	if v.Kind != source.String {
		return "", wrongKind("a string", v)
	}
	return v.Str, nil
}

// readName reads a string or a symbol.
func readName(v source.Value) (string, error) {
	if v.Kind != source.String && v.Kind != source.Symbol {
		return "", wrongKind("a string or symbol", v)
	}
	return v.Str, nil
}

// readText reads anything Ruby would turn into a plain string.
func readText(v source.Value) (string, error) {
	switch v.Kind {
	case source.String, source.Symbol:
		return v.Str, nil
	case source.Int:
		return strconv.FormatInt(v.Int, 10), nil
	case source.Float:
		return strconv.FormatFloat(v.Float, 'f', -1, 64), nil
	case source.Bool:
		return strconv.FormatBool(v.Bool), nil
	case source.Null, source.List, source.Map, source.Range:
	}
	return "", wrongKind("a string or number", v)
}

func readBool(v source.Value) (bool, error) {
	if v.Kind != source.Bool {
		return false, wrongKind("true or false", v)
	}
	return v.Bool, nil
}

// readInt reads an integer, or a string holding one.
func readInt(v source.Value) (int, error) {
	switch v.Kind {
	case source.Int:
		if int64(int(v.Int)) == v.Int {
			return int(v.Int), nil
		}
	case source.String:
		if n, err := strconv.Atoi(strings.TrimSpace(v.Str)); err == nil {
			return n, nil
		}
	case source.Null, source.Bool, source.Float, source.Symbol, source.List, source.Map, source.Range:
	}
	return 0, wrongKind("an integer", v)
}

// readStrictInt reads an integer only.
func readStrictInt(v source.Value) (int, error) {
	if v.Kind != source.Int {
		return 0, wrongKind("an integer", v)
	}
	return readInt(v)
}

func readNumber(v source.Value) (float64, error) {
	switch v.Kind {
	case source.Int:
		return float64(v.Int), nil
	case source.Float:
		return v.Float, nil
	case source.Null, source.Bool, source.String, source.Symbol, source.List, source.Map, source.Range:
	}
	return 0, wrongKind("a number", v)
}

// listOf reads one item or a list of items.
func listOf(want string, item func(source.Value) (string, error)) func(source.Value) ([]string, error) {
	return func(v source.Value) ([]string, error) {
		items := []source.Value{v}
		if v.Kind == source.List {
			items = v.List
		}
		out := make([]string, 0, len(items))
		for _, x := range items {
			s, err := item(x)
			if err != nil {
				return nil, wrongKind(want, x)
			}
			out = append(out, s)
		}
		return out, nil
	}
}

var (
	readStrings = listOf("a string or a list of strings", readString)
	readNames   = listOf("a symbol or a list of symbols", readName)
	readTexts   = listOf("a string or a list of strings", readText)
)

// readArray reads a list of strings; a single string is not enough.
func readArray(v source.Value) ([]string, error) {
	if v.Kind != source.List {
		return nil, wrongKind("a list", v)
	}
	return readTexts(v)
}

func readMap(v source.Value) ([]source.Entry, error) {
	if v.Kind != source.Map {
		return nil, wrongKind("a hash", v)
	}
	return v.Map, nil
}

// PortRange is an inclusive range of host ports.
type PortRange struct {
	Lo, Hi int
}

// readPortRange reads a Ruby range, or for HCL a "lo..hi" string or a list of
// two integers.
func readPortRange(v source.Value) (PortRange, error) {
	bad := errors.New(`expected a range such as 2200..2250 (in HCL "2200..2250" or [2200, 2250])`)
	lo, hi := v.Lo, v.Hi
	switch v.Kind {
	case source.Range:
	case source.List:
		if len(v.List) != 2 || v.List[0].Kind != source.Int || v.List[1].Kind != source.Int {
			return PortRange{}, bad
		}
		lo, hi = v.List[0].Int, v.List[1].Int
	case source.String:
		a, b, ok := strings.Cut(v.Str, "..")
		x, errA := strconv.ParseInt(a, 10, 64)
		y, errB := strconv.ParseInt(b, 10, 64)
		if !ok || errA != nil || errB != nil {
			return PortRange{}, bad
		}
		lo, hi = x, y
	case source.Null, source.Bool, source.Int, source.Float, source.Symbol, source.Map:
		return PortRange{}, bad
	}
	if lo < 1 || hi > 65535 || lo > hi {
		return PortRange{}, errors.New("the port range must lie within 1..65535 and not be empty")
	}
	return PortRange{Lo: int(lo), Hi: int(hi)}, nil
}
