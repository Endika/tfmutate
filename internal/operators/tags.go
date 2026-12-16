package operators

import (
	"regexp"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/Endika/tfmutate/internal/domain"
)

// tagContextAttrs are the attributes whose literal object value is a tag map.
var tagContextAttrs = map[string]bool{"tags": true, "tags_all": true}

// namespaceKey matches a key of the form "<ns>:<name>" with exactly one colon,
// so ARNs, URLs and similar identifiers do not look like tag namespaces.
var namespaceKey = regexp.MustCompile(`^[A-Za-z0-9_.-]+:[^:]+$`)

// TagRemoval removes tags one at a time: every element of a literal object in
// a tags context, every object element whose key starts with one of Prefixes
// and every string of a literal list or tuple that starts with one of them.
type TagRemoval struct{ Prefixes []string }

// Mutate implements domain.Operator.
func (o TagRemoval) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	root, err := parseBody(src, file)
	if err != nil {
		return nil, err
	}
	type candidate struct {
		span Span // the element itself, without separator
		key  string
	}
	seen := map[Span]bool{}
	var cands []candidate
	add := func(s Span, key string) {
		if !seen[s] {
			seen[s] = true
			cands = append(cands, candidate{s, key})
		}
	}
	objectItems := func(obj *hclsyntax.ObjectConsExpr, all bool) {
		for _, it := range obj.Items {
			key, literal := literalKey(src, it.KeyExpr)
			if all || (literal && o.hasPrefix(key)) {
				add(Span{it.KeyExpr.Range().Start.Byte, it.ValueExpr.Range().End.Byte}, key)
			}
		}
	}
	for _, obj := range tagContextObjects(root) {
		objectItems(obj, true)
	}
	_ = hclsyntax.VisitAll(root, func(n hclsyntax.Node) hcl.Diagnostics {
		switch n := n.(type) {
		case *hclsyntax.ObjectConsExpr:
			objectItems(n, false)
		case *hclsyntax.TupleConsExpr:
			for _, e := range n.Exprs {
				if s, ok := stringLiteral(e); ok && o.hasPrefix(s) {
					r := e.Range()
					add(Span{r.Start.Byte, r.End.Byte}, s)
				}
			}
		}
		return nil
	})
	sortByOffset(cands, func(c candidate) int { return c.span.Start })

	var out []domain.Mutant
	for _, c := range cands {
		start, end := elementRemovalRange(src, c.span)
		mutated := splice(src, start, end, "")
		// Unusual layouts (leading commas, comments before the comma) can
		// leave text that no longer parses: never emit those.
		if _, err := parseBody([]byte(mutated), file); err != nil {
			continue
		}
		line := lineOf(src, c.span.Start)
		out = append(out, domain.Mutant{
			File: file, Line: line, Description: "remove tag " + c.key,
			SourceLine: sourceLine(src, line), MutatedText: mutated,
		})
	}
	return out, nil
}

