package operators_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Endika/tfmutate/internal/domain"
	"github.com/Endika/tfmutate/internal/operators"
)

const hcl = `variable "name" {
  validation {
    condition     = length(var.name) >= 1 && can(regex("^[a-z]{1,8}$", var.name))
    error_message = "bad"
  }
}
`

func mutate(t *testing.T, op domain.Operator, src string) []domain.Mutant {
	t.Helper()
	ms, err := op.Mutate("main.tf", []byte(src))
	if err != nil {
		t.Fatalf("Mutate: %v", err)
	}
	return ms
}

func descriptions(ms []domain.Mutant) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Description)
	}
	return out
}

func eq(a, b []string) bool { return strings.Join(a, "|") == strings.Join(b, "|") && len(a) == len(b) }

func TestBlockRemovalKeysByConditionLine(t *testing.T) {
	ms := mutate(t, operators.BlockRemoval{Keywords: []string{"validation"}}, hcl)
	if len(ms) != 1 {
		t.Fatalf("got %d mutants", len(ms))
	}
	m := ms[0]
	if m.Line != 2 || !strings.HasPrefix(m.SourceLine, "condition") || strings.Contains(m.MutatedText, "validation") {
		t.Fatalf("unexpected mutant %+v", m)
	}
	if m.MutatedText != "variable \"name\" {\n\n}\n" {
		t.Fatalf("mutated text %q", m.MutatedText)
	}
	if m.Description != "remove validation" {
		t.Fatalf("description %q", m.Description)
	}
}

func TestTokenSwapOnlyInsideConditions(t *testing.T) {
	src := "locals { x = a >= b }\n" + hcl
	op := operators.TokenSwap{Pattern: mustRe(` >= `), Replacement: " < ", Label: ">= -> <"}
	ms := mutate(t, op, src)
	if len(ms) != 1 {
		t.Fatalf("got %d mutants", len(ms))
	}
	if !strings.Contains(ms[0].MutatedText, "length(var.name) < 1") || !strings.Contains(ms[0].MutatedText, "x = a >= b") {
		t.Fatalf("bad text %q", ms[0].MutatedText)
	}
	if ms[0].Line != 4 {
		t.Fatalf("line %d", ms[0].Line)
	}
}

func TestRegexBoundShift(t *testing.T) {
	cond := func(lit string) string { return "x {\n  condition = can(regex(\"" + lit + "\", v))\n}\n" }
	cases := []struct {
		name, src string
		want      []string // exact mutated texts, in order
	}{
		{"both", hcl, []string{
			strings.Replace(hcl, "{1,8}", "{0,8}", 1), strings.Replace(hcl, "{1,8}", "{1,9}", 1)}},
		{"zero", cond("^a{0,3}$"), []string{cond("^a{0,4}$")}},
		{"two quantifiers", cond("^a{1,8}-b{2,3}$"), []string{
			cond("^a{0,8}-b{2,3}$"), cond("^a{1,9}-b{2,3}$"), cond("^a{1,8}-b{1,3}$"), cond("^a{1,8}-b{2,4}$")}},
		{"in comment", "x {\n  condition = length(v) > 1 # {1,2}\n}\n", nil},
		{"outside the condition", "x {\n  description = \"a{1,2}\"\n  condition = true\n  error_message = \"b{3,4}\"\n}\n", nil},
		{"overflowing bound is skipped", cond("a{99999999999999999999,1}b{2,3}"), []string{
			cond("a{99999999999999999999,1}b{1,3}"), cond("a{99999999999999999999,1}b{2,4}")}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			for _, m := range mutate(t, operators.RegexBoundShift{}, c.src) {
				got = append(got, m.MutatedText)
			}
			if !eq(got, c.want) {
				t.Fatalf("got %q\nwant %q", got, c.want)
			}
		})
	}
	if got := descriptions(mutate(t, operators.RegexBoundShift{}, hcl)); !eq(got, []string{"regex {1,8} -> {0,8}", "regex {1,8} -> {1,9}"}) {
		t.Fatalf("descriptions %v", got)
	}
}

