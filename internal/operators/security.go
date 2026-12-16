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
		"point_in_time_recovery", "enabled",
	}
	securityCIDRAttrs = []string{"cidr_blocks", "ipv6_cidr_blocks"}
	awsValueSwaps     = []Swap{
		{Attr: "effect", From: "Deny", To: "Allow"},
		{Attr: "Effect", From: "Deny", To: "Allow"},
		{Attr: "http_tokens", From: "required", To: "optional"},
		{Attr: "viewer_protocol_policy", From: "redirect-to-https", To: "allow-all"},
		{Attr: "viewer_protocol_policy", From: "https-only", To: "allow-all"},
		{Attr: "protocol", From: "HTTPS", To: "HTTP"},
		{Attr: "status", From: "Enabled", To: "Suspended"},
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
// attribute Attr with To, and also From under a literal key Attr of an object
// (jsonencode({ Effect = "Deny" })). The description reads "Attr From -> To".
type ValueSwap struct{ Swaps []Swap }

// Mutate implements domain.Operator.
func (o ValueSwap) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	attrs, err := attributes(src, file, nil)
	if err != nil {
		return nil, err
	}
	var out []domain.Mutant
	for _, sw := range o.Swaps {
		var sites []hclsyntax.Expression
		for _, a := range attrs {
			if a.Name == sw.Attr {
				sites = append(sites, a.Expr)
			}
			_ = hclsyntax.VisitAll(a.Expr, func(n hclsyntax.Node) hcl.Diagnostics {
				obj, ok := n.(*hclsyntax.ObjectConsExpr)
				if !ok {
					return nil
				}
				for _, it := range obj.Items {
					if key, _ := literalKey(src, it.KeyExpr); key == sw.Attr {
						sites = append(sites, it.ValueExpr)
					}
				}
				return nil
			})
		}
		sortByOffset(sites, func(e hclsyntax.Expression) int { return e.Range().Start.Byte })
		for _, e := range sites {
			if v, ok := stringLiteral(e); !ok || v != sw.From {
				continue
			}
			r := e.Range()
			line := lineOf(src, r.Start.Byte)
			out = append(out, domain.Mutant{
				File: file, Line: line, Description: sw.Attr + " " + sw.From + " -> " + sw.To,
				SourceLine:  sourceLine(src, line),
				MutatedText: splice(src, r.Start.Byte, r.End.Byte, `"`+sw.To+`"`),
			})
		}
	}
	return out, nil
}

// OpenCIDR opens each literal IPv4 (IPv6) address or prefix of the listed
// attributes to 0.0.0.0/0 (::/0), one element at a time. Elements that are
// already open, interpolated or not an address are left alone.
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
		for _, e := range elems {
			v, ok := stringLiteral(e)
			if !ok {
				continue
			}
			open, ok := openedCIDR(v)
			if !ok {
				continue
			}
			r := e.Range()
			line := lineOf(src, r.Start.Byte)
			out = append(out, domain.Mutant{
				File: file, Line: line, Description: a.Name + " " + v + " -> " + open,
				SourceLine:  sourceLine(src, line),
				MutatedText: splice(src, r.Start.Byte, r.End.Byte, `"`+open+`"`),
			})
		}
	}
	return out, nil
}

// openedCIDR returns the all-addresses prefix of the family of v, and false
// when v is not an IP or prefix or is already open.
func openedCIDR(v string) (string, bool) {
	var addr netip.Addr
	if p, err := netip.ParsePrefix(v); err == nil {
		if p.Bits() == 0 {
			return "", false
		}
		addr = p.Addr()
	} else if ip, err := netip.ParseAddr(v); err == nil {
		addr = ip
	} else {
		return "", false
	}
	if addr.Is4() {
		return "0.0.0.0/0", true
	}
	return "::/0", true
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
