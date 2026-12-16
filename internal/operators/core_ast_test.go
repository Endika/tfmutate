package operators_test

import (
	"slices"
	"strings"
	"testing"

	hclv2 "github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/Endika/tfmutate/internal/domain"
	"github.com/Endika/tfmutate/internal/operators"
)

func cond(expr string) string { return "x {\n  condition = " + expr + "\n}\n" }

type mutantCase struct {
	name, expr string
	want       []string // mutated expressions, in order; nil: no mutant
	descs      []string
}

func runCases(t *testing.T, op domain.Operator, cases []mutantCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ms := mutate(t, op, cond(c.expr))
			var got, want []string
			for _, m := range ms {
				assertParses(t, m.MutatedText)
				got = append(got, m.MutatedText)
			}
			for _, w := range c.want {
				want = append(want, cond(w))
			}
			if !eq(got, want) {
				t.Fatalf("got %q\nwant %q", got, want)
			}
			if c.descs != nil && !eq(descriptions(ms), c.descs) {
				t.Fatalf("descriptions %q, want %q", descriptions(ms), c.descs)
			}
		})
	}
}

func assertParses(t *testing.T, text string) {
	t.Helper()
	if _, d := hclsyntax.ParseConfig([]byte(text), "m.tf", hclv2.InitialPos); d.HasErrors() {
		t.Errorf("mutant does not parse: %q", text)
	}
}

func TestNewOperatorsIgnoreWhatIsOutsideAConditionAttribute(t *testing.T) {
	src := "x {\n  other = v == 5 && contains([1, 2], v) && can(regex(\"^a+$\", v))\n}\n"
	for _, op := range []domain.Operator{operators.NumberShift{}, operators.ContainsElementRemoval{}, operators.RegexAnchor{}} {
		if ms := mutate(t, op, src); len(ms) != 0 {
			t.Errorf("%T produced %v", op, descriptions(ms))
		}
	}
}

func TestNumberShift(t *testing.T) {
	runCases(t, operators.NumberShift{}, []mutantCase{
		{"both sides", "1 < v", []string{"0 < v", "2 < v"}, []string{"number 1 < v -> 0", "number 1 < v -> 2"}},
		{"zero only goes up", "v >= 0", []string{"v >= 1"}, []string{"number v >= 0 -> 1"}},
		{"every comparison", "a == 5 && b != 6 && c <= 7 && d > 8",
			[]string{"a == 4 && b != 6 && c <= 7 && d > 8", "a == 6 && b != 6 && c <= 7 && d > 8",
				"a == 5 && b != 5 && c <= 7 && d > 8", "a == 5 && b != 7 && c <= 7 && d > 8",
				"a == 5 && b != 6 && c <= 6 && d > 8", "a == 5 && b != 6 && c <= 8 && d > 8",
				"a == 5 && b != 6 && c <= 7 && d > 7", "a == 5 && b != 6 && c <= 7 && d > 9"}, nil},
		{"call as the other operand", "length(v) >= 3", []string{"length(v) >= 2", "length(v) >= 4"}, nil},
		{"interpolation inside a template", `"${a == 5}"`, []string{`"${a == 4}"`, `"${a == 6}"`}, nil},
		{"same number twice on a line", "a == 5 || b == 5", []string{"a == 4 || b == 5", "a == 6 || b == 5", "a == 5 || b == 4", "a == 5 || b == 6"},
			[]string{"number a == 5 -> 4", "number a == 5 -> 6", "number b == 5 -> 4", "number b == 5 -> 6"}},
		{"arithmetic operand", "v + 1 > w", nil, nil},
		{"arithmetic inside the comparison keeps its own numbers", "v == 2 * 3", nil, nil},
		{"in a string", `v == "a == 5"`, nil, nil},
		{"in a comment", "v == w # x == 5", nil, nil},
		{"fraction", "v < 0.5", nil, nil},
		{"fraction beside an integer", "0.5 < 3", []string{"0.5 < 2", "0.5 < 4"}, nil},
		{"negative literal", "v > -1", nil, nil},
	})
}