func TestContainsNotAfterBang(t *testing.T) {
	src := "x {\n  condition = !contains(x, y) && contains(z, w)\n}\n"
	ops := coreOps()
	var contains, bang []domain.Mutant
	for _, op := range ops {
		for _, m := range mutate(t, op, src) {
			switch m.Description {
			case "contains -> !contains":
				contains = append(contains, m)
			case "remove !":
				bang = append(bang, m)
			}
		}
	}
	if len(contains) != 1 || !strings.Contains(contains[0].MutatedText, "!contains(x, y) && !contains(z, w)") {
		t.Fatalf("contains mutants: %+v", contains)
	}
	if len(bang) != 1 || !strings.Contains(bang[0].MutatedText, "= contains(x, y) && contains(z, w)") {
		t.Fatalf("bang mutants: %+v", bang)
	}
}

func TestIgnoresBlocksAndConditionsInsideStringsAndComments(t *testing.T) {
	src := "locals {\n  doc = <<EOT\nvalidation {\n  condition = a == b\n}\nEOT\n}\n# condition = a == b\n// validation {\n/* condition = a == b */\n"
	for _, op := range coreOps() {
		if ms := mutate(t, op, src); len(ms) != 0 {
			t.Fatalf("%T produced %v", op, descriptions(ms))
		}
	}
}

func TestIgnoresMatchesInsideStringLiteralsOfConditions(t *testing.T) {
	src := "x {\n  condition = v == \"a == b\"\n}\n"
	op := operators.TokenSwap{Pattern: mustRe(` == `), Replacement: " != ", Label: "== -> !="}
	ms := mutate(t, op, src)
	if len(ms) != 1 || ms[0].MutatedText != "x {\n  condition = v != \"a == b\"\n}\n" {
		t.Fatalf("got %+v", ms)
	}
}

func TestSubstringAttributeNameIsNotACondition(t *testing.T) {
	src := "x {\n  my_condition = a == b\n}\n"
	spans, err := operators.ConditionSpans([]byte(src), "m.tf")
	if err != nil || len(spans) != 0 {
		t.Fatalf("spans %v err %v", spans, err)
	}
}

func TestBlockSpansAtAnyDepthOrderedByStart(t *testing.T) {
	src := "resource \"a\" \"b\" {\n  lifecycle {\n\tprecondition {\n    condition = true\n  }\n  }\n}\nrun \"r\" {\n}\n"
	spans, err := operators.ScopedBlockSpans([]byte(src), "m.tf", "precondition", operators.Scope{})
	if err != nil || len(spans) != 1 {
		t.Fatalf("spans %v err %v", spans, err)
	}
	if got := src[spans[0].Start:spans[0].End]; !strings.HasPrefix(got, "\tprecondition {") || !strings.HasSuffix(got, "}") {
		t.Fatalf("span text %q", got)
	}
	runs, _ := operators.ScopedBlockSpans([]byte(src), "m.tf", "run", operators.Scope{})
	if len(runs) != 1 {
		t.Fatalf("runs %v", runs)
	}
}

func TestParseErrorNamesFile(t *testing.T) {
	_, err := operators.GenerateMutants(map[string][]byte{"bad.tf": []byte("x {")}, coreOps())
	if err == nil || !strings.Contains(err.Error(), "bad.tf") {
		t.Fatalf("err %v", err)
	}
}

