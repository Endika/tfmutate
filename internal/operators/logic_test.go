package operators_test

import (
	"strings"
	"testing"

	"github.com/Endika/tfmutate/internal/domain"
	"github.com/Endika/tfmutate/internal/operators"
)

// texts returns "description|mutated text" per mutant, after checking that each
// one parses and that the description is a single line.
func texts(t *testing.T, op domain.Operator, src string) []string {
	t.Helper()
	ms := mutate(t, op, src)
	assertParse(t, ms)
	var out []string
	for _, m := range ms {
		if strings.Contains(m.Description, "\n") {
			t.Errorf("multi-line description %q", m.Description)
		}
		out = append(out, m.Description+"|"+m.MutatedText)
	}
	return out
}

func TestTernarySwap(t *testing.T) {
	t.Run("locals, outputs and resources", func(t *testing.T) {
		src := "locals {\n  a = var.x ? 1 : 2\n}\noutput \"o\" {\n  value = (var.y\n    ? \"p\"\n    : \"q\")\n}\nresource \"r\" \"n\" {\n  count = var.z ? 1 : 0\n  nested {\n    k = var.w ? \"${var.a ? \"i\" : \"j\"}\" : \"k\"\n  }\n}\n"
		got := texts(t, operators.TernarySwap{}, src)
		want := []string{
			"ternary swap var.x|locals {\n  a = var.x ? 2 : 1\n}\noutput \"o\" {\n  value = (var.y\n    ? \"p\"\n    : \"q\")\n}\nresource \"r\" \"n\" {\n  count = var.z ? 1 : 0\n  nested {\n    k = var.w ? \"${var.a ? \"i\" : \"j\"}\" : \"k\"\n  }\n}\n",
			"ternary swap var.y|locals {\n  a = var.x ? 1 : 2\n}\noutput \"o\" {\n  value = (var.y\n    ? \"q\"\n    : \"p\")\n}\nresource \"r\" \"n\" {\n  count = var.z ? 1 : 0\n  nested {\n    k = var.w ? \"${var.a ? \"i\" : \"j\"}\" : \"k\"\n  }\n}\n",
			"ternary swap var.z|locals {\n  a = var.x ? 1 : 2\n}\noutput \"o\" {\n  value = (var.y\n    ? \"p\"\n    : \"q\")\n}\nresource \"r\" \"n\" {\n  count = var.z ? 0 : 1\n  nested {\n    k = var.w ? \"${var.a ? \"i\" : \"j\"}\" : \"k\"\n  }\n}\n",
			"ternary swap var.w|locals {\n  a = var.x ? 1 : 2\n}\noutput \"o\" {\n  value = (var.y\n    ? \"p\"\n    : \"q\")\n}\nresource \"r\" \"n\" {\n  count = var.z ? 1 : 0\n  nested {\n    k = var.w ? \"k\" : \"${var.a ? \"i\" : \"j\"}\"\n  }\n}\n",
			"ternary swap var.a|locals {\n  a = var.x ? 1 : 2\n}\noutput \"o\" {\n  value = (var.y\n    ? \"p\"\n    : \"q\")\n}\nresource \"r\" \"n\" {\n  count = var.z ? 1 : 0\n  nested {\n    k = var.w ? \"${var.a ? \"j\" : \"i\"}\" : \"k\"\n  }\n}\n",
		}
		eqMutants(t, got, want)
	})
	t.Run("identical results are skipped", func(t *testing.T) {
		if ms := mutate(t, operators.TernarySwap{}, "locals {\n  a = var.x ? 1 : 1\n}\n"); len(ms) != 0 {
			t.Errorf("got %v", descriptions(ms))
		}
	})
	t.Run("ternary in a string or a comment", func(t *testing.T) {
		src := "locals {\n  a = \"x ? 1 : 2\"\n  # b = v ? 1 : 2\n  c = <<EOT\nv ? 1 : 2\nEOT\n}\n"
		if ms := mutate(t, operators.TernarySwap{}, src); len(ms) != 0 {
			t.Errorf("got %v", descriptions(ms))
		}
	})
	t.Run("description is cut after 60 characters", func(t *testing.T) {
		long := "(" + strings.Repeat("var.abcdefghi &&\n  ", 6) + "var.z)"
		for _, tc := range []struct{ cond, want string }{
			{"v" + strings.Repeat("a", 59), "v" + strings.Repeat("a", 59)},
			{"v" + strings.Repeat("a", 60), "v" + strings.Repeat("a", 59) + "..."},
			{long, strings.Join(strings.Fields(long), " ")[:60] + "..."},
		} {
			ms := mutate(t, operators.TernarySwap{}, "locals {\n  a = "+tc.cond+" ? 1 : 2\n}\n")
			if len(ms) != 1 || ms[0].Description != "ternary swap "+tc.want || strings.Contains(ms[0].Description, "\n") {
				t.Errorf("%q: got %q", tc.cond, descriptions(ms))
			}
		}
	})
	t.Run("inside for expressions and dynamic blocks", func(t *testing.T) {
		src := "locals {\n  a = [for x in var.l : x.a ? 1 : 2 if x.b]\n}\nresource \"r\" \"y\" {\n  dynamic \"d\" {\n    for_each = var.l\n    content {\n      k = d.value.on ? \"p\" : \"q\"\n    }\n  }\n}\n"
		got := texts(t, operators.TernarySwap{}, src)
		if len(got) != 2 || !strings.HasPrefix(got[0], "ternary swap x.a|") || !strings.Contains(got[0], "[for x in var.l : x.a ? 2 : 1 if x.b]") ||
			!strings.HasPrefix(got[1], "ternary swap d.value.on|") || !strings.Contains(got[1], "k = d.value.on ? \"q\" : \"p\"") {
			t.Errorf("got %q", got)
		}
	})
	t.Run("a comparison condition is left to its operator swap", func(t *testing.T) {
		for _, cond := range []string{"v == null", "v != null", "v <= 1", "v >= 1", "(v == null)", "((v >= 1))"} {
			outside := "locals {\n  a = " + cond + " ? 1 : 2\n}\n"
			inside := "x {\n  condition = " + cond + " ? true : false\n}\n"
			for _, src := range []string{outside, inside} {
				if ms := mutate(t, operators.TernarySwap{}, src); len(ms) != 0 {
					t.Errorf("%q: got %v", src, descriptions(ms))
				}
			}
		}
		// The same change comes from the operator swaps instead.
		in := "x {\n  condition = v == null ? true : false\n}\n"
		got := texts(t, coreOps()[1], in)
		eqMutants(t, got, []string{"== -> !=|x {\n  condition = v != null ? true : false\n}\n"})
		eqMutants(t, texts(t, specOp(t, "expression_operator_swap"), "locals {\n  a = v == null ? 1 : 2\n}\n"),
			[]string{"== -> !=|locals {\n  a = v != null ? 1 : 2\n}\n"})
	})
	t.Run("other conditions still mutate", func(t *testing.T) {
		for _, src := range []string{
			"locals {\n  a = v > 1 ? 1 : 2\n}\n",
			"locals {\n  a = v < 1 ? 1 : 2\n}\n",
			"locals {\n  a = var.enabled ? 1 : 0\n}\n",
			"locals {\n  a = v && w ? 1 : 0\n}\n",
			"locals {\n  a = !v ? 1 : 0\n}\n",
			"x {\n  condition = v > 1 ? true : false\n}\n",
			"x {\n  condition = var.enabled ? true : false\n}\n",
			"x {\n  other = !v ? true : false\n  condition = true\n}\n",
		} {
			if ms := mutate(t, operators.TernarySwap{}, src); len(ms) != 1 {
				t.Errorf("%q: got %v", src, descriptions(ms))
			}
		}
	})
	t.Run("a negated condition inside a condition attribute is left to remove_negation", func(t *testing.T) {
		for _, src := range []string{
			"x {\n  condition = !v ? true : false\n}\n",
			"x {\n  condition = (!contains(l, v)) ? true : false\n}\n",
		} {
			if ms := mutate(t, operators.TernarySwap{}, src); len(ms) != 0 {
				t.Errorf("%q: got %v", src, descriptions(ms))
			}
		}
	})
	t.Run("a condition attribute is covered too", func(t *testing.T) {
		got := texts(t, operators.TernarySwap{}, "x {\n  condition = v ? a : b\n}\n")
		eqMutants(t, got, []string{"ternary swap v|x {\n  condition = v ? b : a\n}\n"})
	})
}