func TestNumberShiftAcrossBlocks(t *testing.T) {
	src := "a {\n  condition = v > 1\n}\nb {\n  condition = v < 9\n}\n"
	ms := mutate(t, operators.NumberShift{}, src)
	if got := descriptions(ms); !eq(got, []string{"number v > 1 -> 0", "number v > 1 -> 2", "number v < 9 -> 8", "number v < 9 -> 10"}) {
		t.Fatalf("descriptions %v", got)
	}
	if ms[0].Line != 2 || ms[2].Line != 5 || ms[2].SourceLine != "condition = v < 9" {
		t.Fatalf("mutants %+v", ms)
	}
	if ms[3].MutatedText != "a {\n  condition = v > 1\n}\nb {\n  condition = v < 10\n}\n" {
		t.Fatalf("text %q", ms[3].MutatedText)
	}
}

func TestContainsElementRemoval(t *testing.T) {
	runCases(t, operators.ContainsElementRemoval{}, []mutantCase{
		{"three elements", `contains(["a", "b", "c"], v)`,
			[]string{`contains(["b", "c"], v)`, `contains(["a", "c"], v)`, `contains(["a", "b", ], v)`},
			[]string{`contains remove "a"`, `contains remove "b"`, `contains remove "c"`}},
		{"two elements", `contains(["dev", "prod"], v)`,
			[]string{`contains(["prod"], v)`, `contains(["dev", ], v)`}, nil},
		{"other call before", `length(v) > 0 && contains(["a", "b"], v)`,
			[]string{`length(v) > 0 && contains(["b"], v)`, `length(v) > 0 && contains(["a", ], v)`}, nil},
		{"not a list before", `contains(var.l, v) && contains(["a", "b"], v)`,
			[]string{`contains(var.l, v) && contains(["b"], v)`, `contains(var.l, v) && contains(["a", ], v)`}, nil},
		{"multi-line element", "contains([\n  join(\"\", [\n    \"y\",\n  ]),\n  \"b\",\n], v)",
			[]string{"contains([\n  \"b\",\n], v)", "contains([\n  join(\"\", [\n    \"y\",\n  ]),\n], v)"}, nil},
		{"one element", `contains(["a"], v)`, nil, nil},
		{"not a literal list", "contains(var.list, v)", nil, nil},
		{"element is the first argument only", `contains(v, ["a", "b"])`, nil, nil},
		{"in a string", `v == "contains([1, 2], x)"`, nil, nil},
		{"in a comment", "v # contains([1, 2], x)", nil, nil},
		{"other function", `anytrue(["a", "b"])`, nil, nil},
	})
	src := "x {\n  condition = contains([\n    \"a\",\n    \"b\",\n  ], v)\n}\n"
	ms := mutate(t, operators.ContainsElementRemoval{}, src)
	if len(ms) != 2 || ms[0].MutatedText != "x {\n  condition = contains([\n    \"b\",\n  ], v)\n}\n" || ms[0].Line != 3 {
		t.Fatalf("multi-line: %+v", ms)
	}
}