func TestOrderIsStableByFileThenOperator(t *testing.T) {
	ms, err := operators.GenerateMutants(map[string][]byte{"b.tf": []byte(hcl), "a.tf": []byte(hcl)}, coreOps())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range ms {
		got = append(got, m.File+":"+m.Description)
	}
	one := []string{"remove validation", ">= -> <", "&& -> ||", "can -> !can", "regex {1,8} -> {0,8}", "regex {1,8} -> {1,9}",
		"number length(var.name) >= 1 -> 0", "number length(var.name) >= 1 -> 2",
		"regex ^[a-z]{1,8}$ -> [a-z]{1,8}$", "regex ^[a-z]{1,8}$ -> ^[a-z]{1,8}"}
	var want []string
	for _, f := range []string{"a.tf", "b.tf"} {
		for _, d := range one {
			want = append(want, f+":"+d)
		}
	}
	if !eq(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}

func TestTokenSwapNotAfterWordClass(t *testing.T) {
	contains := operators.TokenSwap{Pattern: mustRe(`contains\(`), Replacement: "!contains(", Label: "c", NotAfter: `!\w`}
	plain := operators.TokenSwap{Pattern: mustRe(`contains\(`), Replacement: "!contains(", Label: "c"}
	cases := []struct {
		expr string // the byte before "contains(" is the last one before it
		op   operators.TokenSwap
		want int
	}{
		{"_contains(a, b)", contains, 0}, {"a0contains(a, b)", contains, 0}, {"a9contains(a, b)", contains, 0},
		{"acontains(a, b)", contains, 0}, {"zcontains(a, b)", contains, 0}, {"Acontains(a, b)", contains, 0},
		{"Zcontains(a, b)", contains, 0}, {"!contains(a, b)", contains, 0},
		{"f(contains(a, b))", contains, 1}, {"[contains(a, b)]", contains, 1}, {"1 + contains(a, b)", contains, 1},
		{"[1,contains(a, b)]", contains, 1}, {"-contains(a, b)", contains, 1}, {"{k=contains(a, b)}", contains, 1},
		{"acontains(a, b)", plain, 1}, {"!contains(a, b)", plain, 1},
	}
	for _, c := range cases {
		t.Run(c.expr, func(t *testing.T) {
			src := "x {\n  condition = " + c.expr + "\n}\n"
			if got := len(mutate(t, c.op, src)); got != c.want {
				t.Fatalf("%s: got %d mutants want %d", c.expr, got, c.want)
			}
		})
	}
}

func TestMatchesAtStringAndCommentEdges(t *testing.T) {
	eqOp := operators.TokenSwap{Pattern: mustRe(` == `), Replacement: " != ", Label: "e"}
	cases := []struct{ name, src, want string }{
		{"match at start of string token", "x {\n  condition = v == \" == \"\n}\n", "x {\n  condition = v != \" == \"\n}\n"},
		{"match right after a comment", "x {\n  condition = a /*c*/ == b\n}\n", "x {\n  condition = a /*c*/ != b\n}\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ms := mutate(t, eqOp, c.src)
			if len(ms) != 1 || ms[0].MutatedText != c.want {
				t.Fatalf("got %+v", ms)
			}
		})
	}
}

func TestBlockRemovalKeywordsAndEdges(t *testing.T) {
	src := "variable \"a\" {\n  validation {\n    condition = true\n  }\n  lifecycle {\n    precondition {\n      condition = true\n    }\n  }\n}\n"
	both := operators.BlockRemoval{Keywords: []string{"validation", "precondition"}}
	ms := mutate(t, both, src)
	if got := descriptions(ms); !eq(got, []string{"remove validation", "remove precondition"}) {
		t.Fatalf("descriptions %v", got)
	}
	cases := []struct {
		name, src, source string
	}{
		{"block at byte 0", "validation {\n  condition = true\n}\n", "condition = true"},
		{"single line at EOF", "validation { condition = true }", ""},
		{"first line mutant without trailing newline", "x { condition = a == b }", "x { condition = a == b }"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var ms []domain.Mutant
			if c.name == "first line mutant without trailing newline" {
				ms = mutate(t, operators.TokenSwap{Pattern: mustRe(` == `), Replacement: " != ", Label: "e"}, c.src)
			} else {
				ms = mutate(t, both, c.src)
			}
			if len(ms) != 1 || ms[0].Line != 1 || ms[0].SourceLine != c.source {
				t.Fatalf("got %+v", ms)
			}
		})
	}
}

