// Package operators generates mutants of HCL files. The hclsyntax AST only
// locates positions; every mutation is a byte edit on the original text.
package operators

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

// Span is a half-open range of byte offsets.
type Span struct{ Start, End int }

func (s Span) contains(offset int) bool { return offset >= s.Start && offset < s.End }

func parseBody(src []byte, filename string) (*hclsyntax.Body, error) {
	file, diags := hclsyntax.ParseConfig(src, filename, hcl.InitialPos)
	if diags.HasErrors() || file == nil {
		return nil, diags
	}
	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		return nil, fmt.Errorf("%s: unexpected body type %T", filename, file.Body)
	}
	return body, nil
}

// site is one body met by walkFile: the file body (depth 0, no parent) or the
// body of a nested block.
type site struct {
	body *hclsyntax.Body
	// parent is the block that holds body; nil for the file body.
	parent *hclsyntax.Block
	depth  int
}

// parentType returns the type of the block that holds the body, "" for the file body.
func (s site) parentType() string {
	if s.parent == nil {
		return ""
	}
	return s.parent.Type
}

// walkBody calls visit for body and, depth first, for the body of every nested
// block. It is the only block traversal of the operators: they differ in what
// they pick at each site, not in how they walk. (Walks over expression nodes,
// such as the object literals of a tag map, use hclsyntax.VisitAll instead.)
func walkBody(root *hclsyntax.Body, visit func(site)) {
	var walk func(body *hclsyntax.Body, parent *hclsyntax.Block, depth int)
	walk = func(body *hclsyntax.Body, parent *hclsyntax.Block, depth int) {
		visit(site{body: body, parent: parent, depth: depth})
		for _, b := range body.Blocks {
			walk(b.Body, b, depth+1)
		}
	}
	walk(root, nil, 0)
}

// walkFile parses src and walks its body with walkBody.
func walkFile(src []byte, filename string, visit func(site)) error {
	root, err := parseBody(src, filename)
	if err != nil {
		return err
	}
	walkBody(root, visit)
	return nil
}

// sortByOffset orders items by the byte offset that offset returns, keeping the
// original order of items that share one. It is the single ordering of spans,
// attributes and candidates by position.
func sortByOffset[T any](items []T, offset func(T) int) {
	slices.SortStableFunc(items, func(a, b T) int { return cmp.Compare(offset(a), offset(b)) })
}

func spanStart(s Span) int { return s.Start }

// Scope restricts which blocks ScopedBlockSpans returns. The zero value
// matches every block of the type at any depth.
type Scope struct {
	// Parent, when set, only matches blocks whose direct parent has this type.
	Parent string
	// TopLevel only matches blocks directly in the file body.
	TopLevel bool
	// KeepLast skips a block that is the only one of its type in its parent:
	// removing it would leave a block Terraform rejects (a check without assert).
	KeepLast bool
}

// BlockSpans returns every block of the given type at any depth, ordered by
// Start. Start is the beginning of the block's line (leading spaces and tabs
// included) and End is the offset just after the closing brace.
func BlockSpans(src []byte, filename, blockType string) ([]Span, error) {
	return ScopedBlockSpans(src, filename, blockType, Scope{})
}

// ScopedBlockSpans is BlockSpans limited to the blocks that match the scope.
func ScopedBlockSpans(src []byte, filename, blockType string, scope Scope) ([]Span, error) {
	var spans []Span
	err := walkFile(src, filename, func(at site) {
		if (scope.TopLevel && at.depth != 0) ||
			(scope.Parent != "" && at.parentType() != scope.Parent) {
			return
		}
		var same []*hclsyntax.Block
		for _, blk := range at.body.Blocks {
			if blk.Type == blockType {
				same = append(same, blk)
			}
		}
		if scope.KeepLast && len(same) == 1 {
			return
		}
		for _, blk := range same {
			start := blk.Range().Start.Byte
			for start > 0 && (src[start-1] == ' ' || src[start-1] == '\t') {
				start--
			}
			spans = append(spans, Span{start, blk.Range().End.Byte})
		}
	})
	if err != nil {
		return nil, err
	}
	sortByOffset(spans, spanStart)
	return spans, nil
}

// conditionAttr is the name of the attribute that holds a validation, check or
// precondition expression.
const conditionAttr = "condition"