func TestBinaryOperatorSwapOutsideConditions(t *testing.T) {
	op := specOp(t, "expression_operator_swap")
	t.Run("every comparison and boolean operator", func(t *testing.T) {
		src := "locals {\n  a = x == 1 && y != 2\n  b = x <= 1 || y >= 2\n  c = x > 1\n  d = x < 1\n}\n"
		got := texts(t, op, src)
		want := []string{
			"== -> !=|locals {\n  a = x != 1 && y != 2\n  b = x <= 1 || y >= 2\n  c = x > 1\n  d = x < 1\n}\n",
			"&& -> |||locals {\n  a = x == 1 || y != 2\n  b = x <= 1 || y >= 2\n  c = x > 1\n  d = x < 1\n}\n",
			"!= -> ==|locals {\n  a = x == 1 && y == 2\n  b = x <= 1 || y >= 2\n  c = x > 1\n  d = x < 1\n}\n",
			"<= -> >|locals {\n  a = x == 1 && y != 2\n  b = x > 1 || y >= 2\n  c = x > 1\n  d = x < 1\n}\n",
			"|| -> &&|locals {\n  a = x == 1 && y != 2\n  b = x <= 1 && y >= 2\n  c = x > 1\n  d = x < 1\n}\n",
			">= -> <|locals {\n  a = x == 1 && y != 2\n  b = x <= 1 || y < 2\n  c = x > 1\n  d = x < 1\n}\n",
			"> -> >=|locals {\n  a = x == 1 && y != 2\n  b = x <= 1 || y >= 2\n  c = x >= 1\n  d = x < 1\n}\n",
			"< -> <=|locals {\n  a = x == 1 && y != 2\n  b = x <= 1 || y >= 2\n  c = x > 1\n  d = x <= 1\n}\n",
		}
		eqMutants(t, got, want)
	})
	t.Run("operators inside strings and comments stay", func(t *testing.T) {
		src := "locals {\n  a = \"x == y\" == v # a == b\n  /* c && d */\n}\n"
		got := texts(t, op, src)
		eqMutants(t, got, []string{"== -> !=|locals {\n  a = \"x == y\" != v # a == b\n  /* c && d */\n}\n"})
	})
	t.Run("template interpolation and parentheses", func(t *testing.T) {
		src := "locals {\n  a = \"${(x) == (y) ? 1 : 2}\"\n  b = ((p) && (q)) || r\n}\n"
		got := texts(t, op, src)
		eqMutants(t, got, []string{
			"== -> !=|locals {\n  a = \"${(x) != (y) ? 1 : 2}\"\n  b = ((p) && (q)) || r\n}\n",
			"&& -> |||locals {\n  a = \"${(x) == (y) ? 1 : 2}\"\n  b = ((p) || (q)) || r\n}\n",
			"|| -> &&|locals {\n  a = \"${(x) == (y) ? 1 : 2}\"\n  b = ((p) && (q)) && r\n}\n",
		})
	})
	t.Run("not inside a condition attribute", func(t *testing.T) {
		src := "variable \"a\" {\n  validation {\n    condition = var.a == 1 && var.b != 2\n    error_message = \"x\"\n  }\n}\n"
		if ms := mutate(t, op, src); len(ms) != 0 {
			t.Errorf("got %v", descriptions(ms))
		}
		// Core still covers them.
		n := 0
		for _, c := range coreOps() {
			n += len(mutate(t, c, src))
		}
		if n == 0 {
			t.Error("core does not mutate the condition")
		}
	})
	t.Run("tight operators, nesting and arithmetic", func(t *testing.T) {
		got := texts(t, op, "locals {\n  a = (x==1)==y\n  b = p + q * 2\n}\n")
		eqMutants(t, got, []string{
			"== -> !=|locals {\n  a = (x!=1)==y\n  b = p + q * 2\n}\n",
			"== -> !=|locals {\n  a = (x==1)!=y\n  b = p + q * 2\n}\n",
		})
	})
	t.Run("a condition inside a larger attribute is not a condition attribute", func(t *testing.T) {
		got := texts(t, op, "locals {\n  condition_x = a == b\n}\n")
		eqMutants(t, got, []string{"== -> !=|locals {\n  condition_x = a != b\n}\n"})
	})
}

