package operators

import (
	"slices"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"github.com/Endika/tfmutate/internal/domain"
)

// Default attribute lists of the security group.
var (
	securityFlipAttrs = []string{
		"encrypted", "storage_encrypted", "enable_key_rotation", "bucket_key_enabled",
		"deletion_protection", "prevent_destroy", "block_public_acls", "block_public_policy",
		"ignore_public_acls", "restrict_public_buckets", "force_destroy", "publicly_accessible",
		"sensitive",
	}
	securityKMSAttrs = []string{"kms_key_id", "kms_key_arn", "kms_master_key_id", "kms_key"}
)

// SecurityFlip inverts a literal true/false value of the listed attributes.
// Label overrides the description (default "flip <attr>"); Blocks, when set,
// restricts the flip to attributes directly inside top-level blocks of those types.
type SecurityFlip struct {
	Attrs  []string
	Label  string
	Blocks []string
}

// Mutate implements domain.Operator.
func (o SecurityFlip) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	var attrs []*hclsyntax.Attribute
	var err error
	if len(o.Blocks) > 0 {
		attrs, err = topLevelBlockAttributes(src, file, o.Blocks)
	} else {
		attrs, err = attributes(src, file, nil)
	}
	if err != nil {
		return nil, err
	}
	var out []domain.Mutant
	for _, a := range attrs {
		lit, ok := a.Expr.(*hclsyntax.LiteralValueExpr)
		if !ok || !slices.Contains(o.Attrs, a.Name) || lit.Val.Type() != cty.Bool {
			continue
		}
		repl := "true"
		if lit.Val.True() {
			repl = "false"
		}
		r := lit.Range()
		label := o.Label
		if label == "" {
			label = "flip " + a.Name
		}
		out = append(out, attrMutant(file, src, a, label, splice(src, r.Start.Byte, r.End.Byte, repl)))
	}
	return out, nil
}

// AttributeRemoval removes each listed attribute, one at a time.
type AttributeRemoval struct{ Attrs []string }

// Mutate implements domain.Operator.
func (o AttributeRemoval) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	attrs, err := attributes(src, file, nil)
	if err != nil {
		return nil, err
	}
	var out []domain.Mutant
	for _, a := range attrs {
		if !slices.Contains(o.Attrs, a.Name) {
			continue
		}
		start, end := attributeLineRange(src, a)
		out = append(out, attrMutant(file, src, a, "remove "+a.Name, splice(src, start, end, "")))
	}
	return out, nil
}

// attributeLineRange returns the whole line(s) of the attribute, newline and
// trailing comment included, when it is alone on them; otherwise just the
// attribute's range (single-line blocks such as `{ kms_key_id = x }`).
func attributeLineRange(src []byte, a *hclsyntax.Attribute) (start, end int) {
	start, end, _ = wholeLines(src, a.SrcRange.Start.Byte, a.Expr.Range().End.Byte)
	return start, end
}

// ValueSwap replaces, for each swap in order, the string literal From of the
// attribute Attr with To. The description reads "Attr From -> To".
type ValueSwap struct{ Swaps []Swap }

// Mutate implements domain.Operator.
func (o ValueSwap) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	attrs, err := attributes(src, file, nil)
	if err != nil {
		return nil, err
	}
	var out []domain.Mutant
	for _, sw := range o.Swaps {
		for _, a := range attrs {
			if a.Name != sw.Attr {
				continue
			}
			if v, ok := stringLiteral(a.Expr); !ok || v != sw.From {
				continue
			}
			r := a.Expr.Range()
			mutated := splice(src, r.Start.Byte, r.End.Byte, `"`+sw.To+`"`)
			out = append(out, attrMutant(file, src, a, sw.Attr+" "+sw.From+" -> "+sw.To, mutated))
		}
	}
	return out, nil
}

func attrMutant(file string, src []byte, a *hclsyntax.Attribute,
	desc, mutated string) domain.Mutant {
	line := lineOf(src, a.SrcRange.Start.Byte)
	return domain.Mutant{
		File: file, Line: line, Description: desc,
		SourceLine: sourceLine(src, line), MutatedText: mutated,
	}
}

// securitySpecs returns the security group of the catalog.
func securitySpecs() []Spec {
	return []Spec{
		{
			Name: "flip_bool", Group: GroupSecurity, OnByDefault: true,
			Lists: []ListSpec{{Name: "attributes", Default: securityFlipAttrs}},
			Build: func(s Settings) domain.Operator {
				return SecurityFlip{Attrs: mergeUnique(s.Lists["attributes"], s.Opts.SecurityAttributesExtra)}
			},
		},
		{
			Name: "remove_kms", Group: GroupSecurity, OnByDefault: true,
			Lists: []ListSpec{{Name: "attributes", Default: securityKMSAttrs}},
			Build: func(s Settings) domain.Operator {
				return AttributeRemoval{Attrs: s.Lists["attributes"]}
			},
		},
		{
			Name: "value_swap", Group: GroupSecurity, OnByDefault: true,
			Lists: []ListSpec{{Name: "swaps", Kind: KindSwaps, DefaultSwaps: []Swap{
				{Attr: "sse_algorithm", From: "aws:kms", To: "AES256"},
				{Attr: "sse_algorithm", From: "aws:kms:dsse", To: "AES256"},
			}}},
			Build: func(s Settings) domain.Operator { return ValueSwap{Swaps: s.Swaps} },
		},
	}
}
