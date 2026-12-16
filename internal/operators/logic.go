package operators

import (
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/Endika/tfmutate/internal/domain"
)

// logicSpecs returns the logic group of the catalog. The group itself is opt-in
// (it is not in the default groups), so its operators are default inside it.
func logicSpecs() []Spec {
	return []Spec{
		{
			Name: "ternary_swap", Group: GroupLogic, OnByDefault: true,
			Build: func(Settings) domain.Operator { return TernarySwap{} },
		},
		{
			Name: "expression_operator_swap", Group: GroupLogic, OnByDefault: true,
			Build: func(Settings) domain.Operator { return ExpressionOperatorSwap{} },
		},
		{
			Name: "remove_depends_on", Group: GroupLogic, OnByDefault: true,
			Build: func(Settings) domain.Operator { return AttributeRemoval{Attrs: []string{"depends_on"}} },
		},
		{
			Name: "ignore_changes_removal", Group: GroupLogic, OnByDefault: true,
			Build: func(Settings) domain.Operator { return IgnoreChangesRemoval{} },
		},
	}
}

// maxTernaryDescription caps the condition text of a ternary description.
const maxTernaryDescription = 60

// expressionNodes returns every node of kind T found in the attributes that
// keep returns true for, ordered by offset. Strings and comments are not
// walked, but the interpolations of templates are.
func expressionNodes[T hclsyntax.Node](
	src []byte, file string, keep func(*hclsyntax.Attribute) bool,
) ([]T, error) {
	attrs, err := attributes(src, file, nil)
	if err != nil {
		return nil, err
	}
	var out []T
	for _, a := range attrs {
		if keep(a) {
			_ = hclsyntax.VisitAll(a.Expr, func(n hclsyntax.Node) hcl.Diagnostics {
				if v, ok := n.(T); ok {
					out = append(out, v)
				}
				return nil
			})
		}
	}
	sortByOffset(out, func(n T) int { return n.Range().Start.Byte })
	return out, nil
}

// conditionText is the source of a ternary's condition on one line, cut to
// maxTernaryDescription characters.
func conditionText(src []byte, r hcl.Range) string {
	cond := strings.Join(strings.Fields(string(src[r.Start.Byte:r.End.Byte])), " ")
	if runes := []rune(cond); len(runes) > maxTernaryDescription {
		return string(runes[:maxTernaryDescription]) + "..."
	}
	return cond
}

// TernarySwap exchanges the two results of each conditional expression
// (cond ? a : b becomes cond ? b : a), wherever it appears.
type TernarySwap struct{}

// Mutate implements domain.Operator.
func (TernarySwap) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	nodes, err := expressionNodes[*hclsyntax.ConditionalExpr](src, file,
		func(*hclsyntax.Attribute) bool { return true })
	if err != nil {
		return nil, err
	}
	var out []domain.Mutant
	for _, n := range nodes {
		t, f := n.TrueResult.Range(), n.FalseResult.Range()
		trueText, falseText := string(src[t.Start.Byte:t.End.Byte]), string(src[f.Start.Byte:f.End.Byte])
		if trueText != falseText {
			// The false result comes last in the source: its range is cut after
			// the true one, whose offsets stay valid in the original text.
			text := string(src[:t.Start.Byte]) + falseText + string(src[t.End.Byte:f.Start.Byte]) +
				trueText + string(src[f.End.Byte:])
			out = append(out, newMutant(src, file, n.Range().Start.Byte,
				"ternary swap "+conditionText(src, n.Condition.Range()), text))
		}
	}
	return out, nil
}

// operatorSwap is the replacement of one binary operator.
type operatorSwap struct {
	token    hclsyntax.TokenType
	from, to string
}

