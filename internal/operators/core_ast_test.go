package operators_test

import (
	"strings"
	"testing"

	hclv2 "github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/Endika/tfmutate/internal/domain"
	"github.com/Endika/tfmutate/internal/operators"
)

func cond(expr string) string { return "x {\n  condition = " + expr + "\n}\n" }

type mutantCase struct {
	name, src string
	want      []string // mutated expressions inside cond(), in order; nil: no mutant
	descs     []string
}

func runCases(t *testing.T, op domain.Operator, cases []mutantCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ms := mutate(t, op, c.src)
			var got []string
			for _, m := range ms {
				if _, d := hclsyntax.ParseConfig([]byte(m.MutatedText), "m.tf", hclv2.InitialPos); d.HasErrors() {
					t.Errorf("mutant does not parse: %q", m.MutatedText)
				}
				got = append(got, m.MutatedText)
			}
			want := make([]string, len(c.want))
			for i, w := range c.want {
				want[i] = strings.Replace(c.src, c.src[strings.Index(c.src, "= ")+2:strings.LastIndex(c.src, "\n}")], w, 1)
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

func TestNumberShift(t *testing.T) {
	runCases(t, operators.NumberShift{}, []mutantCase{
		{"both sides", cond("1 < v"), []string{"0 < v", "2 < v"}, []string{"number 1 -> 0", "number 1 -> 2"}},
		{"zero only goes up", cond("v >= 0"), []string{"v >= 1"}, []string{"number 0 -> 1"}},
		{"every comparison", cond("a == 5 && b != 6 && c <= 7 && d > 8"),
			[]string{"a == 4 && b != 6 && c <= 7 && d > 8", "a == 6 && b != 6 && c <= 7 && d > 8",
				"a == 5 && b != 5 && c <= 7 && d > 8", "a == 5 && b != 7 && c <= 7 && d > 8",
				"a == 5 && b != 6 && c <= 6 && d > 8", "a == 5 && b != 6 && c <= 8 && d > 8",
				"a == 5 && b != 6 && c <= 7 && d > 7", "a == 5 && b != 6 && c <= 7 && d > 9"}, nil},
		{"call argument is not an operand", cond("length(v) >= 3"), []string{"length(v) >= 2", "length(v) >= 4"}, nil},
		{"arithmetic operand", cond("v + 1 > w"), nil, nil},
		{"arithmetic inside the comparison keeps its own numbers", cond("v == 2 * 3"), nil, nil},
		{"in a string", cond(`v == "a == 5"`), nil, nil},
		{"in a comment", cond("v == w # x == 5"), nil, nil},
		{"fraction", cond("v < 0.5"), nil, nil},
		{"fraction beside an integer", cond("0.5 < 3"), []string{"0.5 < 2", "0.5 < 4"}, nil},
		{"negative literal", cond("v > -1"), nil, nil},
		{"outside a condition", "x {\n  other = v == 5\n}\n", nil, nil},
	})
}

func TestNumberShiftAcrossBlocks(t *testing.T) {
	src := "a {\n  condition = v > 1\n}\nb {\n  condition = v < 9\n}\n"
	ms := mutate(t, operators.NumberShift{}, src)
	if got := descriptions(ms); !eq(got, []string{"number 1 -> 0", "number 1 -> 2", "number 9 -> 8", "number 9 -> 10"}) {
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
		{"three elements", cond(`contains(["a", "b", "c"], v)`),
			[]string{`contains(["b", "c"], v)`, `contains(["a", "c"], v)`, `contains(["a", "b", ], v)`},
			[]string{`contains remove "a"`, `contains remove "b"`, `contains remove "c"`}},
		{"two elements", cond(`contains(["dev", "prod"], v)`),
			[]string{`contains(["prod"], v)`, `contains(["dev", ], v)`}, nil},
		{"other call before", cond(`length(v) > 0 && contains(["a", "b"], v)`),
			[]string{`length(v) > 0 && contains(["b"], v)`, `length(v) > 0 && contains(["a", ], v)`}, nil},
		{"not a list before", cond(`contains(var.l, v) && contains(["a", "b"], v)`),
			[]string{`contains(var.l, v) && contains(["b"], v)`, `contains(var.l, v) && contains(["a", ], v)`}, nil},
		{"one element", cond(`contains(["a"], v)`), nil, nil},
		{"not a literal list", cond("contains(var.list, v)"), nil, nil},
		{"element is the first argument only", cond(`contains(v, ["a", "b"])`), nil, nil},
		{"in a string", cond(`v == "contains([1, 2], x)"`), nil, nil},
		{"in a comment", cond("v # contains([1, 2], x)"), nil, nil},
		{"outside a condition", "x {\n  other = contains([1, 2], v)\n}\n", nil, nil},
		{"other function", cond(`anytrue(["a", "b"])`), nil, nil},
	})
	src := "x {\n  condition = contains([\n    \"a\",\n    \"b\",\n  ], v)\n}\n"
	ms := mutate(t, operators.ContainsElementRemoval{}, src)
	if len(ms) != 2 || ms[0].MutatedText != "x {\n  condition = contains([\n    \"b\",\n  ], v)\n}\n" || ms[0].Line != 3 {
		t.Fatalf("multi-line: %+v", ms)
	}
}

func TestRegexAnchor(t *testing.T) {
	runCases(t, operators.RegexAnchor{}, []mutantCase{
		{"anchors", cond(`can(regex("^[a-z]$", v))`),
			[]string{`can(regex("[a-z]$", v))`, `can(regex("^[a-z]", v))`}, []string{"regex remove ^", "regex remove $"}},
		{"plus", cond(`can(regex("^a+b+$", v))`),
			[]string{`can(regex("a+b+$", v))`, `can(regex("^a+b+", v))`, `can(regex("^a*b+$", v))`, `can(regex("^a+b*$", v))`}, nil},
		{"regexall without can", cond(`length(regexall("a+", v)) > 0`), []string{`length(regexall("a*", v)) > 0`}, nil},
		{"escaped plus", cond(`can(regex("a\\+b", v))`), nil, nil},
		{"escaped plus and real plus", cond(`can(regex("a\\+b+", v))`), []string{`can(regex("a\\+b*", v))`}, nil},
		{"escaped backslash then plus", cond(`can(regex("a\\\\+", v))`), []string{`can(regex("a\\\\*", v))`}, nil},
		{"escaped dollar", cond(`can(regex("a\\$", v))`), nil, nil},
		{"plus in a class", cond(`can(regex("[a+]", v))`), nil, nil},
		{"interpolated pattern", cond(`can(regex("^${v}+$", w))`), nil, nil},
		{"pattern from a variable before a literal", cond(`can(regex(var.re, v)) && can(regex("a+", v))`),
			[]string{`can(regex(var.re, v)) && can(regex("a*", v))`}, nil},
		{"other call before", cond(`length(v) > 0 && can(regex("a+", v))`),
			[]string{`length(v) > 0 && can(regex("a*", v))`}, nil},
		{"pattern from a variable", cond("can(regex(var.re, v))"), nil, nil},
		{"only the first argument", cond(`can(regex("a", "^b+$"))`), nil, nil},
		{"other function", cond(`can(replace("^a+$", "a", v))`), nil, nil},
		{"in a comment", cond(`v # regex("^a+$", v)`), nil, nil},
		{"outside a condition", "x {\n  other = regex(\"^a+$\", v)\n}\n", nil, nil},
		{"empty pattern", cond(`can(regex("", v))`), nil, nil},
		{"lone caret", cond(`can(regex("^", v))`), []string{`can(regex("", v))`}, nil},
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