func (o TagRemoval) hasPrefix(s string) bool {
	for _, p := range o.Prefixes {
		if p != "" && strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// DetectTagPrefixes deduces the tag namespaces of a module: the "<ns>:" of the
// literal object keys of its test files and of the tag contexts of its .tf
// files. aws: is reserved by AWS and never reported. The result is sorted, has
// no duplicates and keeps the colon (for example "acme:"). Files that do not
// parse are skipped.
func DetectTagPrefixes(files, tests map[string][]byte) []string {
	found := map[string]bool{}
	note := func(key string) {
		if !namespaceKey.MatchString(key) {
			return
		}
		ns, _, _ := strings.Cut(key, ":")
		if !strings.EqualFold(ns, "aws") {
			found[ns+":"] = true
		}
	}
	type objectsFunc func(src []byte, root *hclsyntax.Body) []*hclsyntax.ObjectConsExpr
	collect := func(sources map[string][]byte, objects objectsFunc) {
		for _, name := range sortedNames(sources) {
			src := sources[name]
			root, err := parseBody(src, name)
			if err != nil {
				continue
			}
			for _, obj := range objects(src, root) {
				for _, it := range obj.Items {
					if key, literal := literalKey(src, it.KeyExpr); literal {
						note(key)
					}
				}
			}
		}
	}
	collect(tests, testTagObjects)
	collect(files, func(_ []byte, root *hclsyntax.Body) []*hclsyntax.ObjectConsExpr {
		return tagContextObjects(root)
	})
	prefixes := make([]string, 0, len(found))
	for p := range found {
		prefixes = append(prefixes, p)
	}
	sort.Strings(prefixes)
	return prefixes
}

// tagContextObjects returns the literal objects that hold tags: the value of a
// tags or tags_all attribute (which covers tags inside default_tags) and the
// literal arguments of a merge(...) call that is that value.
func tagContextObjects(root *hclsyntax.Body) []*hclsyntax.ObjectConsExpr {
	var objs []*hclsyntax.ObjectConsExpr
	walkBody(root, func(at site) {
		for name, attr := range at.body.Attributes {
			if tagContextAttrs[name] {
				objs = append(objs, objectsOf(attr.Expr)...)
			}
		}
	})
	return objs
}

// testTagObjects returns the literal objects that hold tags in a test file:
// those in the value of any attribute or object key whose name contains "tag"
// (any case), including the literal arguments of a merge(...) call and objects
// nested in that value (a `tags` variable may group its keys, for example under
// `additional`). Other objects, such as IAM condition maps, are ignored.
func testTagObjects(src []byte, root *hclsyntax.Body) []*hclsyntax.ObjectConsExpr {
	var objs []*hclsyntax.ObjectConsExpr
	named := func(name string) bool { return strings.Contains(strings.ToLower(name), "tag") }
	_ = hclsyntax.VisitAll(root, func(n hclsyntax.Node) hcl.Diagnostics {
		switch n := n.(type) {
		case *hclsyntax.Attribute:
			if named(n.Name) {
				objs = append(objs, nestedObjects(n.Expr)...)
			}
		case *hclsyntax.ObjectConsExpr:
			for _, it := range n.Items {
				if key, literal := literalKey(src, it.KeyExpr); literal && named(key) {
					objs = append(objs, nestedObjects(it.ValueExpr)...)
				}
			}
		}
		return nil
	})
	return objs
}

// nestedObjects returns every literal object in e, e itself included.
func nestedObjects(e hclsyntax.Expression) []*hclsyntax.ObjectConsExpr {
	var objs []*hclsyntax.ObjectConsExpr
	_ = hclsyntax.VisitAll(e, func(n hclsyntax.Node) hcl.Diagnostics {
		if obj, ok := n.(*hclsyntax.ObjectConsExpr); ok {
			objs = append(objs, obj)
		}
		return nil
	})
	return objs
}

// objectsOf returns e when it is a literal object, or the literal object
// arguments when it is a merge(...) call.
func objectsOf(e hclsyntax.Expression) []*hclsyntax.ObjectConsExpr {
	switch e := e.(type) {
	case *hclsyntax.ObjectConsExpr:
		return []*hclsyntax.ObjectConsExpr{e}
	case *hclsyntax.FunctionCallExpr:
		var objs []*hclsyntax.ObjectConsExpr
		if e.Name == "merge" {
			for _, arg := range e.Args {
				if obj, ok := arg.(*hclsyntax.ObjectConsExpr); ok {
					objs = append(objs, obj)
				}
			}
		}
		return objs
	}
	return nil
}

// literalKey returns the text of an object key: the unquoted string of a
// literal key, the name of a bare identifier, or else the source text of the
// expression with literal false.
func literalKey(src []byte, key hclsyntax.Expression) (text string, literal bool) {
	if w, ok := key.(*hclsyntax.ObjectConsKeyExpr); ok {
		if kw := hcl.ExprAsKeyword(w); kw != "" {
			return kw, true
		}
		key = w.Wrapped
	}
	if s, ok := stringLiteral(key); ok {
		return s, true
	}
	r := key.Range()
	return string(src[r.Start.Byte:r.End.Byte]), false
}

// stringLiteral returns the value of an expression that is a plain string.
func stringLiteral(e hclsyntax.Expression) (string, bool) {
	tpl, ok := e.(*hclsyntax.TemplateExpr)
	if !ok || !tpl.IsStringLiteral() {
		return "", false
	}
	v, diags := tpl.Value(nil)
	if diags.HasErrors() {
		return "", false
	}
	return v.AsString(), true
}

// elementRemovalRange widens an object or tuple element to what must go with
// it: the comma that follows and the blanks after that comma. When the element
// is then alone on its line(s), the whole line goes, trailing comment included.
func elementRemovalRange(src []byte, s Span) (start, end int) {
	// An element is always followed by the closing delimiter of its object or
	// tuple, so these scans stop before the end of src.
	end = s.End
	j := end
	for src[j] == ' ' || src[j] == '\t' {
		j++
	}
	comma := src[j] == ','
	if comma {
		end = j + 1
	}
	if from, to, ok := wholeLines(src, s.Start, end); ok {
		return from, to
	}
	if comma {
		for src[end] == ' ' || src[end] == '\t' {
			end++
		}
	}
	return s.Start, end
}

func sortedNames(m map[string][]byte) []string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// tagSpecs returns the tags group of the catalog.
func tagSpecs() []Spec {
	return []Spec{
		{
			Name: "tag_removal", Group: GroupTags, OnByDefault: true,
			Build: func(s Settings) domain.Operator { return TagRemoval{Prefixes: s.Opts.TagPrefixes} },
		},
	}
}