func TestIgnoreChangesRemoval(t *testing.T) {
	op := operators.IgnoreChangesRemoval{}
	t.Run("multi-line list", func(t *testing.T) {
		src := "resource \"r\" \"x\" {\n  lifecycle {\n    ignore_changes = [\n      tags,\n      ami,\n    ]\n  }\n}\n"
		got := texts(t, op, src)
		eqMutants(t, got, []string{
			"ignore_changes remove tags|resource \"r\" \"x\" {\n  lifecycle {\n    ignore_changes = [\n      ami,\n    ]\n  }\n}\n",
			"ignore_changes remove ami|resource \"r\" \"x\" {\n  lifecycle {\n    ignore_changes = [\n      tags,\n    ]\n  }\n}\n",
		})
	})
	t.Run("inline and single", func(t *testing.T) {
		src := "resource \"r\" \"x\" {\n  lifecycle { ignore_changes = [tags[\"a\"], ami] }\n}\nresource \"r\" \"y\" {\n  lifecycle {\n    ignore_changes = [tags]\n  }\n}\n"
		got := texts(t, op, src)
		eqMutants(t, got, []string{
			"ignore_changes remove tags[\"a\"]|resource \"r\" \"x\" {\n  lifecycle { ignore_changes = [ami] }\n}\nresource \"r\" \"y\" {\n  lifecycle {\n    ignore_changes = [tags]\n  }\n}\n",
			"ignore_changes remove ami|resource \"r\" \"x\" {\n  lifecycle { ignore_changes = [tags[\"a\"], ] }\n}\nresource \"r\" \"y\" {\n  lifecycle {\n    ignore_changes = [tags]\n  }\n}\n",
			"ignore_changes remove tags|resource \"r\" \"x\" {\n  lifecycle { ignore_changes = [tags[\"a\"], ami] }\n}\nresource \"r\" \"y\" {\n  lifecycle {\n    ignore_changes = []\n  }\n}\n",
		})
	})
	t.Run("all is left alone", func(t *testing.T) {
		if ms := mutate(t, op, "resource \"r\" \"x\" {\n  lifecycle {\n    ignore_changes = all\n  }\n}\n"); len(ms) != 0 {
			t.Errorf("got %v", descriptions(ms))
		}
	})
	t.Run("outside lifecycle", func(t *testing.T) {
		if ms := mutate(t, op, "locals {\n  ignore_changes = [a, b]\n}\n"); len(ms) != 0 {
			t.Errorf("got %v", descriptions(ms))
		}
	})
}