func TestSpansAreOrderedBySourcePosition(t *testing.T) {
	src := "a {\n  validation {\n    condition = true\n  }\n}\nvalidation {\n  condition = true\n}\n"
	blocks, err := operators.ScopedBlockSpans([]byte(src), "m.tf", "validation", operators.Scope{})
	if err != nil || len(blocks) != 2 || blocks[0].Start >= blocks[1].Start {
		t.Fatalf("blocks %v err %v", blocks, err)
	}
	src = "x {\n  y { condition = a == b }\n  condition = c == d\n}\n"
	conds, err := operators.ConditionSpans([]byte(src), "m.tf")
	if err != nil || len(conds) != 2 || src[conds[0].Start:conds[0].End] != "a == b" || src[conds[1].Start:conds[1].End] != "c == d" {
		t.Fatalf("conds %v err %v", conds, err)
	}
}

func TestParseGroups(t *testing.T) {
	tests := []struct {
		spec    string
		want    []operators.Group
		wantErr string
	}{
		{"core", []operators.Group{operators.GroupCore}, ""},
		{"all", []operators.Group{operators.GroupCore, operators.GroupSecurity, operators.GroupTags, operators.GroupContract, operators.GroupLogic}, ""},
		{"core,tags", []operators.Group{operators.GroupCore, operators.GroupTags}, ""},
		{" tags , core,tags", []operators.Group{operators.GroupTags, operators.GroupCore}, ""},
		{"core,all", []operators.Group{operators.GroupCore, operators.GroupSecurity, operators.GroupTags, operators.GroupContract, operators.GroupLogic}, ""},
		{"bad", nil, `unknown operator group "bad" (valid: core, security, tags, contract, logic, all)`},
		{"all,bad", nil, `unknown operator group "bad"`},
		{"core,", nil, `unknown operator group ""`},
		{"", nil, `operators must not be empty (valid: core, security, tags, contract, logic, all)`},
		{"  ", nil, `operators must not be empty`},
	}
	for _, tc := range tests {
		got, err := operators.ParseGroups(tc.spec)
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%q: err %v, want %q", tc.spec, err, tc.wantErr)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q: got %v, %v; want %v", tc.spec, got, err, tc.want)
		}
	}
}

func TestResolveFixedOrderAndCoreIdentity(t *testing.T) {
	core := coreOps()
	if len(core) == 0 {
		t.Fatal("core has no operators")
	}
	got := forGroups([]operators.Group{operators.GroupContract, operators.GroupCore}, operators.Options{})
	if len(got) != len(core)+4 || !reflect.DeepEqual(got[:len(core)], core) {
		t.Error("core must come first, followed by the four contract operators")
	}
	if got := forGroups(nil, operators.Options{}); len(got) != 0 {
		t.Errorf("no groups: got %d operators", len(got))
	}
}

func TestGenerateMutantsDropsIdenticalMutantsAcrossGroups(t *testing.T) {
	// "nullable" is both an extra security attribute and a contract operator:
	// the same change must be generated once.
	src := "variable \"v\" {\n  nullable = true\n}\n"
	ops, err := operators.Resolve([]operators.Group{operators.GroupSecurity, operators.GroupContract},
		map[string]operators.Override{"flip_bool": {Extra: map[string][]string{"attributes": {"nullable"}}}},
		operators.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ms, err := operators.GenerateMutants(map[string][]byte{"main.tf": []byte(src)}, ops)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range ms {
		if strings.Contains(m.Description, "nullable") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("got %d nullable mutants, want 1: %v", n, ms)
	}
}

// A match at the very start of a condition has no byte of the expression
// before it, so NotAfter never applies to it, even when the byte that precedes
// the expression in the file (here the blank after "=") is a forbidden one.
func TestTokenSwapNotAfterIgnoresTheByteBeforeTheCondition(t *testing.T) {
	op := operators.TokenSwap{Pattern: mustRe(`contains\(`), Replacement: "!contains(", Label: "c", NotAfter: " "}
	for expr, want := range map[string]int{"contains(a, b)": 1, "x || contains(a, b)": 0} {
		src := "x {\n  condition = " + expr + "\n}\n"
		if got := len(mutate(t, op, src)); got != want {
			t.Errorf("%s: got %d mutants want %d", expr, got, want)
		}
	}
}
