// Package config reads the optional .tfmutate.hcl file that holds the
// project-specific settings of tfmutate.
package config

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"github.com/Endika/tfmutate/internal/operators"
)

// FileName is the name of the configuration file looked up above a module.
const FileName = ".tfmutate.hcl"

// Config is the content of a .tfmutate.hcl file. Every field is optional:
// the zero value means "not set".
type Config struct {
	// Groups is the "operators" attribute: the operator groups to run. It
	// distinguishes absent (nil: default) from an explicit empty list.
	Groups []string
	// OperatorOverrides holds the operator "<name>" blocks by operator name. The
	// deprecated security_attributes_extra is already folded into flip_bool.
	OperatorOverrides map[string]operators.Override
	// DeprecatedSecurityAttributesExtra reports that the file used the obsolete
	// security_attributes_extra, so the caller can warn about it.
	DeprecatedSecurityAttributesExtra bool
	// TagPrefixes distinguishes absent (nil: detect automatically) from an
	// explicit empty list (no prefix rule).
	TagPrefixes *[]string
	Equivalents string // as written; relative paths are relative to Dir
	Timeout     string // Go duration, validated by Load
	Dir         string // directory of the file, base of relative paths
}

// EquivalentsPath returns the equivalents path resolved against the file's
// directory, or "" when the field is not set.
func (c Config) EquivalentsPath() string {
	if c.Equivalents == "" || filepath.IsAbs(c.Equivalents) {
		return c.Equivalents
	}
	return filepath.Join(c.Dir, c.Equivalents)
}

// TimeoutDuration returns the parsed timeout; ok is false when it is not set.
func (c Config) TimeoutDuration() (d time.Duration, ok bool) {
	if c.Timeout == "" {
		return 0, false
	}
	d, err := time.ParseDuration(c.Timeout)
	return d, err == nil
}

// Find looks for FileName in module and then in each parent directory.
func Find(module string) (path string, ok bool, err error) {
	dir, err := filepath.Abs(module)
	if err != nil {
		return "", false, err
	}
	for {
		candidate := filepath.Join(dir, FileName)
		info, statErr := os.Stat(candidate)
		switch {
		case statErr == nil && !info.IsDir():
			return candidate, true, nil
		case statErr != nil && !errors.Is(statErr, os.ErrNotExist):
			return "", false, statErr
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false, nil
		}
		dir = parent
	}
}

// maxFileSize bounds the configuration file: it is a handful of settings.
const maxFileSize = 1048576 // 1 MiB

// Load reads and validates a configuration file. An unknown field, a value of
// the wrong type or an invalid timeout is an error that names file:line.
func Load(path string) (Config, error) {
	src, err := readLimited(path)
	if err != nil {
		return Config{}, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return Config{}, err
	}
	file, diags := hclsyntax.ParseConfig(src, path, hcl.InitialPos)
	if diags.HasErrors() {
		return Config{}, diagError(diags)
	}
	if file == nil {
		return Config{}, fmt.Errorf("%s: cannot parse", path)
	}
	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		return Config{}, fmt.Errorf("%s: unexpected body type %T", path, file.Body)
	}
	cfg := Config{Dir: filepath.Dir(abs), OperatorOverrides: map[string]operators.Override{}}
	seen := map[string]hcl.Range{} // operator name -> its first block
	var alias []string
	// Source order, so the first error reported is the first one in the file.
	items := make([]item, 0, len(body.Attributes)+len(body.Blocks))
	for _, a := range body.Attributes {
		items = append(items, item{start: a.SrcRange.Start.Byte, attr: a})
	}
	for _, b := range body.Blocks {
		items = append(items, item{start: b.TypeRange.Start.Byte, block: b})
	}
	slices.SortFunc(items, func(a, b item) int { return cmp.Compare(a.start, b.start) })
	for _, it := range items {
		if it.attr != nil {
			if err := parseTopAttr(&cfg, &alias, it.attr); err != nil {
				return Config{}, err
			}
			continue
		}
		name, o, err := parseOperatorBlock(it.block)
		if err != nil {
			return Config{}, err
		}
		if first, dup := seen[name]; dup {
			return Config{}, fmt.Errorf("%s: operator %q is configured twice (first block at line %d)",
				pos(it.block.TypeRange), name, first.Start.Line)
		}
		seen[name] = it.block.TypeRange
		cfg.OperatorOverrides[name] = o
	}
	if cfg.DeprecatedSecurityAttributesExtra {
		foldDeprecatedAlias(&cfg, alias)
	}
	return cfg, nil
}