func TestRemoveDependsOn(t *testing.T) {
	spec, ok := operators.Lookup("remove_depends_on")
	if !ok {
		t.Fatal("remove_depends_on is not in the catalog")
	}
	op := spec.Build(operators.Settings{})
	t.Run("data and module blocks", func(t *testing.T) {
		src := "data \"d\" \"x\" {\n  depends_on = [aws_s3_bucket.b]\n  name       = \"x\"\n}\nmodule \"m\" {\n  source     = \"./m\"\n  depends_on = [module.n]\n}\n"
		check(t, op, src, []want{
			{"remove depends_on", "data \"d\" \"x\" {\n  name       = \"x\"\n}\nmodule \"m\" {\n  source     = \"./m\"\n  depends_on = [module.n]\n}\n", "depends_on = [aws_s3_bucket.b]", 2},
			{"remove depends_on", "data \"d\" \"x\" {\n  depends_on = [aws_s3_bucket.b]\n  name       = \"x\"\n}\nmodule \"m\" {\n  source     = \"./m\"\n}\n", "depends_on = [module.n]", 7},
		})
	})
	t.Run("resource and output blocks never change a plan", func(t *testing.T) {
		src := "resource \"r\" \"x\" {\n  depends_on = [a.b]\n}\noutput \"o\" {\n  value      = 1\n  depends_on = [a.b]\n}\n"
		if ms := mutate(t, op, src); len(ms) != 0 {
			t.Errorf("got %v", descriptions(ms))
		}
	})
	t.Run("depends_on absent", func(t *testing.T) {
		if ms := mutate(t, op, "module \"m\" {\n  source = \"./m\"\n}\n"); len(ms) != 0 {
			t.Errorf("got %v", descriptions(ms))
		}
	})
}

