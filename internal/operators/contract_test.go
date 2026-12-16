package operators_test

import (
	"strings"
	"testing"

	"github.com/Endika/tfmutate/internal/domain"
	"github.com/Endika/tfmutate/internal/operators"
)

func contractOps() []operators.Group { return []operators.Group{operators.GroupContract} }

func runContract(t *testing.T, src string) []string {
	t.Helper()
	var all []string
	for _, op := range operators.ForGroups(contractOps(), operators.Options{}) {
		ms := mutate(t, op, src)
		assertParse(t, ms)
		for _, m := range ms {
			all = append(all, m.Description+"|"+m.MutatedText)
		}
	}
	return all
}

func eqMutants(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d %q, want %d %q", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("mutant %d:\n got %q\nwant %q", i, got[i], want[i])
		}
	}
}

func TestContractPostcondition(t *testing.T) {
	src := "data \"x\" \"y\" {\n  lifecycle {\n    postcondition {\n      condition     = self.ok\n      error_message = \"no\"\n    }\n  }\n}\n"
	check(t, operators.BlockRemoval{Keywords: []string{"postcondition"}}, src, []want{
		{"remove postcondition", "data \"x\" \"y\" {\n  lifecycle {\n\n  }\n}\n", "condition     = self.ok", 3},
	})
}

func TestContractCheckAndAssert(t *testing.T) {
	src := "check \"c\" {\n  assert {\n    condition     = true\n    error_message = \"a\"\n  }\n  assert {\n    condition     = false\n    error_message = \"b\"\n  }\n}\n"
	got := runContract(t, src)
	eqMutants(t, got, []string{
		"remove check|\n",
		"remove assert|check \"c\" {\n\n  assert {\n    condition     = false\n    error_message = \"b\"\n  }\n}\n",
		"remove assert|check \"c\" {\n  assert {\n    condition     = true\n    error_message = \"a\"\n  }\n\n}\n",
	})
	ms := mutate(t, operators.BlockRemoval{Keywords: []string{"check"}, Scope: operators.Scope{TopLevel: true}}, src)
	if ms[0].Line != 1 || ms[0].SourceLine != "assert {" {
		t.Errorf("check identity: %+v", ms[0])
	}
}

func TestContractOnlyAssertIsKept(t *testing.T) {
	// Removing the only assert would leave an invalid check block.
	src := "check \"c\" {\n  assert {\n    condition = true\n    error_message = \"a\"\n  }\n}\n"
	got := runContract(t, src)
	eqMutants(t, got, []string{"remove check|\n"})
}

func TestContractAssertOnlyInsideCheck(t *testing.T) {
	src := "resource \"x\" \"y\" {\n  assert {\n    condition = true\n  }\n  assert {\n    condition = true\n  }\n}\n"
	eqMutants(t, runContract(t, src), nil)
}

func TestContractCheckOnlyTopLevel(t *testing.T) {
	src := "resource \"x\" \"y\" {\n  check {\n    a = 1\n  }\n}\n"
	eqMutants(t, runContract(t, src), nil)
}

func TestContractNullable(t *testing.T) {
	flip := operators.SecurityFlip{Attrs: []string{"nullable"}, Label: "flip nullable", Blocks: []string{"variable"}}
	src := "variable \"a\" {\n  nullable = false\n}\n\nresource \"x\" \"y\" {\n  nullable = true\n  nested {\n    nullable = true\n  }\n}\n\nvariable \"b\" {\n  nullable = true\n}\n\nvariable \"c\" {\n  nullable = var.x\n}\n\nvariable \"d\" {\n  validation {\n    nullable = true\n  }\n}\n"
	check(t, flip, src, []want{
		{"flip nullable", "variable \"a\" {\n  nullable = true\n}\n\nresource \"x\" \"y\" {\n  nullable = true\n  nested {\n    nullable = true\n  }\n}\n\nvariable \"b\" {\n  nullable = true\n}\n\nvariable \"c\" {\n  nullable = var.x\n}\n\nvariable \"d\" {\n  validation {\n    nullable = true\n  }\n}\n", "nullable = false", 2},
		{"flip nullable", "variable \"a\" {\n  nullable = false\n}\n\nresource \"x\" \"y\" {\n  nullable = true\n  nested {\n    nullable = true\n  }\n}\n\nvariable \"b\" {\n  nullable = false\n}\n\nvariable \"c\" {\n  nullable = var.x\n}\n\nvariable \"d\" {\n  validation {\n    nullable = true\n  }\n}\n", "nullable = true", 13},
	})
}

func TestContractFlipVariableDefault(t *testing.T) {
	op := operators.VariableDefaultFlip{}
	src := "variable \"a\" {\n  default = true\n}\n\nvariable \"b\" {\n  default = false\n}\n\nvariable \"c\" {\n  default = !true\n}\n\nvariable \"d\" {\n  default = var.x\n}\n\nvariable \"e\" {\n  default = \"true\"\n}\n\nmodule \"m\" {\n  variable \"f\" {\n    default = true\n  }\n}\n\nresource \"r\" \"x\" {\n  default = true\n}\n"
	ms := mutate(t, op, src)
	assertParse(t, ms)
	eqMutants(t, descriptions(ms), []string{`flip default of variable "a"`, `flip default of variable "b"`})
	if want := strings.Replace(src, "default = true\n}\n\nvariable \"b\"", "default = false\n}\n\nvariable \"b\"", 1); ms[0].MutatedText != want {
		t.Errorf("mutated text %q", ms[0].MutatedText)
	}
	if ms[1].Line != 6 || ms[1].SourceLine != "default = false" {
		t.Errorf("identity %+v", ms[1])
	}
	if !strings.Contains(ms[1].MutatedText, "default = true\n}\n\nvariable \"c\"") {
		t.Errorf("mutated text %q", ms[1].MutatedText)
	}
}