func TestRegexAnchor(t *testing.T) {
	runCases(t, operators.RegexAnchor{}, []mutantCase{
		{"anchors", `can(regex("^[a-z]$", v))`,
			[]string{`can(regex("[a-z]$", v))`, `can(regex("^[a-z]", v))`}, []string{"regex ^[a-z]$ -> [a-z]$", "regex ^[a-z]$ -> ^[a-z]"}},
		{"plus", `can(regex("^a+b+$", v))`,
			[]string{`can(regex("a+b+$", v))`, `can(regex("^a+b+", v))`, `can(regex("^a*b+$", v))`, `can(regex("^a+b*$", v))`}, nil},
		{"regexall without can", `length(regexall("a+", v)) > 0`, []string{`length(regexall("a*", v)) > 0`}, nil},
		{"escaped plus", `can(regex("a\\+b", v))`, nil, nil},
		{"escaped plus and real plus", `can(regex("a\\+b+", v))`, []string{`can(regex("a\\+b*", v))`}, nil},
		{"escaped backslash then plus", `can(regex("a\\\\+", v))`, []string{`can(regex("a\\\\*", v))`}, nil},
		{"two plus on a line", `can(regex("^[a-z]+-[0-9]+$", v))`,
			[]string{`can(regex("[a-z]+-[0-9]+$", v))`, `can(regex("^[a-z]+-[0-9]+", v))`, `can(regex("^[a-z]*-[0-9]+$", v))`, `can(regex("^[a-z]+-[0-9]*$", v))`},
			[]string{"regex ^[a-z]+-[0-9]+$ -> [a-z]+-[0-9]+$", "regex ^[a-z]+-[0-9]+$ -> ^[a-z]+-[0-9]+",
				"regex ^[a-z]+-[0-9]+$ -> ^[a-z]*-[0-9]+$", "regex ^[a-z]+-[0-9]+$ -> ^[a-z]+-[0-9]*$"}},
		{"class starting with a bracket", `can(regex("[]+]a+", v))`, []string{`can(regex("[]+]a*", v))`}, nil},
		{"negated class starting with a bracket", `can(regex("[^]+]a+", v))`, []string{`can(regex("[^]+]a*", v))`}, nil},
		{"posix class", `can(regex("[[:alnum:]+-]a+", v))`, []string{`can(regex("[[:alnum:]+-]a*", v))`}, nil},
		{"dollar in a class", `can(regex("[a$]", v))`, nil, nil},
		{"escaped dollar", `can(regex("a\\$", v))`, nil, nil},
		{"plus in a class", `can(regex("[a+]", v))`, nil, nil},
		{"interpolated pattern", `can(regex("^${v}+$", w))`, nil, nil},
		{"pattern from a variable before a literal", `can(regex(var.re, v)) && can(regex("a+", v))`,
			[]string{`can(regex(var.re, v)) && can(regex("a*", v))`}, nil},
		{"other call before", `length(v) > 0 && can(regex("a+", v))`,
			[]string{`length(v) > 0 && can(regex("a*", v))`}, nil},
		{"pattern from a variable", "can(regex(var.re, v))", nil, nil},
		{"only the first argument", `can(regex("a", "^b+$"))`, nil, nil},
		{"other function", `can(replace("^a+$", "a", v))`, nil, nil},
		{"in a comment", `v # regex("^a+$", v)`, nil, nil},
		{"empty pattern", `can(regex("", v))`, nil, nil},
		{"lone caret", `can(regex("^", v))`, []string{`can(regex("", v))`}, nil},
	})
}

// coreMutants runs the whole core group on a condition and returns the mutated
// expressions of the mutants whose description is desc.
func coreMutants(t *testing.T, expr, desc string) []string {
	t.Helper()
	src := cond(expr)
	var got []string
	for _, op := range coreOps() {
		for _, m := range mutate(t, op, src) {
			if m.Description == desc {
				if _, d := hclsyntax.ParseConfig([]byte(m.MutatedText), "m.tf", hclv2.InitialPos); d.HasErrors() {
					t.Errorf("mutant does not parse: %q", m.MutatedText)
				}
				got = append(got, strings.TrimSuffix(strings.TrimPrefix(m.MutatedText, "x {\n  condition = "), "\n}\n"))
			}
		}
	}
	return got
}

func TestCoreTokenOperatorsOfT3(t *testing.T) {
	cases := []struct {
		name, expr, desc string
		want             []string
	}{
		{"anytrue to alltrue", "anytrue([a, b])", "anytrue -> alltrue", []string{"alltrue([a, b])"}},
		{"anytrue in a string", `v == "anytrue(x)"`, "anytrue -> alltrue", nil},
		{"startswith to endswith", `startswith(v, "a")`, "startswith -> endswith", []string{`endswith(v, "a")`}},
		{"endswith to startswith", `endswith(v, "a")`, "endswith -> startswith", []string{`startswith(v, "a")`}},
		{"affix in a string", `v == "startswith(x)"`, "startswith -> endswith", nil},
		{"affix part of a longer name", `mystartswith(v, "a")`, "startswith -> endswith", nil},
		{"negate can", `can(regex("a", v))`, "can -> !can", []string{`!can(regex("a", v))`}},
		{"negate startswith", `startswith(v, "a")`, "startswith -> !startswith", []string{`!startswith(v, "a")`}},
		{"negate endswith", `endswith(v, "a")`, "endswith -> !endswith", []string{`!endswith(v, "a")`}},
		{"already negated", `!can(v)`, "can -> !can", nil},
		{"remove ! before var", "!var.flag", "remove !", []string{"var.flag"}},
		{"remove ! before local", "!local.flag && b", "remove !", []string{"local.flag && b"}},
		{"remove ! before parenthesis", "!(a && b)", "remove !", []string{"(a && b)"}},
		{"remove ! before call", "!can(v)", "remove !", []string{"can(v)"}},
		{"not equal is no negation", "a != (b)", "remove !", nil},
		{"! before a resource", "!aws_x.y", "remove !", nil},
		{"! inside a string", `v == "!var.x"`, "remove !", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := coreMutants(t, c.expr, c.desc); !eq(got, c.want) {
				t.Fatalf("got %q want %q", got, c.want)
			}
		})
	}
}

