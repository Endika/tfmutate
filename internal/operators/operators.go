package operators

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/Endika/tfmutate/internal/domain"
)

func lineOf(src []byte, offset int) int { return bytes.Count(src[:offset], []byte("\n")) + 1 }

// sourceLine splits on "\n" only: the input is already CRLF-normalized.
func sourceLine(src []byte, line int) string {
	lines := strings.Split(string(src), "\n")
	if line > len(lines) {
		return ""
	}
	return strings.TrimSpace(lines[line-1])
}

func splice(src []byte, start, end int, repl string) string {
	return string(src[:start]) + repl + string(src[end:])
}

// BlockRemoval removes each block of the given keywords, one at a time. The
// optional Scope restricts where the blocks may sit (zero: anywhere).
type BlockRemoval struct {
	Keywords []string
	Scope    Scope
}

// Mutate implements domain.Operator.
func (o BlockRemoval) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	var out []domain.Mutant
	for _, kw := range o.Keywords {
		spans, err := ScopedBlockSpans(src, file, kw, o.Scope)
		if err != nil {
			return nil, err
		}
		for _, s := range spans {
			line := lineOf(src, s.Start)
			// The first inner line identifies the block (its condition), unlike
			// the "validation {" header shared by every block.
			out = append(out, domain.Mutant{
				File: file, Line: line, Description: "remove " + kw,
				SourceLine:  sourceLine(src, line+1),
				MutatedText: splice(src, s.Start, s.End, ""),
			})
		}
	}
	return out, nil
}

// TokenSwap replaces a pattern found inside condition expressions, ignoring
// matches that fall inside string literals or comments.
type TokenSwap struct {
	Pattern     *regexp.Regexp
	Replacement string
	Label       string
	// NotAfter lists characters that must not precede a match; `\w` stands for
	// letters, digits and underscore.
	NotAfter string
	// CutLen is how many leading bytes of the match are replaced (0 = all).
	CutLen int
}

func (o TokenSwap) forbidden(b byte) bool {
	word := strings.Contains(o.NotAfter, `\w`)
	if word && (b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z') {
		return true
	}
	return strings.IndexByte(strings.ReplaceAll(o.NotAfter, `\w`, ""), b) >= 0
}

// Mutate implements domain.Operator.
func (o TokenSwap) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	conds, err := ConditionSpans(src, file)
	if err != nil {
		return nil, err
	}
	toks := lex(src, file)
	var out []domain.Mutant
	for _, c := range conds {
		for _, m := range o.Pattern.FindAllIndex(src[c.Start:c.End], -1) {
			off := c.Start + m[0]
			if insideAny(toks, off) || (off > c.Start && o.forbidden(src[off-1])) {
				continue
			}
			cut := m[1] - m[0]
			if o.CutLen > 0 {
				cut = o.CutLen
			}
			line := lineOf(src, off)
			out = append(out, domain.Mutant{
				File: file, Line: line, Description: o.Label,
				SourceLine:  sourceLine(src, line),
				MutatedText: splice(src, off, off+cut, o.Replacement),
			})
		}
	}
	return out, nil
}

var boundRe = regexp.MustCompile(`\{(\d+),(\d+)\}`)

// RegexBoundShift shifts each {n,m} quantifier bound by one, inside the string
// literals of condition expressions.
type RegexBoundShift struct{}

// Mutate implements domain.Operator.
func (RegexBoundShift) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	conds, err := ConditionSpans(src, file)
	if err != nil {
		return nil, err
	}
	quoted := lex(src, file, hclsyntax.TokenQuotedLit)
	var out []domain.Mutant
	for _, c := range conds {
		for _, t := range quoted {
			if !c.contains(t.Start) {
				continue
			}
			for _, m := range boundRe.FindAllSubmatchIndex(src[t.Start:t.End], -1) {
				low, errLow := strconv.Atoi(string(src[t.Start+m[2] : t.Start+m[3]]))
				high, errHigh := strconv.Atoi(string(src[t.Start+m[4] : t.Start+m[5]]))
				if errLow != nil || errHigh != nil {
					continue
				}
				var shifted [][2]int
				if low > 0 {
					shifted = append(shifted, [2]int{low - 1, high})
				}
				shifted = append(shifted, [2]int{low, high + 1})
				off := t.Start + m[0]
				line := lineOf(src, off)
				for _, s := range shifted {
					out = append(out, domain.Mutant{
						File: file, Line: line,
						Description: fmt.Sprintf("regex {%d,%d} -> {%d,%d}", low, high, s[0], s[1]),
						SourceLine:  sourceLine(src, line),
						MutatedText: splice(src, off, t.Start+m[1], fmt.Sprintf("{%d,%d}", s[0], s[1])),
					})
				}
			}
		}
	}
	return out, nil
}

// siteKey identifies a mutant for the equivalents file: the description is
// only a key within one line of one file.
type siteKey struct {
	file, description string
	line              int
}

// pipes matches a run of "|". Only "||" survives in a description (the
// operator itself); any other run becomes "/", so that the equivalents file
// can always tell where a description ends.
var pipes = regexp.MustCompile(`\|+`)

