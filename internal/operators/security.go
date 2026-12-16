package operators

import (
	"net/netip"
	"slices"

	"github.com/hashicorp/hcl/v2"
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
	securityFlipExtendedAttrs = []string{
		"skip_final_snapshot", "multi_az", "map_public_ip_on_launch",
		"associate_public_ip_address", "enable_dns_support", "enable_dns_hostnames",
		"enabled",
	}
	securityCIDRAttrs = []string{
		"cidr_blocks", "ipv6_cidr_blocks", "cidr_ipv4", "cidr_ipv6", "public_access_cidrs",
	}
	awsValueSwaps = []Swap{
		{Attr: "effect", From: "Deny", To: "Allow"},
		{Attr: "Effect", From: "Deny", To: "Allow"},
		{Attr: "http_tokens", From: "required", To: "optional"},
		{Attr: "viewer_protocol_policy", From: "redirect-to-https", To: "allow-all"},
		{Attr: "viewer_protocol_policy", From: "https-only", To: "allow-all"},
		{Attr: "protocol", From: "HTTPS", To: "HTTP"},
		{Attr: "status", From: "Enabled", To: "Disabled"},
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
		if !slices.Contains(o.Attrs, a.Name) {
			continue
		}
		r, repl, ok := boolFlip(a.Expr)
		if !ok {
			continue
		}
		label := o.Label
		if label == "" {
			label = "flip " + a.Name
		}
		out = append(out, attrMutant(file, src, a, label, splice(src, r.Start.Byte, r.End.Byte, repl)))
	}
	return out, nil
}

// boolFlip returns the range of a literal true or false expression and the
// opposite literal; ok is false for any other expression.
func boolFlip(e hclsyntax.Expression) (r hcl.Range, repl string, ok bool) {
	lit, isLit := e.(*hclsyntax.LiteralValueExpr)
	if !isLit || lit.Val.Type() != cty.Bool {
		return r, "", false
	}
	if lit.Val.True() {
		return lit.Range(), "false", true
	}
	return lit.Range(), "true", true
}

// AttributeRemoval removes each listed attribute, one at a time. With Blocks
// set, only the attributes directly in top-level blocks of those types.
type AttributeRemoval struct{ Attrs, Blocks []string }

// Mutate implements domain.Operator.
func (o AttributeRemoval) Mutate(file string, src []byte) ([]domain.Mutant, error) {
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
// attribute Attr with To, and also From under a literal key Attr of an object
// inside an attribute (jsonencode({ Effect = "Deny" })). Objects are not
// searched in variable blocks (flip_variable_default only covers booleans, so
// string defaults are left alone) nor in tags and tags_all. The description
// reads "Attr From -> To".
type ValueSwap struct{ Swaps []Swap }

// swapSite is a place where a swap may apply: an attribute or an object key.
type swapSite struct {
	name  string
	value hclsyntax.Expression
}

// swapSites returns every attribute and object key of src, ordered by offset.
func swapSites(src []byte, file string) ([]swapSite, error) {
	root, err := parseBody(src, file)
	if err != nil {
		return nil, err
	}
	var sites []swapSite
	collect := func(body *hclsyntax.Body, objects bool) {
		for _, a := range body.Attributes {
			sites = append(sites, swapSite{a.Name, a.Expr})
			if objects && a.Name != "tags" && a.Name != "tags_all" {
				_ = hclsyntax.VisitAll(a.Expr, func(n hclsyntax.Node) hcl.Diagnostics {
					if obj, ok := n.(*hclsyntax.ObjectConsExpr); ok {
						for _, it := range obj.Items {
							key, _ := literalKey(src, it.KeyExpr)
							sites = append(sites, swapSite{key, it.ValueExpr})
						}
					}
					return nil
				})
			}
		}
	}
	collect(root, true)
	for _, blk := range root.Blocks {
		walkBody(blk.Body, func(at site) { collect(at.body, blk.Type != "variable") })
	}
	sortByOffset(sites, func(s swapSite) int { return s.value.Range().Start.Byte })
	return sites, nil
}

// Mutate implements domain.Operator.
func (o ValueSwap) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	sites, err := swapSites(src, file)
	if err != nil {
		return nil, err
	}
	var out []domain.Mutant
	for _, sw := range o.Swaps {
		for _, st := range sites {
			if st.name != sw.Attr {
				continue
			}
			if v, ok := stringLiteral(st.value); !ok || v != sw.From {
				continue
			}
			r := st.value.Range()
			out = append(out, newMutant(src, file, r.Start.Byte, sw.Attr+" "+sw.From+" -> "+sw.To,
				splice(src, r.Start.Byte, r.End.Byte, `"`+sw.To+`"`)))
		}
	}
	return out, nil
}