func TestContainsElementRemovalDropsWhatNoLongerParses(t *testing.T) {
	// The comment sits between the element and its comma, so removing the
	// element alone would leave "[ /* c */, "b"]", which is not HCL.
	src := cond(`contains(["a" /* c */, "b"], v)`)
	ms := mutate(t, operators.ContainsElementRemoval{}, src)
	if len(ms) != 1 || ms[0].MutatedText != cond(`contains(["a" /* c */, ], v)`) {
		t.Fatalf("got %+v", ms)
	}
}

func TestGenerateMutantsKeepsDescriptionsUniquePerLine(t *testing.T) {
	src := "x {\n  condition = a && b && c\n}\ny {\n  condition = contains([\"a\", \"a\"], v)\n}\n"
	ms, err := operators.GenerateMutants(map[string][]byte{"m.tf": []byte(src)}, coreOps())
	if err != nil {
		t.Fatal(err)
	}
	got := descriptions(ms)
	for _, w := range []string{"&& -> ||", "&& -> || #2", `contains remove "a"`, `contains remove "a" #2`} {
		if !slices.Contains(got, w) {
			t.Errorf("missing %q in %q", w, got)
		}
	}
	seen := map[string]bool{}
	for _, m := range ms {
		key := m.Description + "@" + string(rune('0'+m.Line))
		if seen[key] {
			t.Errorf("repeated description %q", key)
		}
		seen[key] = true
	}
}

func TestGenerateMutantsNormalizesDescriptions(t *testing.T) {
	src := "x {\n  condition = contains([\n\tjoin(\"\",  [\n    \"y\",\n  ]),\n  \"b | c\",\n], v)\n}\n"
	ms, err := operators.GenerateMutants(map[string][]byte{"m.tf": []byte(src)}, coreOps())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`contains remove join("", [ "y", ])`, `contains remove "b / c"`}
	var got []string
	for _, m := range ms {
		if strings.HasPrefix(m.Description, "contains remove") {
			got = append(got, m.Description)
		}
	}
	if !eq(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestRegexUnitsRoles(t *testing.T) {
	// Each case lists every mutated pattern, in order.
	cases := []struct {
		pattern string
		want    []string
	}{
		{`a+`, []string{`a*`}},
		{`\\\\+`, []string{`\\\\*`}},
		{`\\+`, nil},
		{`[]+]+`, []string{`[]+]*`}},
		{`[^]+]+`, []string{`[^]+]*`}},
		{`[[:alnum:]+]+`, []string{`[[:alnum:]+]*`}},
		{`[[:alnum:]+-]a+`, []string{`[[:alnum:]+-]a*`}},
		{`[a\\]+]+`, []string{`[a\\]+]*`}},
		{`$`, []string{``}},
		{`[a[]+`, []string{`[a[]*`}},
		{`[a:]+`, []string{`[a:]*`}},
	}
	for _, c := range cases {
		var got []string
		for _, m := range mutate(t, operators.RegexAnchor{}, cond(`can(regex("`+c.pattern+`", v))`)) {
			got = append(got, strings.TrimSuffix(strings.TrimPrefix(m.MutatedText, "x {\n  condition = can(regex(\""), "\", v))\n}\n"))
		}
		if !eq(got, c.want) {
			t.Errorf("%s: got %q want %q", c.pattern, got, c.want)
		}
	}
}
