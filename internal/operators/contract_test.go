package operators_test

import (
	"testing"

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
