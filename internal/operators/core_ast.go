package operators

import (
	"fmt"
	"math/big"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"github.com/Endika/tfmutate/internal/domain"
)

// conditionNodes returns every node of the given kind found in the condition
// expressions, ordered by offset. Strings and comments are never nodes, so
// nothing inside them is picked.
func conditionNodes[T hclsyntax.Node](src []byte, file string) ([]T, error) {
	exprs, err := conditionExprs(src, file)
	if err != nil {
		return nil, err
	}
	var out []T
	for _, e := range exprs {
		_ = hclsyntax.VisitAll(e, func(n hclsyntax.Node) hcl.Diagnostics {
			if v, ok := n.(T); ok {
				out = append(out, v)
			}
			return nil
		})
	}
	sortByOffset(out, func(n T) int { return n.Range().Start.Byte })
	return out, nil
}

func newMutant(src []byte, file string, off int, desc, text string) domain.Mutant {
	line := lineOf(src, off)
	return domain.Mutant{
		File: file, Line: line, Description: desc,
		SourceLine: sourceLine(src, line), MutatedText: text,
	}
}

func parses(text, file string) bool {
	_, diags := hclsyntax.ParseConfig([]byte(text), file, hcl.InitialPos)
	return !diags.HasErrors()
}

var comparisons = map[*hclsyntax.Operation]bool{
	hclsyntax.OpEqual: true, hclsyntax.OpNotEqual: true, hclsyntax.OpLessThan: true,
	hclsyntax.OpLessThanOrEqual: true, hclsyntax.OpGreaterThan: true,
	hclsyntax.OpGreaterThanOrEqual: true,
}

// NumberShift shifts by one the integer literal that is a direct operand of a
// comparison inside a condition. It never goes below zero.
type NumberShift struct{}

// Mutate implements domain.Operator.
func (NumberShift) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	ops, err := conditionNodes[*hclsyntax.BinaryOpExpr](src, file)
	if err != nil {
		return nil, err
	}
	var out []domain.Mutant
	for _, op := range ops {
		if !comparisons[op.Op] {
			continue
		}
		for _, operand := range []hclsyntax.Expression{op.LHS, op.RHS} {
			lit, ok := operand.(*hclsyntax.LiteralValueExpr)
			if !ok || !lit.Val.Type().Equals(cty.Number) {
				continue
			}
			n, acc := lit.Val.AsBigFloat().Int64()
			if acc != big.Exact {
				continue
			}
			r := lit.Range()
			text := string(src[r.Start.Byte:r.End.Byte])
			shifts := []int64{n + 1}
			if n > 0 {
				shifts = []int64{n - 1, n + 1}
			}
			for _, v := range shifts {
				out = append(out, newMutant(src, file, r.Start.Byte,
					fmt.Sprintf("number %s -> %d", text, v), splice(src, r.Start.Byte, r.End.Byte, fmt.Sprint(v))))
			}
		}
	}
	return out, nil
}

// ContainsElementRemoval removes, one at a time, each element of the literal
// list that contains(...) takes as first argument (two elements or more).
type ContainsElementRemoval struct{}

// Mutate implements domain.Operator.
func (ContainsElementRemoval) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	calls, err := conditionNodes[*hclsyntax.FunctionCallExpr](src, file)
	if err != nil {
		return nil, err
	}
	var out []domain.Mutant
	for _, call := range calls {
		if call.Name != "contains" || len(call.Args) == 0 {
			continue
		}
		list, ok := call.Args[0].(*hclsyntax.TupleConsExpr)
		if !ok || len(list.Exprs) < 2 {
			continue
		}
		for _, el := range list.Exprs {
			r := el.Range()
			start, end := elementRemovalRange(src, Span{r.Start.Byte, r.End.Byte})
			text := splice(src, start, end, "")
			if parses(text, file) {
				out = append(out, newMutant(src, file, r.Start.Byte,
					"contains remove "+string(src[r.Start.Byte:r.End.Byte]), text))
			}
		}
	}
	return out, nil
}

// RegexAnchor loosens the literal pattern of regex(...) and regexall(...) in a
// condition: it drops the leading ^, drops the trailing $ and turns each
// unescaped + into *.
type RegexAnchor struct{}

// unit is one character of the value of a string literal and the source bytes
// that spell it (an escape such as \\ takes two).
type unit struct {
	char       byte
	start, end int
}

// literalUnits splits the body of a quoted string (the bytes between the
// quotes, from..to) into the characters of its value.
func literalUnits(src []byte, from, to int) []unit {
	var us []unit
	for i := from; i < to; {
		n := 1
		if src[i] == '\\' {
			n = 2
		}
		u := unit{char: src[i], start: i, end: i + n}
		if n == 2 {
			// Only the escapes of a backslash and a quote stand for one plain
			// character; any other escape is kept out of the analysis.
			switch src[i+1] {
			case '\\', '"':
				u.char = src[i+1]
			default:
				u.char = 0
			}
		}
		us = append(us, u)
		i += n
	}
	return us
}

// Mutate implements domain.Operator.
func (RegexAnchor) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	calls, err := conditionNodes[*hclsyntax.FunctionCallExpr](src, file)
	if err != nil {
		return nil, err
	}
	var out []domain.Mutant
	for _, call := range calls {
		if (call.Name != "regex" && call.Name != "regexall") || len(call.Args) == 0 {
			continue
		}
		tpl, ok := call.Args[0].(*hclsyntax.TemplateExpr)
		r := call.Args[0].Range()
		if !ok || !tpl.IsStringLiteral() || src[r.Start.Byte] != '"' {
			continue
		}
		us := literalUnits(src, r.Start.Byte+1, r.End.Byte-1)
		drop := func(desc string, u unit, repl string) {
			out = append(out, newMutant(src, file, u.start, desc, splice(src, u.start, u.end, repl)))
		}
		escaped := make([]bool, len(us))
		inClass := make([]bool, len(us))
		esc, class := false, false
		for i, u := range us {
			escaped[i], inClass[i] = esc, class
			switch {
			case esc:
				esc = false
			case u.char == '\\':
				esc = true
			case u.char == '[':
				class = true
			case u.char == ']':
				class = false
			}
		}
		if n := len(us); n > 0 && us[0].char == '^' {
			drop("regex remove ^", us[0], "")
		}
		if n := len(us); n > 0 && us[n-1].char == '$' && !escaped[n-1] && !inClass[n-1] {
			drop("regex remove $", us[n-1], "")
		}
		for i, u := range us {
			if u.char == '+' && !escaped[i] && !inClass[i] {
				drop("regex + -> *", u, "*")
			}
		}
	}
	return out, nil
}