// conditionExprs returns the expression of every "condition" attribute at any
// depth, ordered by offset.
func conditionExprs(src []byte, filename string) ([]hclsyntax.Expression, error) {
	var exprs []hclsyntax.Expression
	err := walkFile(src, filename, func(at site) {
		if attr, ok := at.body.Attributes[conditionAttr]; ok {
			exprs = append(exprs, attr.Expr)
		}
	})
	if err != nil {
		return nil, err
	}
	sortByOffset(exprs, func(e hclsyntax.Expression) int { return e.Range().Start.Byte })
	return exprs, nil
}

// ConditionSpans returns the span of every "condition" expression at any
// depth, ordered by offset.
func ConditionSpans(src []byte, filename string) ([]Span, error) {
	exprs, err := conditionExprs(src, filename)
	if err != nil {
		return nil, err
	}
	var spans []Span
	for _, e := range exprs {
		r := e.Range()
		spans = append(spans, Span{r.Start.Byte, r.End.Byte})
	}
	return spans, nil
}

// token is a lexer token kind of interest with its byte range.
type token struct {
	Span
	kind hclsyntax.TokenType
}

// lex returns the tokens of the given kinds; with no kinds, the literal and
// comment tokens inside which text must not be mutated.
func lex(src []byte, filename string, kinds ...hclsyntax.TokenType) []token {
	if len(kinds) == 0 {
		kinds = []hclsyntax.TokenType{
			hclsyntax.TokenQuotedLit, hclsyntax.TokenStringLit, hclsyntax.TokenComment,
		}
	}
	// Lexing diagnostics are irrelevant: the file was already parsed.
	all, _ := hclsyntax.LexConfig(src, filename, hcl.InitialPos)
	var out []token
	for _, t := range all {
		if slices.Contains(kinds, t.Type) {
			out = append(out, token{Span{t.Range.Start.Byte, t.Range.End.Byte}, t.Type})
		}
	}
	return out
}

func insideAny(toks []token, offset int) bool {
	for _, t := range toks {
		if t.contains(offset) {
			return true
		}
	}
	return false
}

// attributes returns the attributes selected by pick at every site, ordered by
// offset. A nil pick selects every attribute at any depth.
func attributes(src []byte, filename string, pick func(site) bool) ([]*hclsyntax.Attribute, error) {
	var attrs []*hclsyntax.Attribute
	err := walkFile(src, filename, func(at site) {
		if pick != nil && !pick(at) {
			return
		}
		for _, a := range at.body.Attributes {
			attrs = append(attrs, a)
		}
	})
	if err != nil {
		return nil, err
	}
	sortByOffset(attrs, func(a *hclsyntax.Attribute) int { return a.SrcRange.Start.Byte })
	return attrs, nil
}

// lineStart returns the offset of the beginning of the line that holds offset.
func lineStart(src []byte, offset int) int { return bytes.LastIndexByte(src[:offset], '\n') + 1 }

// lineEnd returns the offset just after the newline that ends the line holding
// offset, or len(src) when the line is the last one and has no newline.
func lineEnd(src []byte, offset int) int {
	if i := bytes.IndexByte(src[offset:], '\n'); i >= 0 {
		return offset + i + 1
	}
	return len(src)
}

// wholeLines widens [start, end) to the full line(s) it occupies when nothing
// but blanks precedes it and only blanks or a trailing # or // comment follow
// it on its last line. ok is false when other code shares the line.
func wholeLines(src []byte, start, end int) (from, to int, ok bool) {
	from, to = lineStart(src, start), lineEnd(src, end)
	if len(bytes.TrimSpace(src[from:start])) != 0 {
		return start, end, false
	}
	rest := bytes.TrimSpace(src[end:to])
	if len(rest) == 0 || bytes.HasPrefix(rest, []byte("#")) || bytes.HasPrefix(rest, []byte("//")) {
		return from, to, true
	}
	return start, end, false
}

// topLevelBlockAttributes returns the attributes that sit directly in the body
// of top-level blocks of the given types, ordered by offset.
func topLevelBlockAttributes(src []byte, filename string,
	blockTypes []string) ([]*hclsyntax.Attribute, error) {
	return attributes(src, filename, func(at site) bool {
		return at.depth == 1 && slices.Contains(blockTypes, at.parentType())
	})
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