// readLimited reads the file, refusing one larger than maxFileSize.
func readLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	src, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(src) > maxFileSize {
		return nil, fmt.Errorf("%s: file is larger than %d bytes", path, maxFileSize)
	}
	return src, nil
}

// parseTopAttr reads one top-level attribute into cfg. The values of the
// deprecated security_attributes_extra go to alias, to be folded in afterwards.
func parseTopAttr(cfg *Config, alias *[]string, attr *hclsyntax.Attribute) error {
	if !slices.Contains(topAttrs, attr.Name) {
		return fmt.Errorf("%s: unknown field %q", pos(attr.NameRange), attr.Name)
	}
	if err := literalOnly(attr.Expr); err != nil {
		return err
	}
	var d hcl.Diagnostics
	switch attr.Name {
	case "operators":
		d = gohcl.DecodeExpression(attr.Expr, nil, &cfg.Groups)
		if !d.HasErrors() && cfg.Groups == nil {
			cfg.Groups = []string{} // explicit [] stays distinguishable from absent
		}
	case "tag_prefixes":
		var v []string
		if d = gohcl.DecodeExpression(attr.Expr, nil, &v); !d.HasErrors() {
			if v == nil {
				v = []string{}
			}
			for _, p := range v {
				if !strings.HasSuffix(p, ":") { // also rejects ""
					return fmt.Errorf("%s: tag_prefixes: %q must end with \":\"",
						pos(attr.Expr.Range()), p)
				}
			}
			cfg.TagPrefixes = &v
		}
	case "security_attributes_extra":
		d = gohcl.DecodeExpression(attr.Expr, nil, alias)
		cfg.DeprecatedSecurityAttributesExtra = true
	case "equivalents":
		d = gohcl.DecodeExpression(attr.Expr, nil, &cfg.Equivalents)
	case "timeout":
		if d = gohcl.DecodeExpression(attr.Expr, nil, &cfg.Timeout); !d.HasErrors() {
			dur, perr := time.ParseDuration(cfg.Timeout)
			if perr != nil {
				return fmt.Errorf("%s: timeout: %w", pos(attr.Expr.Range()), perr)
			}
			if dur < 0 {
				return fmt.Errorf("%s: timeout must not be negative", pos(attr.Expr.Range()))
			}
		}
	}
	if d.HasErrors() {
		return diagError(d)
	}
	return nil
}

// topAttrs are the attributes accepted at the top level of the file.
var topAttrs = []string{
	"operators", "tag_prefixes", "security_attributes_extra", "equivalents", "timeout",
}

// foldDeprecatedAlias adds the values of security_attributes_extra to the
// flip_bool override. Duplicates are dropped when the operators are resolved,
// and the alias never changes whether flip_bool is enabled.
func foldDeprecatedAlias(cfg *Config, alias []string) {
	o := cfg.OperatorOverrides["flip_bool"]
	o.Extra = maps.Clone(o.Extra)
	if o.Extra == nil {
		o.Extra = map[string][]string{}
	}
	o.Extra["attributes"] = append(slices.Clone(o.Extra["attributes"]), alias...)
	cfg.OperatorOverrides["flip_bool"] = o
}

// literalOnly rejects every expression that is not a plain literal: a string,
// number or bool (null is rejected), or a list or object made of them. References, function
// calls, for expressions and interpolations are refused, so the file cannot
// make the parser do work (or take memory) beyond its own size.
func literalOnly(e hclsyntax.Expression) error {
	switch v := e.(type) {
	case *hclsyntax.LiteralValueExpr:
		if v.Val.IsNull() {
			return fmt.Errorf("%s: null is not allowed", pos(v.Range()))
		}
		return nil
	case *hclsyntax.TemplateExpr:
		for _, part := range v.Parts {
			if err := literalOnly(part); err != nil {
				return err
			}
		}
		return nil
	case *hclsyntax.TemplateWrapExpr:
		return literalOnly(v.Wrapped)
	case *hclsyntax.TupleConsExpr:
		for _, x := range v.Exprs {
			if err := literalOnly(x); err != nil {
				return err
			}
		}
		return nil
	case *hclsyntax.ObjectConsExpr:
		for _, it := range v.Items {
			if err := literalOnly(it.KeyExpr); err != nil {
				return err
			}
			if err := literalOnly(it.ValueExpr); err != nil {
				return err
			}
		}
		return nil
	case *hclsyntax.ObjectConsKeyExpr:
		if hcl.ExprAsKeyword(v) != "" { // a bare identifier is a name, not a reference
			return nil
		}
		return literalOnly(v.Wrapped)
	}
	return fmt.Errorf("%s: only literal values are allowed (found %s)", pos(e.Range()), describe(e))
}