func TestContractRemoveOptionalDefault(t *testing.T) {
	op := operators.OptionalDefaultRemoval{}
	src := "variable \"a\" {\n  type = object({ n = optional(string, \"x\"), m = optional(number) })\n}\n"
	ms := mutate(t, op, src)
	assertParse(t, ms)
	eqMutants(t, descriptions(ms), []string{`remove optional default of "n"`})
	if want := "variable \"a\" {\n  type = object({ n = optional(string), m = optional(number) })\n}\n"; ms[0].MutatedText != want {
		t.Errorf("mutated text %q", ms[0].MutatedText)
	}
}

func TestContractRemoveOptionalDefaultNested(t *testing.T) {
	src := "variable \"a\" {\n  type = object({ a = optional(object({ b = optional(bool, true) }), {}) })\n}\n"
	ms := mutate(t, operators.OptionalDefaultRemoval{}, src)
	assertParse(t, ms)
	eqMutants(t, descriptions(ms), []string{`remove optional default of "a"`, `remove optional default of "b"`})
	if want := "variable \"a\" {\n  type = object({ a = optional(object({ b = optional(bool, true) })) })\n}\n"; ms[0].MutatedText != want {
		t.Errorf("outer %q", ms[0].MutatedText)
	}
	if want := "variable \"a\" {\n  type = object({ a = optional(object({ b = optional(bool) }), {}) })\n}\n"; ms[1].MutatedText != want {
		t.Errorf("inner %q", ms[1].MutatedText)
	}
}

func TestContractRemoveOptionalDefaultMultilineAndTrailingComma(t *testing.T) {
	src := "variable \"a\" {\n  type = object({\n    a = optional(\n      object({\n        x = string\n      }),\n      {},\n    ),\n  })\n}\n\nvariable \"b\" {\n  type = object({\n    k = optional(string, \"d\",),\n  })\n}\n"
	ms := mutate(t, operators.OptionalDefaultRemoval{}, src)
	assertParse(t, ms)
	eqMutants(t, descriptions(ms), []string{`remove optional default of "a"`, `remove optional default of "k"`})
	if want := "    a = optional(\n      object({\n        x = string\n      })\n    ),\n"; !strings.Contains(ms[0].MutatedText, want) {
		t.Errorf("multiline %q", ms[0].MutatedText)
	}
	if !strings.Contains(ms[1].MutatedText, "k = optional(string),\n") {
		t.Errorf("trailing comma %q", ms[1].MutatedText)
	}
}

func TestContractRemoveOptionalDefaultDescribedByTypeText(t *testing.T) {
	// Outside an object attribute there is no key: the text of T identifies the site.
	src := "variable \"a\" {\n  type = optional(object({\n    x = string\n  }), {})\n}\n"
	ms := mutate(t, operators.OptionalDefaultRemoval{}, src)
	assertParse(t, ms)
	eqMutants(t, descriptions(ms), []string{`remove optional default of "object({ x = string })"`})
}

func TestContractRemoveOptionalDefaultSkips(t *testing.T) {
	src := "variable \"a\" {\n  type = object({ n = optional(string) })\n}\n\nresource \"r\" \"x\" {\n  type = optional(string, \"x\")\n}\n"
	if ms := mutate(t, operators.OptionalDefaultRemoval{}, src); len(ms) != 0 {
		t.Errorf("got %q", descriptions(ms))
	}
}

func TestContractLoosenType(t *testing.T) {
	src := "variable \"a\" {\n  type = string\n}\n\nvariable \"b\" {\n  type = any\n}\n\nvariable \"c\" {\n  type = object({\n    x = string\n  })\n}\n\nresource \"r\" \"x\" {\n  type = string\n}\n"
	ms := mutate(t, operators.TypeLoosening{}, src)
	assertParse(t, ms)
	eqMutants(t, descriptions(ms), []string{`loosen type of variable "a"`, `loosen type of variable "c"`})
	if !strings.HasPrefix(ms[0].MutatedText, "variable \"a\" {\n  type = any\n}\n") {
		t.Errorf("a: %q", ms[0].MutatedText)
	}
	if want := "variable \"c\" {\n  type = any\n}\n"; !strings.Contains(ms[1].MutatedText, want) {
		t.Errorf("c: %q", ms[1].MutatedText)
	}
	if ms[1].Line != 10 {
		t.Errorf("line %d", ms[1].Line)
	}
}

func TestContractOptInOperatorsAreOffByDefault(t *testing.T) {
	// The three new operators are O: contract with no block yields only D ones.
	src := "variable \"a\" {\n  type    = bool\n  default = true\n}\n"
	if got := runContract(t, src); len(got) != 0 {
		t.Errorf("opt-in operators ran by default: %q", got)
	}
}

func TestContractSkipsOtherBlocksAndUnlabeledVariables(t *testing.T) {
	// Non-variable and unlabeled blocks come first: later variables still mutate.
	src := "resource \"r\" \"x\" {\n  default = true\n  type = string\n}\n\nvariable {\n  default = true\n  type = string\n}\n\nvariable \"v\" {\n  default = var.x\n  type = string\n}\n\nvariable \"w\" {\n  default = true\n  type = string\n}\n"
	for op, want := range map[domain.Operator]string{
		operators.VariableDefaultFlip{}: `flip default of variable "w"`,
		operators.TypeLoosening{}:       `loosen type of variable "v"`,
	} {
		ms := mutate(t, op, src)
		assertParse(t, ms)
		if got := descriptions(ms); len(got) == 0 || got[0] != want {
			t.Errorf("%T: got %q, want first %q", op, got, want)
		}
	}
}
