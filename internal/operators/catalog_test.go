package operators_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/Endika/tfmutate/internal/operators"
)

func TestCatalogInvariants(t *testing.T) {
	groups := operators.ValidGroups()
	groups = groups[:len(groups)-1] // drop "all"
	last := -1
	for _, s := range operators.Catalog() {
		idx := slices.Index(groups, string(s.Group))
		if idx < 0 {
			t.Fatalf("%s: group %q is not in allGroups", s.Name, s.Group)
		}
		if idx < last {
			t.Errorf("%s: group %q breaks the order of the groups", s.Name, s.Group)
		}
		last = idx
		names := map[string]bool{}
		swaps := 0
		for _, l := range s.Lists {
			if names[l.Name] || l.Name == "enabled" || strings.HasSuffix(l.Name, "_extra") {
				t.Errorf("%s: invalid or duplicate list name %q", s.Name, l.Name)
			}
			names[l.Name] = true
			if (l.Kind == operators.KindSwaps) != (l.Name == "swaps") {
				t.Errorf("%s: list %q: only the swaps list may (and must) hold swaps", s.Name, l.Name)
			}
			if l.Kind == operators.KindSwaps {
				swaps++
			}
		}
		if swaps > 1 {
			t.Errorf("%s: %d swaps lists", s.Name, swaps)
		}
	}
	if got := strings.Join(groups, ","); got != "core,security,tags,contract,logic" {
		t.Errorf("groups %s", got)
	}
}

func TestLookup(t *testing.T) {
	if s, ok := operators.Lookup("flip_bool"); !ok || s.Name != "flip_bool" {
		t.Errorf("Lookup(flip_bool) = %v, %v", s, ok)
	}
	if _, ok := operators.Lookup("nope"); ok {
		t.Error("Lookup(nope) found an operator")
	}
}

func TestValidateOverride(t *testing.T) {
	if err := operators.ValidateOverride("flip_bool", operators.Override{Extra: map[string][]string{"attributes": {"x"}}}); err != nil {
		t.Errorf("valid override: %v", err)
	}
	if err := operators.ValidateOverride("nope", operators.Override{}); err == nil || !strings.Contains(err.Error(), "flip_bool") {
		t.Errorf("unknown operator: %v", err)
	}
}

func TestCatalogNamesUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range operators.Catalog() {
		if s.Name == "" || seen[s.Name] {
			t.Errorf("empty or duplicate operator name %q", s.Name)
		}
		seen[s.Name] = true
	}
	if len(seen) == 0 {
		t.Fatal("empty catalog")
	}
}

func ptr[T any](v T) *T { return &v }

func TestResolve(t *testing.T) {
	const src = `variable "v" {
  validation {
    condition     = contains(["a"], var.v) && var.v != ""
    error_message = "bad"
  }
}
resource "t" "x" {
  encrypted = true
  kms_key_id = "k"
  sse_algorithm = "aws:kms"
  multi_az = false
  effect = "Deny"
  cidr_blocks = ["10.0.0.0/8"]
}
`
	core := []operators.Group{operators.GroupCore}
	sec := []operators.Group{operators.GroupSecurity}
	cases := []struct {
		name      string
		groups    []operators.Group
		overrides map[string]operators.Override
		want      []string
		absent    []string
	}{
		{
			name: "group default runs its default operators", groups: sec,
			want:   []string{"flip encrypted", "remove kms_key_id", "sse_algorithm aws:kms -> AES256"},
			absent: []string{"remove validation"},
		},
		{
			name: "a selected group leaves its opt-in operators out", groups: sec,
			want:   []string{"flip encrypted"},
			absent: []string{"flip multi_az", "effect Deny -> Allow", "cidr_blocks 10.0.0.0/8 -> 0.0.0.0/0"},
		},
		{
			name: "enabled true runs an opt-in operator even when its group is not selected", groups: core,
			overrides: map[string]operators.Override{"open_cidr": {Enabled: ptr(true)}},
			want:      []string{"remove validation", "cidr_blocks 10.0.0.0/8 -> 0.0.0.0/0"},
			absent:    []string{"effect Deny -> Allow"},
		},
		{
			name: "enabled true runs an operator outside the selected groups", groups: core,
			overrides: map[string]operators.Override{"remove_kms": {Enabled: ptr(true)}},
			want:      []string{"remove validation", "remove kms_key_id"},
			absent:    []string{"flip encrypted"},
		},
		{
			name: "enabled false switches off an operator of a selected group", groups: sec,
			overrides: map[string]operators.Override{"flip_bool": {Enabled: ptr(false)}},
			want:      []string{"remove kms_key_id"},
			absent:    []string{"flip encrypted"},
		},
		{
			name: "enabled false on one operator leaves its neighbours running", groups: core,
			overrides: map[string]operators.Override{"compare_swap": {Enabled: ptr(false)}},
			want:      []string{"remove validation", "&& -> ||"},
			absent:    []string{"!= -> =="},
		},
		{
			name: "an empty list leaves the operator with no values", groups: sec,
			overrides: map[string]operators.Override{"flip_bool": {Lists: map[string][]string{"attributes": {}}}},
			want:      []string{"remove kms_key_id"},
			absent:    []string{"flip encrypted"},
		},
		{
			name: "an empty blocks list removes nothing", groups: core,
			overrides: map[string]operators.Override{"remove_validation": {Lists: map[string][]string{"blocks": {}}}},
			want:      []string{"!= -> =="},
			absent:    []string{"remove validation"},
		},
		{
			name: "a list replaces the default", groups: sec,
			overrides: map[string]operators.Override{"remove_kms": {Lists: map[string][]string{"attributes": {"sse_algorithm"}}}},
			want:      []string{"remove sse_algorithm", "flip encrypted"},
			absent:    []string{"remove kms_key_id"},
		},
		{
			name: "extra adds without duplicates", groups: sec,
			overrides: map[string]operators.Override{"remove_kms": {Extra: map[string][]string{"attributes": {"kms_key_id", "sse_algorithm", "sse_algorithm"}}}},
			want:      []string{"remove kms_key_id", "remove sse_algorithm"},
		},
		{
			name: "negate_call takes its functions from the list", groups: core,
			overrides: map[string]operators.Override{"negate_call": {Lists: map[string][]string{"functions": {"can"}}}},
			want:      []string{"remove validation"},
			absent:    []string{"contains -> !contains"},
		},
		{
			name: "swaps replace and extend the default pairs", groups: sec,
			overrides: map[string]operators.Override{"value_swap": {
				Swaps:      &[]operators.Swap{{Attr: "kms_key_id", From: "k", To: "z"}},
				SwapsExtra: []operators.Swap{{Attr: "kms_key_id", From: "k", To: "z"}, {Attr: "sse_algorithm", From: "aws:kms", To: "x"}},
			}},
			want:   []string{"kms_key_id k -> z", "sse_algorithm aws:kms -> x"},
			absent: []string{"sse_algorithm aws:kms -> AES256"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ops, err := operators.Resolve(c.groups, c.overrides, operators.Options{})
			if err != nil {
				t.Fatal(err)
			}
			ms, err := operators.GenerateMutants(map[string][]byte{"main.tf": []byte(src)}, ops)
			if err != nil {
				t.Fatal(err)
			}
			assertParse(t, ms)
			got := descriptions(ms)
			for _, w := range c.want {
				if !slices.Contains(got, w) {
					t.Errorf("missing %q in %q", w, got)
				}
			}
			for _, a := range c.absent {
				if slices.Contains(got, a) {
					t.Errorf("unexpected %q in %q", a, got)
				}
			}
		})
	}
}