// OpenCIDR opens each literal IPv4 (IPv6) prefix of the listed attributes to
// 0.0.0.0/0 (::/0), one element at a time. Elements that are already open,
// interpolated or not a prefix are left alone, and so are the elements of a
// tuple that already holds the open prefix of their family (equivalent mutants).
type OpenCIDR struct{ Attrs []string }

// Mutate implements domain.Operator.
func (o OpenCIDR) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	attrs, err := attributes(src, file, nil)
	if err != nil {
		return nil, err
	}
	var out []domain.Mutant
	for _, a := range attrs {
		if !slices.Contains(o.Attrs, a.Name) {
			continue
		}
		elems := []hclsyntax.Expression{a.Expr}
		if tup, ok := a.Expr.(*hclsyntax.TupleConsExpr); ok {
			elems = tup.Exprs
		}
		prefixes := make([]netip.Prefix, len(elems))
		texts := make([]string, len(elems))
		opened := map[bool]bool{}
		for i, e := range elems {
			v, ok := stringLiteral(e)
			if !ok {
				continue
			}
			if p, err := netip.ParsePrefix(v); err == nil {
				prefixes[i], texts[i] = p, v
				opened[p.Addr().Is4()] = opened[p.Addr().Is4()] || p.Bits() == 0
			}
		}
		for i, e := range elems {
			p := prefixes[i]
			if !p.IsValid() || opened[p.Addr().Is4()] {
				continue
			}
			open := "::/0"
			if p.Addr().Is4() {
				open = "0.0.0.0/0"
			}
			r := e.Range()
			out = append(out, newMutant(src, file, r.Start.Byte,
				a.Name+" "+texts[i]+" -> "+open, splice(src, r.Start.Byte, r.End.Byte, `"`+open+`"`)))
		}
	}
	return out, nil
}

func attrMutant(file string, src []byte, a *hclsyntax.Attribute,
	desc, mutated string) domain.Mutant {
	return newMutant(src, file, a.SrcRange.Start.Byte, desc, mutated)
}

// securitySpecs returns the security group of the catalog.
func securitySpecs() []Spec {
	return []Spec{
		{
			Name: "flip_bool", Group: GroupSecurity, OnByDefault: true,
			Lists: []ListSpec{{Name: "attributes", Default: securityFlipAttrs}},
			Build: func(s Settings) domain.Operator {
				return SecurityFlip{Attrs: s.Lists["attributes"]}
			},
		},
		{
			Name: "flip_bool_extended", Group: GroupSecurity,
			Lists: []ListSpec{{Name: "attributes", Default: securityFlipExtendedAttrs}},
			Build: func(s Settings) domain.Operator {
				return SecurityFlip{Attrs: s.Lists["attributes"]}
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
		{
			Name: "aws_value_swap", Group: GroupSecurity,
			Lists: []ListSpec{{Name: "swaps", Kind: KindSwaps, DefaultSwaps: awsValueSwaps}},
			Build: func(s Settings) domain.Operator { return ValueSwap{Swaps: s.Swaps} },
		},
		{
			Name: "open_cidr", Group: GroupSecurity,
			Lists: []ListSpec{{Name: "attributes", Default: securityCIDRAttrs}},
			Build: func(s Settings) domain.Operator {
				return OpenCIDR{Attrs: s.Lists["attributes"]}
			},
		},
	}
}