// uniqueDescription makes the description of m declarable in the equivalents
// file: one line, with no "|" other than "||", and different
// from the descriptions already given on the same line (the second and later
// ones get " #2", " #3"). Descriptions that are already fine do not change.
func uniqueDescription(m domain.Mutant, named map[siteKey]int) domain.Mutant {
	desc := pipes.ReplaceAllStringFunc(strings.Join(strings.Fields(m.Description), " "),
		func(run string) string {
			if run == "||" {
				return run
			}
			return "/"
		})
	key := siteKey{m.File, desc, m.Line}
	named[key]++
	if n := named[key]; n > 1 {
		desc += fmt.Sprintf(" #%d", n)
	}
	m.Description = desc
	return m
}

// GenerateMutants returns all mutants of the files: files in alphabetical
// order, then operators in order, then each operator's mutants in order.
// Descriptions are normalized by uniqueDescription.
// A mutant with the same file and mutated text as an earlier one (two groups
// producing the same change) is dropped: only the first is kept.
func GenerateMutants(files map[string][]byte, ops []domain.Operator) ([]domain.Mutant, error) {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []domain.Mutant
	seen := map[[2]string]bool{}
	named := map[siteKey]int{}
	for _, n := range names {
		for _, op := range ops {
			ms, err := op.Mutate(n, files[n])
			if err != nil {
				return nil, err
			}
			for _, m := range ms {
				key := [2]string{m.File, m.MutatedText}
				if !seen[key] {
					seen[key] = true
					out = append(out, uniqueDescription(m, named))
				}
			}
		}
	}
	return out, nil
}

// coreSpecs returns the core group of the catalog.
func coreSpecs() []Spec {
	return []Spec{
		{
			Name: "remove_validation", Group: GroupCore, OnByDefault: true,
			Lists: []ListSpec{{Name: "blocks", Default: []string{"validation", "precondition"}}},
			Build: func(s Settings) domain.Operator {
				return BlockRemoval{Keywords: s.Lists["blocks"]}
			},
		},
		{
			Name: "compare_swap", Group: GroupCore, OnByDefault: true,
			Build: func(Settings) domain.Operator {
				return tokenSwaps(
					[3]string{` == `, " != ", "== -> !="},
					[3]string{` != `, " == ", "!= -> =="},
					[3]string{` <= `, " > ", "<= -> >"},
					[3]string{` >= `, " < ", ">= -> <"},
					[3]string{` > `, " >= ", "> -> >="},
					[3]string{` < `, " <= ", "< -> <="},
				)
			},
		},
		{
			Name: "boolean_swap", Group: GroupCore, OnByDefault: true,
			Build: func(Settings) domain.Operator {
				return tokenSwaps(
					[3]string{` && `, " || ", "&& -> ||"},
					[3]string{` \|\| `, " && ", "|| -> &&"},
				)
			},
		},
		{
			Name: "quantifier_swap", Group: GroupCore, OnByDefault: true,
			Build: func(Settings) domain.Operator {
				return tokenSwaps(
					[3]string{`\balltrue\(`, "anytrue(", "alltrue -> anytrue"},
					[3]string{`\banytrue\(`, "alltrue(", "anytrue -> alltrue"},
				)
			},
		},
		{
			Name: "negate_call", Group: GroupCore, OnByDefault: true,
			Lists: []ListSpec{{
				Name: "functions", Default: []string{"contains", "can", "startswith", "endswith"},
			}},
			Build: func(s Settings) domain.Operator {
				var ops multiOp
				for _, fn := range s.Lists["functions"] {
					ops = append(ops, TokenSwap{
						Pattern: regexp.MustCompile(regexp.QuoteMeta(fn) + `\(`), Replacement: "!" + fn + "(",
						Label: fn + " -> !" + fn, NotAfter: `!\w`,
					})
				}
				return ops
			},
		},
		{
			Name: "remove_negation", Group: GroupCore, OnByDefault: true,
			Build: func(Settings) domain.Operator {
				return TokenSwap{
					Pattern:     regexp.MustCompile(`!(?:[a-z_]+\(|var\.|local\.|\()`),
					Replacement: "", Label: "remove !", CutLen: 1,
				}
			},
		},
		{
			Name: "regex_bound_shift", Group: GroupCore, OnByDefault: true,
			Build: func(Settings) domain.Operator { return RegexBoundShift{} },
		},
		{
			Name: "number_shift", Group: GroupCore, OnByDefault: true,
			Build: func(Settings) domain.Operator { return NumberShift{} },
		},
		{
			Name: "contains_element_removal", Group: GroupCore, OnByDefault: true,
			Build: func(Settings) domain.Operator { return ContainsElementRemoval{} },
		},
		{
			Name: "regex_anchor", Group: GroupCore, OnByDefault: true,
			Build: func(Settings) domain.Operator { return RegexAnchor{} },
		},
		{
			Name: "affix_swap", Group: GroupCore, OnByDefault: true,
			Build: func(Settings) domain.Operator {
				return tokenSwaps(
					[3]string{`\bstartswith\(`, "endswith(", "startswith -> endswith"},
					[3]string{`\bendswith\(`, "startswith(", "endswith -> startswith"},
				)
			},
		},
	}
}
