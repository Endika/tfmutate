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
	t.Run("long conditions are cut and one line", func(t *testing.T) {
		cond := strings.Repeat("var.abcdefghij &&\n  ", 6) + "var.z"
		ms := mutate(t, operators.TernarySwap{}, "locals {\n  a = ("+cond+") ? 1 : 2\n}\n")
		if len(ms) != 1 || strings.Contains(ms[0].Description, "\n") || !strings.HasSuffix(ms[0].Description, "...") ||
			len(ms[0].Description) != len("ternary swap ")+60+3 {
			t.Errorf("got %q", descriptions(ms))
		}
	})
	t.Run("description is cut after 60 characters", func(t *testing.T) {
		for _, tc := range []struct {
			n      int
			suffix string
		}{{60, ""}, {61, "..."}} {
			cond := "v" + strings.Repeat("a", tc.n-1)
			ms := mutate(t, operators.TernarySwap{}, "locals {\n  a = "+cond+" ? 1 : 2\n}\n")
			if len(ms) != 1 || ms[0].Description != "ternary swap "+cond[:60]+tc.suffix {
				t.Errorf("%d: got %q", tc.n, descriptions(ms))
			}
		}
	})
	t.Run("a condition attribute is covered too", func(t *testing.T) {
		got := texts(t, operators.TernarySwap{}, "x {\n  condition = v ? a : b\n}\n")
		eqMutants(t, got, []string{"ternary swap v|x {\n  condition = v ? b : a\n}\n"})
	})
}

func TestExpressionOperatorSwap(t *testing.T) {
	op := operators.ExpressionOperatorSwap{}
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
	src := "resource \"r\" \"x\" {\n  depends_on = [aws_s3_bucket.b]\n  name       = \"x\"\n}\n"
	check(t, op, src, []want{
		{"remove depends_on", "resource \"r\" \"x\" {\n  name       = \"x\"\n}\n", "depends_on = [aws_s3_bucket.b]", 2},
	})
	if ms := mutate(t, op, "resource \"r\" \"x\" {\n  name = \"x\"\n}\n"); len(ms) != 0 {
		t.Errorf("without depends_on: %v", descriptions(ms))
	}
}

func TestLogicGroup(t *testing.T) {
	var names []string
	for _, s := range operators.Catalog() {
		if s.Group == operators.GroupLogic {
			names = append(names, s.Name)
			if !s.OnByDefault {
				t.Errorf("%s is not on by default inside logic", s.Name)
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
	if len(operators.ForGroups([]operators.Group{operators.GroupCore}, operators.Options{})) !=
		len(coreOps()) {
		t.Error("core changed")
	}
}