func describe(e hclsyntax.Expression) string {
	switch e.(type) {
	case *hclsyntax.ForExpr:
		return "a for expression"
	case *hclsyntax.ScopeTraversalExpr, *hclsyntax.RelativeTraversalExpr, *hclsyntax.IndexExpr,
		*hclsyntax.SplatExpr:
		return "a reference"
	case *hclsyntax.FunctionCallExpr:
		return "a function call"
	case *hclsyntax.ConditionalExpr:
		return "a conditional"
	case *hclsyntax.BinaryOpExpr, *hclsyntax.UnaryOpExpr:
		return "an operator"
	case *hclsyntax.ParenthesesExpr:
		return "a parenthesized expression"
	}
	return fmt.Sprintf("an expression of type %T", e)
}

// item is an attribute or a block of the file body, ordered by position.
type item struct {
	start int
	attr  *hclsyntax.Attribute
	block *hclsyntax.Block
}

// parseOperatorBlock reads one operator "<name>" { ... } block. The operator
// and its lists come from the catalog; errors name file:line.
func parseOperatorBlock(b *hclsyntax.Block) (string, operators.Override, error) {
	var o operators.Override
	if b.Type != "operator" {
		return "", o, fmt.Errorf("%s: unknown block %q (only operator \"<name>\" blocks are allowed)",
			pos(b.TypeRange), b.Type)
	}
	if len(b.Labels) != 1 {
		return "", o, fmt.Errorf("%s: an operator block takes one label, the operator name (got %d)",
			pos(b.TypeRange), len(b.Labels))
	}
	name := b.Labels[0]
	spec, ok := operators.Lookup(name)
	if !ok {
		return "", o, fmt.Errorf("%s: %w", pos(b.LabelRanges[0]), operators.UnknownOperatorError(name))
	}
	if len(b.Body.Blocks) > 0 {
		return "", o, fmt.Errorf("%s: unexpected block %q inside operator %q",
			pos(b.Body.Blocks[0].TypeRange), b.Body.Blocks[0].Type, name)
	}
	attrs := make([]*hclsyntax.Attribute, 0, len(b.Body.Attributes))
	for _, a := range b.Body.Attributes {
		attrs = append(attrs, a)
	}
	slices.SortFunc(attrs, func(a, b *hclsyntax.Attribute) int {
		return cmp.Compare(a.SrcRange.Start.Byte, b.SrcRange.Start.Byte)
	})
	for _, attr := range attrs {
		part, err := parseOperatorAttr(spec, attr)
		if err != nil {
			return "", o, err
		}
		o = mergeOverride(o, part)
	}
	return name, o, nil
}

// parseOperatorAttr decodes one attribute of an operator block into an Override
// that holds only that attribute.
func parseOperatorAttr(spec operators.Spec, attr *hclsyntax.Attribute) (operators.Override, error) {
	var o operators.Override
	if err := literalOnly(attr.Expr); err != nil {
		return o, err
	}
	if attr.Name == "enabled" {
		var v bool
		if d := gohcl.DecodeExpression(attr.Expr, nil, &v); d.HasErrors() {
			return o, diagError(d)
		}
		o.Enabled = &v
		return o, nil
	}
	base, extra := strings.CutSuffix(attr.Name, "_extra")
	list, ok := spec.List(base)
	if !ok {
		valid := []string{"enabled"}
		for _, n := range spec.ListNames() {
			valid = append(valid, n, n+"_extra")
		}
		return o, fmt.Errorf("%s: unknown attribute %q in operator %q (valid: %s)",
			pos(attr.NameRange), attr.Name, spec.Name, strings.Join(valid, ", "))
	}
	if list.Kind == operators.KindSwaps {
		swaps, err := decodeSwaps(attr)
		if err != nil {
			return o, err
		}
		if extra {
			o.SwapsExtra = swaps
		} else {
			o.Swaps = &swaps
		}
		return o, nil
	}
	v := []string{} // an explicit [] stays distinguishable from absent
	if d := gohcl.DecodeExpression(attr.Expr, nil, &v); d.HasErrors() {
		return o, diagError(d)
	}
	if extra {
		o.Extra = map[string][]string{base: v}
	} else {
		o.Lists = map[string][]string{base: v}
	}
	return o, nil
}

