package hclfile

import (
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"github.com/NoobforAl/vgo/internal/config/source"
)

const accepted = "only literal values are accepted: strings, numbers, true, false, null, lists and objects"

// value reads a literal. Anything else is reported and read as null. The
// expression is never evaluated with variables, functions or operators.
func (r *reader) value(e hclsyntax.Expression) source.Value {
	null := source.Value{Kind: source.Null, Pos: r.pos(e.Range())}
	switch x := e.(type) {
	case *hclsyntax.LiteralValueExpr:
		switch {
		case x.Val.IsNull():
			return null
		case x.Val.Type() == cty.Bool:
			return source.Value{Kind: source.Bool, Bool: x.Val.True(), Pos: null.Pos}
		case x.Val.Type() == cty.String:
			return source.Value{Kind: source.String, Str: x.Val.AsString(), Pos: null.Pos}
		case x.Val.Type() == cty.Number:
			return r.numberValue(x.Val.AsBigFloat(), e.Range())
		}
	case *hclsyntax.TemplateExpr:
		return r.template(x)
	case *hclsyntax.TemplateWrapExpr:
		r.interpolation(x.Range())
		return null
	case *hclsyntax.ParenthesesExpr:
		return r.value(x.Expression)
	case *hclsyntax.UnaryOpExpr:
		if f, ok := number(x); ok {
			return r.numberValue(f, e.Range())
		}
	case *hclsyntax.TupleConsExpr:
		v := source.Value{Kind: source.List, Pos: null.Pos}
		for _, el := range x.Exprs {
			v.List = append(v.List, r.value(el))
		}
		return v
	case *hclsyntax.ObjectConsExpr:
		return r.objectValue(x)
	case *hclsyntax.ScopeTraversalExpr:
		r.errorf(x.Range(), "variables are not supported; %s (put text in quotes)", accepted)
		return null
	case *hclsyntax.FunctionCallExpr:
		r.errorf(x.Range(), "functions are not supported; %s", accepted)
		return null
	}
	r.errorf(e.Range(), "expressions are not supported; %s", accepted)
	return null
}

func (r *reader) interpolation(rng hcl.Range) {
	r.errorf(rng, `interpolation is not supported; write "$${" for a literal "${"`)
}

// template joins the parts of a string or heredoc without interpolation.
func (r *reader) template(e *hclsyntax.TemplateExpr) source.Value {
	var b strings.Builder
	for _, part := range e.Parts {
		lit, ok := part.(*hclsyntax.LiteralValueExpr)
		if !ok || lit.Val.IsNull() || lit.Val.Type() != cty.String {
			r.interpolation(part.Range())
			break
		}
		b.WriteString(lit.Val.AsString())
	}
	return source.Value{Kind: source.String, Str: b.String(), Pos: r.pos(e.Range())}
}

// number returns the value of a number literal, which may be negated.
func number(e hclsyntax.Expression) (*big.Float, bool) {
	switch x := e.(type) {
	case *hclsyntax.LiteralValueExpr:
		if !x.Val.IsNull() && x.Val.Type() == cty.Number {
			return x.Val.AsBigFloat(), true
		}
	case *hclsyntax.ParenthesesExpr:
		return number(x.Expression)
	case *hclsyntax.UnaryOpExpr:
		if x.Op == hclsyntax.OpNegate {
			if f, ok := number(x.Val); ok {
				return new(big.Float).Neg(f), true
			}
		}
	}
	return nil, false
}

// numberValue makes a whole number an Int and any other a Float.
func (r *reader) numberValue(f *big.Float, rng hcl.Range) source.Value {
	v := source.Value{Pos: r.pos(rng)}
	if f.IsInt() {
		// Int64 does not expand huge exponents, unlike Int.
		i, accuracy := f.Int64()
		if accuracy == big.Exact {
			v.Kind, v.Int = source.Int, i
			return v
		}
	} else if x, _ := f.Float64(); !math.IsInf(x, 0) && x != 0 {
		v.Kind, v.Float = source.Float, x
		return v
	}
	r.errorf(rng, "the number is out of range")
	v.Kind = source.Null
	return v
}

// objectValue keeps the keys in the order written. A repeated key takes the last
// value at the position of the first.
func (r *reader) objectValue(e *hclsyntax.ObjectConsExpr) source.Value {
	v := source.Value{Kind: source.Map, Pos: r.pos(e.Range())}
	index := map[string]int{}
	for _, item := range e.Items {
		key, ok := r.key(item.KeyExpr)
		entry := source.Entry{Key: key, Value: r.value(item.ValueExpr), Pos: r.pos(item.KeyExpr.Range())}
		if !ok {
			continue
		}
		if i, seen := index[key]; seen {
			v.Map[i].Value = entry.Value
			continue
		}
		index[key] = len(v.Map)
		v.Map = append(v.Map, entry)
	}
	return v
}

// key reads an object key: a bare name, a string, a number or a boolean.
func (r *reader) key(e hclsyntax.Expression) (string, bool) {
	if k, ok := e.(*hclsyntax.ObjectConsKeyExpr); ok {
		if name := hcl.ExprAsKeyword(k.Wrapped); name != "" && !k.ForceNonLiteral {
			return name, true
		}
		e = k.Wrapped
	}
	before := len(r.errs)
	v := r.value(e)
	if len(r.errs) > before {
		return "", false
	}
	switch v.Kind {
	case source.String:
		return v.Str, true
	case source.Int:
		return strconv.FormatInt(v.Int, 10), true
	case source.Float:
		return strconv.FormatFloat(v.Float, 'g', -1, 64), true
	case source.Bool:
		return strconv.FormatBool(v.Bool), true
	}
	r.errorf(e.Range(), "an object key must be a name or a string")
	return "", false
}