func TestResolveExtraDoesNotDuplicateTheDefault(t *testing.T) {
	ops, err := operators.Resolve([]operators.Group{operators.GroupSecurity},
		map[string]operators.Override{"flip_bool": {Extra: map[string][]string{"attributes": {"encrypted", "encrypted"}}}},
		operators.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ms := mutate(t, ops[0], "r {\n  encrypted = true\n}\n")
	if len(ms) != 1 {
		t.Fatalf("got %d mutants, want 1: %v", len(ms), ms)
	}
}

func TestResolveAddsExtraAttributesToFlipBoolOnce(t *testing.T) {
	ops, err := operators.Resolve([]operators.Group{operators.GroupSecurity},
		map[string]operators.Override{"flip_bool": {Extra: map[string][]string{"attributes": {"a", "b", "a"}}}},
		operators.Options{})
	if err != nil {
		t.Fatal(err)
	}
	got := descriptions(mutate(t, ops[0], "r {\n  a = true\n  b = true\n}\n"))
	if !eq(got, []string{"flip a", "flip b"}) {
		t.Fatalf("got %q", got)
	}
}

func TestResolveErrors(t *testing.T) {
	cases := []struct {
		name      string
		overrides map[string]operators.Override
		want      []string
	}{
		{"unknown operator", map[string]operators.Override{"nope": {}}, []string{`unknown operator "nope"`, "flip_bool", "compare_swap"}},
		{"list not supported", map[string]operators.Override{"flip_bool": {Lists: map[string][]string{"functions": {"x"}}}}, []string{`"flip_bool"`, `"functions"`, "valid: attributes"}},
		{"extra not supported", map[string]operators.Override{"remove_kms": {Extra: map[string][]string{"blocks": {"x"}}}}, []string{`"remove_kms"`, `"blocks"`, "valid: attributes"}},
		{"valid lists include every kind", map[string]operators.Override{"value_swap": {Extra: map[string][]string{"x": {"a"}}}}, []string{`"value_swap"`, "valid: swaps"}},
		{"operator without lists", map[string]operators.Override{"boolean_swap": {Lists: map[string][]string{"x": {}}}}, []string{`"boolean_swap"`, "no lists"}},
		{"swaps not supported", map[string]operators.Override{"flip_bool": {Swaps: &[]operators.Swap{}}}, []string{`"flip_bool"`, `"swaps"`, "valid: attributes"}},
		{"swaps extra not supported", map[string]operators.Override{"flip_bool": {SwapsExtra: []operators.Swap{{}}}}, []string{`"swaps"`}},
		{"a string list is not a swaps list", map[string]operators.Override{"value_swap": {Lists: map[string][]string{"swaps": {"x"}}}}, []string{`list "swaps" of operator "value_swap"`, "objects"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ops, err := operators.Resolve([]operators.Group{operators.GroupCore}, c.overrides, operators.Options{})
			if err == nil || ops != nil {
				t.Fatalf("got %v, %v; want an error", ops, err)
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
}

func TestSpecActive(t *testing.T) {
	yes, no := true, false
	core, _ := operators.Lookup("compare_swap")
	flip, _ := operators.Lookup("flip_bool")
	g := []operators.Group{operators.GroupCore}
	for _, c := range []struct {
		name string
		spec operators.Spec
		o    operators.Override
		want bool
	}{
		{"default of a selected group", core, operators.Override{}, true},
		{"group not selected", flip, operators.Override{}, false},
		{"disabled", core, operators.Override{Enabled: &no}, false},
		{"enabled outside its group", flip, operators.Override{Enabled: &yes}, true},
	} {
		if got := c.spec.Active(g, c.o); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}