const swapShape = `{attribute = "...", from = "...", to = "..."}`

// decodeSwaps reads a list of {attribute, from, to} objects. Keys may be bare
// or quoted.
func decodeSwaps(attr *hclsyntax.Attribute) ([]operators.Swap, error) {
	tuple, ok := attr.Expr.(*hclsyntax.TupleConsExpr)
	if !ok {
		return nil, fmt.Errorf("%s: %s must be a list of %s objects",
			pos(attr.Expr.Range()), attr.Name, swapShape)
	}
	swaps := []operators.Swap{}
	for _, e := range tuple.Exprs {
		obj, ok := e.(*hclsyntax.ObjectConsExpr)
		if !ok {
			return nil, fmt.Errorf("%s: %s: each item must be an object %s",
				pos(e.Range()), attr.Name, swapShape)
		}
		vals := map[string]string{}
		for _, kv := range obj.Items {
			key, err := swapKey(kv.KeyExpr)
			if err != nil {
				return nil, fmt.Errorf("%s: %s: %w", pos(kv.KeyExpr.Range()), attr.Name, err)
			}
			if _, dup := vals[key]; dup {
				return nil, fmt.Errorf("%s: %s: key %q is set twice", pos(kv.KeyExpr.Range()), attr.Name, key)
			}
			var v string
			if d := gohcl.DecodeExpression(kv.ValueExpr, nil, &v); d.HasErrors() {
				return nil, diagError(d)
			}
			vals[key] = v
		}
		for _, key := range []string{"attribute", "from", "to"} {
			if _, ok := vals[key]; !ok {
				return nil, fmt.Errorf("%s: %s: swap is missing the key %q (valid: attribute, from, to)",
					pos(obj.Range()), attr.Name, key)
			}
		}
		swaps = append(swaps, operators.Swap{Attr: vals["attribute"], From: vals["from"], To: vals["to"]})
	}
	return swaps, nil
}

// swapKey returns the name of an object key, written as an identifier or as a
// string literal, and checks that it is one of the keys of a swap. The key has
// already passed literalOnly, so evaluating it is safe.
func swapKey(k hclsyntax.Expression) (string, error) {
	key := hcl.ExprAsKeyword(k)
	if key == "" {
		v, diags := k.Value(nil)
		if diags.HasErrors() || v.Type() != cty.String {
			return "", fmt.Errorf("a key must be an identifier or a string literal, found %s",
				describeKey(k))
		}
		key = v.AsString()
	}
	if key != "attribute" && key != "from" && key != "to" {
		return "", fmt.Errorf("unknown key %q (valid: attribute, from, to)", key)
	}
	return key, nil
}

func describeKey(k hclsyntax.Expression) string {
	if w, ok := k.(*hclsyntax.ObjectConsKeyExpr); ok {
		if l, ok := w.Wrapped.(*hclsyntax.LiteralValueExpr); ok {
			return "a " + l.Val.Type().FriendlyName()
		}
		return describe(w.Wrapped)
	}
	return describe(k)
}

// mergeOverride combines two overrides that set different attributes.
func mergeOverride(a, b operators.Override) operators.Override {
	if b.Enabled != nil {
		a.Enabled = b.Enabled
	}
	for k, v := range b.Lists {
		if a.Lists == nil {
			a.Lists = map[string][]string{}
		}
		a.Lists[k] = v
	}
	for k, v := range b.Extra {
		if a.Extra == nil {
			a.Extra = map[string][]string{}
		}
		a.Extra[k] = v
	}
	if b.Swaps != nil {
		a.Swaps = b.Swaps
	}
	if b.SwapsExtra != nil {
		a.SwapsExtra = b.SwapsExtra
	}
	return a
}

func pos(r hcl.Range) string { return fmt.Sprintf("%s:%d", r.Filename, r.Start.Line) }

// diagError returns the first error of diags; hcl formats it as file:line,col.
func diagError(diags hcl.Diagnostics) error { return diags.Errs()[0] }
