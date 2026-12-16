package operators

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"github.com/Endika/tfmutate/internal/domain"
)

// contractSpecs returns the contract group of the catalog.
func contractSpecs() []Spec {
	return []Spec{
		{
			Name: "remove_postcondition", Group: GroupContract, OnByDefault: true,
			Build: func(Settings) domain.Operator {
				return BlockRemoval{Keywords: []string{"postcondition"}}
			},
		},
		{
			Name: "remove_check", Group: GroupContract, OnByDefault: true,
			Build: func(Settings) domain.Operator {
				return BlockRemoval{Keywords: []string{"check"}, Scope: Scope{TopLevel: true}}
			},
		},
		{
			Name: "remove_assert", Group: GroupContract, OnByDefault: true,
			Build: func(Settings) domain.Operator {
				return BlockRemoval{Keywords: []string{"assert"}, Scope: Scope{Parent: "check", KeepLast: true}}
			},
		},
		{
			Name: "flip_nullable", Group: GroupContract, OnByDefault: true,
			Build: func(Settings) domain.Operator {
				return SecurityFlip{
					Attrs: []string{"nullable"}, Label: "flip nullable", Blocks: []string{"variable"},
				}
			},
		},
		{
			Name: "flip_variable_default", Group: GroupContract,
			Build: func(Settings) domain.Operator { return VariableDefaultFlip{} },
		},
		{
			Name: "remove_optional_default", Group: GroupContract,
			Build: func(Settings) domain.Operator { return OptionalDefaultRemoval{} },
		},
		{
			Name: "loosen_type", Group: GroupContract,
			Build: func(Settings) domain.Operator { return TypeLoosening{} },
		},
	}
}

// variableAttr is one attribute of a top-level variable block with the
// variable's name.
type variableAttr struct {
	name string
	attr *hclsyntax.Attribute
}

// variableAttrs returns the attribute called attr of every top-level variable
// block that has it, ordered by offset.
func variableAttrs(src []byte, file, attr string) ([]variableAttr, error) {
	root, err := parseBody(src, file)
	if err != nil {
		return nil, err
	}
	var out []variableAttr
	for _, blk := range root.Blocks {
		if blk.Type != "variable" || len(blk.Labels) != 1 {
			continue
		}
		if a, ok := blk.Body.Attributes[attr]; ok {
			out = append(out, variableAttr{blk.Labels[0], a})
		}
	}
	sortByOffset(out, func(v variableAttr) int { return v.attr.SrcRange.Start.Byte })
	return out, nil
}

// VariableDefaultFlip inverts a default that is a literal true or false in a
// top-level variable block.
type VariableDefaultFlip struct{}

// Mutate implements domain.Operator.
func (VariableDefaultFlip) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	vars, err := variableAttrs(src, file, "default")
	if err != nil {
		return nil, err
	}
	var out []domain.Mutant
	for _, v := range vars {
		lit, ok := v.attr.Expr.(*hclsyntax.LiteralValueExpr)
		if !ok || lit.Val.Type() != cty.Bool {
			continue
		}
		repl := "true"
		if lit.Val.True() {
			repl = "false"
		}
		r := lit.Range()
		desc := fmt.Sprintf("flip default of variable %q", v.name)
		out = append(out, attrMutant(file, src, v.attr, desc,
			splice(src, r.Start.Byte, r.End.Byte, repl)))
	}
	return out, nil
}

// OptionalDefaultRemoval turns each optional(T, default) call in the type of a
// top-level variable into optional(T), one call at a time.
type OptionalDefaultRemoval struct{}

// Mutate implements domain.Operator.
func (OptionalDefaultRemoval) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	vars, err := variableAttrs(src, file, "type")
	if err != nil {
		return nil, err
	}
	var out []domain.Mutant
	for _, v := range vars {
		keys := map[hclsyntax.Expression]string{}
		var calls []*hclsyntax.FunctionCallExpr
		_ = hclsyntax.VisitAll(v.attr.Expr, func(n hclsyntax.Node) hcl.Diagnostics {
			switch n := n.(type) {
			case *hclsyntax.ObjectConsExpr:
				for _, it := range n.Items {
					if key, ok := literalKey(src, it.KeyExpr); ok {
						keys[it.ValueExpr] = key
					}
				}
			case *hclsyntax.FunctionCallExpr:
				if n.Name == "optional" && len(n.Args) == 2 {
					calls = append(calls, n)
				}
			}
			return nil
		})
		sortByOffset(calls, func(c *hclsyntax.FunctionCallExpr) int { return c.Range().Start.Byte })
		for _, c := range calls {
			from, to := c.Args[0].Range().End.Byte, c.Args[1].Range().End.Byte
			// Take a trailing comma too, so optional(T, d,) becomes optional(T).
			rest := src[to:]
			trimmed := bytes.TrimLeft(rest, " \t\r\n")
			if bytes.HasPrefix(trimmed, []byte(",")) {
				to += len(rest) - len(trimmed) + 1
			}
			site, ok := keys[c]
			if !ok {
				r := c.Args[0].Range()
				site = strings.Join(strings.Fields(string(src[r.Start.Byte:r.End.Byte])), " ")
			}
			out = append(out, newMutant(src, file, c.Range().Start.Byte,
				fmt.Sprintf("remove optional default of %q", site), splice(src, from, to, "")))
		}
	}
	return out, nil
}

// TypeLoosening replaces the type constraint of a top-level variable with any.
type TypeLoosening struct{}

// Mutate implements domain.Operator.
func (TypeLoosening) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	vars, err := variableAttrs(src, file, "type")
	if err != nil {
		return nil, err
	}
	var out []domain.Mutant
	for _, v := range vars {
		r := v.attr.Expr.Range()
		if string(src[r.Start.Byte:r.End.Byte]) == "any" {
			continue
		}
		out = append(out, attrMutant(file, src, v.attr, fmt.Sprintf("loosen type of variable %q", v.name),
			splice(src, r.Start.Byte, r.End.Byte, "any")))
	}
	return out, nil
}
