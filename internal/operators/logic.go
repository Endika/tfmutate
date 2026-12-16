package operators

import (
	"slices"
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
			Build: func(Settings) domain.Operator {
				return BinaryOperatorSwap{Swaps: binarySwaps, InCondition: false}
			},
		},
		{
			Name: "remove_depends_on", Group: GroupLogic, OnByDefault: true,
			// On resource and output blocks it never changes a plan.
			Build: func(Settings) domain.Operator {
				return AttributeRemoval{Attrs: []string{"depends_on"}, Blocks: []string{"data", "module"}}
			},
		},
		{
			Name: "ignore_changes_removal", Group: GroupLogic,
			Build: func(Settings) domain.Operator { return IgnoreChangesRemoval{} },
		},
	}
}

// maxTernaryDescription caps the condition text of a ternary description.
const maxTernaryDescription = 60

// expressionNodes returns every node of kind T found in the attributes that
// keep returns true for, ordered by offset.
func expressionNodes[T hclsyntax.Node](
	src []byte, file string, keep func(*hclsyntax.Attribute) bool,
) ([]T, error) {
	attrs, err := attributes(src, file, nil)
	if err != nil {
		return nil, err
	}
	var exprs []hclsyntax.Expression
	for _, a := range attrs {
		if keep(a) {
			exprs = append(exprs, a.Expr)
		}
	}
	return nodesIn[T](exprs), nil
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

// coveredByAnotherOperator tells whether swapping the results of the ternary
// duplicates a mutant that another operator already makes. A condition that is
// a ==, !=, <= or >= comparison is negated by the operator swap of core (inside
// a condition attribute) or of expression_operator_swap (outside), and
// swapping the branches is the same change. Inside a condition attribute, a
// condition that is a negation is covered by remove_negation.
func coveredByAnotherOperator(c *hclsyntax.ConditionalExpr, inConditionAttr bool) bool {
	switch e := unparenthesized(c.Condition).(type) {
	case *hclsyntax.BinaryOpExpr:
		return slices.Contains(exactNegations, e.Op)
	case *hclsyntax.UnaryOpExpr:
		return inConditionAttr && e.Op == hclsyntax.OpLogicalNot
	}
	return false
}

// unparenthesized strips the parentheses around an expression.
func unparenthesized(e hclsyntax.Expression) hclsyntax.Expression {
	if p, ok := e.(*hclsyntax.ParenthesesExpr); ok {
		return unparenthesized(p.Expression)
	}
	return e
}

// exactNegations are the comparisons whose swap is their logical negation.
var exactNegations = []*hclsyntax.Operation{
	hclsyntax.OpEqual, hclsyntax.OpNotEqual,
	hclsyntax.OpLessThanOrEqual, hclsyntax.OpGreaterThanOrEqual,
}

// TernarySwap exchanges the two results of each conditional expression
// (cond ? a : b becomes cond ? b : a), wherever it appears, except where the
// swap duplicates the mutant of another operator (see coveredByAnotherOperator).
type TernarySwap struct{}

// Mutate implements domain.Operator.
func (TernarySwap) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	nodes, err := expressionNodes[*hclsyntax.ConditionalExpr](src, file,
		func(*hclsyntax.Attribute) bool { return true })
	if err != nil {
		return nil, err
	}
	conds, err := conditionNodes[*hclsyntax.ConditionalExpr](src, file)
	if err != nil {
		return nil, err
	}
	// The files are parsed once per call above, so nodes are told apart by offset.
	inCondition := map[int]bool{}
	for _, c := range conds {
		inCondition[c.Range().Start.Byte] = true
	}
	var out []domain.Mutant
	for _, n := range nodes {
		t, f := n.TrueResult.Range(), n.FalseResult.Range()
		trueText, falseText := string(src[t.Start.Byte:t.End.Byte]), string(src[f.Start.Byte:f.End.Byte])
		if trueText != falseText && !coveredByAnotherOperator(n, inCondition[n.Range().Start.Byte]) {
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

// binaryTokens returns the lexer tokens of the swaps.
func binaryTokens(swaps []binarySwap) []hclsyntax.TokenType {
	var kinds []hclsyntax.TokenType
	for _, s := range swaps {
		kinds = append(kinds, s.token)
	}
	return kinds
}

// swapOf returns the swap of the operation, if the table has one.
func swapOf(swaps []binarySwap, op *hclsyntax.Operation) (binarySwap, bool) {
	i := slices.IndexFunc(swaps, func(s binarySwap) bool { return s.op == op })
	if i < 0 {
		return binarySwap{}, false
	}
	return swaps[i], true
}

// offsetMutant is a mutant with the offset of the edit that makes it.
type offsetMutant struct {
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

// BinaryOperatorSwap replaces the binary operators listed in Swaps, inside the
// condition attributes when InCondition is set and outside them otherwise. It
// edits the operator token itself, so spacing does not matter and nothing
// inside a string or comment is touched.
type BinaryOperatorSwap struct {
	Swaps       []binarySwap
	InCondition bool
}

// Mutate implements domain.Operator.
func (o BinaryOperatorSwap) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	nodes, err := o.nodes(src, file)
	if err != nil {
		return nil, err
	}
	toks := lex(src, file, binaryTokens(o.Swaps)...)
	var hits []offsetMutant
	for _, n := range nodes {
		// Operators outside the table (arithmetic and the like) have no swap.
		if sw, ok := swapOf(o.Swaps, n.Op); ok {
			from, to := n.LHS.Range().End.Byte, n.RHS.Range().Start.Byte
			if t, found := operatorToken(toks, sw.token, from, to); found {
				hits = append(hits, offsetMutant{t.Start, newMutant(src, file, t.Start,
					sw.from+" -> "+sw.to, splice(src, t.Start, t.End, sw.to))})
			}
		}
	}
	// Nested operators start at different places than their nodes do: order by
	// the operator itself.
	sortByOffset(hits, func(h offsetMutant) int { return h.off })
	var out []domain.Mutant
	for _, h := range hits {
		out = append(out, h.m)
	}
	return out, nil
}

// nodes returns the binary operations on the side of the condition attributes
// the operator works on.
func (o BinaryOperatorSwap) nodes(src []byte, file string) ([]*hclsyntax.BinaryOpExpr, error) {
	if o.InCondition {
		return conditionNodes[*hclsyntax.BinaryOpExpr](src, file)
	}
	return expressionNodes[*hclsyntax.BinaryOpExpr](src, file,
		func(a *hclsyntax.Attribute) bool { return a.Name != conditionAttr })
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
				out = append(out, newMutant(src, file, r.Start.Byte,
					"ignore_changes remove "+string(src[r.Start.Byte:r.End.Byte]), text))
			}
		}
	}
	return out, nil
}