func TestLogicGroup(t *testing.T) {
	var names []string
	for _, s := range operators.Catalog() {
		if s.Group == operators.GroupLogic {
			names = append(names, s.Name)
			if s.OnByDefault != (s.Name != "ignore_changes_removal") {
				t.Errorf("%s: OnByDefault is %v", s.Name, s.OnByDefault)
			}
		}
	}
	if got := strings.Join(names, ","); got != "ternary_swap,expression_operator_swap,remove_depends_on,ignore_changes_removal" {
		t.Errorf("logic operators: %s", got)
	}
	vg := operators.ValidGroups()
	if vg[len(vg)-2] != "logic" || vg[len(vg)-1] != "all" {
		t.Errorf("valid groups %v", vg)
	}
	if len(forGroups([]operators.Group{operators.GroupCore}, operators.Options{})) !=
		len(coreOps()) {
		t.Error("core changed")
	}
}

func TestConditionOperatorsOnTheAST(t *testing.T) {
	wrap := func(cond string) string {
		return "variable \"a\" {\n  validation {\n    condition = " + cond + "\n    error_message = \"x\"\n  }\n}\n"
	}
	for _, c := range []struct{ name, op, from, to, want string }{
		{"tight equality", "compare_swap", "a==b", "== -> !=", "a!=b"},
		{"tight greater or equal", "compare_swap", "a>=b", ">= -> <", "a<b"},
		{"tight and", "boolean_swap", "x&&y", "&& -> ||", "x||y"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := texts(t, specOp(t, c.op), wrap(c.from))
			eqMutants(t, got, []string{c.to + "|" + wrap(c.want)})
		})
	}
	t.Run("strings and comments inside a condition", func(t *testing.T) {
		src := wrap("\"x == y\" == v # a == b")
		got := texts(t, specOp(t, "compare_swap"), src)
		eqMutants(t, got, []string{"== -> !=|" + wrap("\"x == y\" != v # a == b")})
	})
	t.Run("interpolation inside a condition", func(t *testing.T) {
		got := texts(t, specOp(t, "compare_swap"), wrap("\"${a==b}\" == c"))
		eqMutants(t, got, []string{
			"== -> !=|" + wrap("\"${a!=b}\" == c"),
			"== -> !=|" + wrap("\"${a==b}\" != c"),
		})
	})
	t.Run("outside a condition only expression_operator_swap acts", func(t *testing.T) {
		src := "locals {\n  a = x==1 && y\n}\n"
		for _, name := range []string{"compare_swap", "boolean_swap"} {
			if ms := mutate(t, specOp(t, name), src); len(ms) != 0 {
				t.Errorf("%s: got %v", name, descriptions(ms))
			}
		}
		if ms := mutate(t, specOp(t, "expression_operator_swap"), src); len(ms) != 2 {
			t.Errorf("got %v", descriptions(ms))
		}
	})
	t.Run("only its own swaps", func(t *testing.T) {
		src := wrap("a==b && c")
		eqMutants(t, texts(t, specOp(t, "boolean_swap"), src),
			[]string{"&& -> |||" + wrap("a==b || c")})
	})
}