// expressionSwaps are the swaps of compare_swap and boolean_swap, by operator.
var expressionSwaps = map[*hclsyntax.Operation]operatorSwap{
	hclsyntax.OpEqual:              {hclsyntax.TokenEqualOp, "==", "!="},
	hclsyntax.OpNotEqual:           {hclsyntax.TokenNotEqual, "!=", "=="},
	hclsyntax.OpLessThanOrEqual:    {hclsyntax.TokenLessThanEq, "<=", ">"},
	hclsyntax.OpGreaterThanOrEqual: {hclsyntax.TokenGreaterThanEq, ">=", "<"},
	hclsyntax.OpGreaterThan:        {hclsyntax.TokenGreaterThan, ">", ">="},
	hclsyntax.OpLessThan:           {hclsyntax.TokenLessThan, "<", "<="},
	hclsyntax.OpLogicalAnd:         {hclsyntax.TokenAnd, "&&", "||"},
	hclsyntax.OpLogicalOr:          {hclsyntax.TokenOr, "||", "&&"},
}

// hit is a mutant with the offset of the edit that makes it.
type hit struct {
	off int
	m   domain.Mutant
}

// operatorToken returns the first token of the kind that lies within [from, to).
func operatorToken(toks []token, kind hclsyntax.TokenType, from, to int) (token, bool) {
	for _, t := range toks {
		if t.kind == kind && t.Start >= from && t.End <= to {
			return t, true
		}
	}
	return token{}, false
}

// ExpressionOperatorSwap applies the swaps of compare_swap and boolean_swap to
// the binary operators found outside the condition attributes, which core
// already covers. It edits the operator token itself, so nothing inside a
// string or comment is touched.
type ExpressionOperatorSwap struct{}

// Mutate implements domain.Operator.
func (ExpressionOperatorSwap) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	nodes, err := expressionNodes[*hclsyntax.BinaryOpExpr](src, file,
		func(a *hclsyntax.Attribute) bool { return a.Name != "condition" })
	if err != nil {
		return nil, err
	}
	var kinds []hclsyntax.TokenType
	for _, s := range expressionSwaps {
		kinds = append(kinds, s.token)
	}
	toks := lex(src, file, kinds...)
	var hits []hit
	for _, n := range nodes {
		// Arithmetic and the like have no swap.
		if sw, ok := expressionSwaps[n.Op]; ok {
			from, to := n.LHS.Range().End.Byte, n.RHS.Range().Start.Byte
			if t, found := operatorToken(toks, sw.token, from, to); found {
				hits = append(hits, hit{t.Start, newMutant(src, file, t.Start,
					sw.from+" -> "+sw.to, splice(src, t.Start, t.End, sw.to))})
			}
		}
	}
	// Nested operators start at different places than their nodes do: order by
	// the operator itself.
	sortByOffset(hits, func(h hit) int { return h.off })
	var out []domain.Mutant
	for _, h := range hits {
		out = append(out, h.m)
	}
	return out, nil
}

// IgnoreChangesRemoval removes, one at a time, each element of the list of an
// ignore_changes attribute of a lifecycle block. ignore_changes = all is left
// alone.
type IgnoreChangesRemoval struct{}

// Mutate implements domain.Operator.
func (IgnoreChangesRemoval) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	var lists []*hclsyntax.TupleConsExpr
	err := walkFile(src, file, func(at site) {
		if at.parentType() != "lifecycle" {
			return
		}
		if a, ok := at.body.Attributes["ignore_changes"]; ok {
			if list, ok := a.Expr.(*hclsyntax.TupleConsExpr); ok {
				lists = append(lists, list)
			}
		}
	})
	if err != nil {
		return nil, err
	}
	sortByOffset(lists, func(l *hclsyntax.TupleConsExpr) int { return l.Range().Start.Byte })
	var out []domain.Mutant
	for _, list := range lists {
		for _, el := range list.Exprs {
			r := el.Range()
			start, end := elementRemovalRange(src, Span{r.Start.Byte, r.End.Byte})
			text := splice(src, start, end, "")
			if parses(text, file) {
				name := strings.Join(strings.Fields(string(src[r.Start.Byte:r.End.Byte])), " ")
				out = append(out, newMutant(src, file, r.Start.Byte, "ignore_changes remove "+name, text))
			}
		}
	}
	return out, nil
}
