package version

import (
	"fmt"
	"slices"
	"strings"
)

// operators lists every operator, each before any other that is its prefix.
var operators = []string{">=", "<=", "!=", "~>", "=", ">", "<"}

// Requirement is a set of constraints that a version must all satisfy. The
// zero value is ">= 0".
type Requirement struct {
	constraints []constraint
}

type constraint struct {
	operator string
	version  Version
}

// defaultConstraint is what an empty requirement means.
var defaultConstraint = constraint{operator: ">="}

// ParseRequirement reads constraints such as "~> 1.2" or ">= 1.0, < 2". Each
// argument may hold several constraints separated by commas. The operators are
// = != > < >= <= and ~>, and a version without one means "=". No arguments
// give ">= 0". An empty constraint, such as after a trailing comma, is an error.
func ParseRequirement(constraints ...string) (Requirement, error) {
	var (
		r    Requirement
		seen []string
	)
	for _, list := range constraints {
		for part := range strings.SplitSeq(list, ",") {
			part = strings.Trim(part, spaces)
			// As in RubyGems, a constraint written twice counts once.
			if slices.Contains(seen, part) {
				continue
			}
			seen = append(seen, part)
			c, err := parseConstraint(part)
			if err != nil {
				return Requirement{}, fmt.Errorf("malformed version constraint %q in %q: "+
					"want an optional operator (= != > < >= <= ~>) then a version, "+
					"such as \">= 1.2\"", part, list)
			}
			r.constraints = append(r.constraints, c)
		}
	}
	return r, nil
}

func parseConstraint(s string) (constraint, error) {
	c := constraint{operator: "="}
	for _, op := range operators {
		if rest, found := strings.CutPrefix(s, op); found {
			c.operator, s = op, strings.Trim(rest, spaces)
			break
		}
	}
	// Parse takes a blank string for 0, but a constraint must name a version.
	if s == "" {
		return constraint{}, fmt.Errorf("no version")
	}
	v, err := Parse(s)
	if err != nil {
		return constraint{}, err
	}
	c.version = v
	return c, nil
}

func (r Requirement) list() []constraint {
	if len(r.constraints) == 0 {
		return []constraint{defaultConstraint}
	}
	return r.constraints
}

// Check reports whether v satisfies every constraint. Prereleases get no
// special treatment: they are ordered like any other version.
func (r Requirement) Check(v Version) bool {
	for _, c := range r.list() {
		if !c.check(v) {
			return false
		}
	}
	return true
}

func (c constraint) check(v Version) bool {
	order := v.Compare(c.version)
	switch c.operator {
	case "=":
		return order == 0
	case "!=":
		return order != 0
	case ">":
		return order > 0
	case "<":
		return order < 0
	case ">=":
		return order >= 0
	case "<=":
		return order <= 0
	default: // "~>", the only other operator that parseConstraint produces.
		return order >= 0 && v.release().Compare(c.version.bump()) < 0
	}
}

// String returns the constraints as "operator version", separated by ", ".
func (r Requirement) String() string {
	list := r.list()
	parts := make([]string, len(list))
	for i, c := range list {
		parts[i] = c.operator + " " + c.version.String()
	}
	return strings.Join(parts, ", ")
}
