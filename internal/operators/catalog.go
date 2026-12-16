package operators

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/Endika/tfmutate/internal/domain"
)

// ListKind says what a configurable list of an operator holds.
type ListKind int

// The kinds of list an operator can expose.
const (
	// KindStrings is a list of plain strings (attributes, functions, blocks).
	KindStrings ListKind = iota
	// KindSwaps is a list of Swap values.
	KindSwaps
)

// Swap names a literal value of an attribute and the value it is replaced with.
type Swap struct{ Attr, From, To string }

// ListSpec describes one configurable list of an operator and its default.
type ListSpec struct {
	Name         string
	Kind         ListKind
	Default      []string
	DefaultSwaps []Swap
}

// Settings carries the resolved lists of one operator, plus the global Options.
type Settings struct {
	// Lists holds the string lists by name.
	Lists map[string][]string
	// Swaps holds the resolved swaps of an operator that has a swaps list.
	Swaps []Swap
	Opts  Options
}

// Spec registers one named operator in the catalog.
type Spec struct {
	Name  string
	Group Group
	// OnByDefault operators run when their group is selected; the others only
	// run when enabled explicitly.
	OnByDefault bool
	Lists       []ListSpec
	Build       func(Settings) domain.Operator
}

// Override is the per-operator configuration: nil Enabled leaves the default.
// Lists replaces a default list, Extra adds to it (without duplicates), and
// Swaps/SwapsExtra do the same for the "swaps" list.
type Override struct {
	Enabled    *bool
	Lists      map[string][]string
	Extra      map[string][]string
	Swaps      *[]Swap
	SwapsExtra []Swap
}

// multiOp runs its operators one after the other and concatenates the mutants.
type multiOp []domain.Operator

// Mutate implements domain.Operator.
func (m multiOp) Mutate(file string, src []byte) ([]domain.Mutant, error) {
	var out []domain.Mutant
	for _, op := range m {
		ms, err := op.Mutate(file, src)
		if err != nil {
			return nil, err
		}
		out = append(out, ms...)
	}
	return out, nil
}

// binarySwap is the replacement of one binary operator of an expression: the
// AST operation, its lexer token and the operator it becomes.
type binarySwap struct {
	op       *hclsyntax.Operation
	token    hclsyntax.TokenType
	from, to string
}

// compareSwaps and booleanSwaps are the pairs of compare_swap and boolean_swap,
// in the order in which the operators run. binarySwaps is the single table both
// the condition operators (as text swaps) and expression_operator_swap use.
var (
	compareSwaps = []binarySwap{
		{hclsyntax.OpEqual, hclsyntax.TokenEqualOp, "==", "!="},
		{hclsyntax.OpNotEqual, hclsyntax.TokenNotEqual, "!=", "=="},
		{hclsyntax.OpLessThanOrEqual, hclsyntax.TokenLessThanEq, "<=", ">"},
		{hclsyntax.OpGreaterThanOrEqual, hclsyntax.TokenGreaterThanEq, ">=", "<"},
		{hclsyntax.OpGreaterThan, hclsyntax.TokenGreaterThan, ">", ">="},
		{hclsyntax.OpLessThan, hclsyntax.TokenLessThan, "<", "<="},
	}
	booleanSwaps = []binarySwap{
		{hclsyntax.OpLogicalAnd, hclsyntax.TokenAnd, "&&", "||"},
		{hclsyntax.OpLogicalOr, hclsyntax.TokenOr, "||", "&&"},
	}
	binarySwaps = slices.Concat(compareSwaps, booleanSwaps)
)

// swapTokens turns the swaps into text swaps of the operator with a space on
// each side, labelled "from -> to".
func swapTokens(swaps []binarySwap) domain.Operator {
	var ops multiOp
	for _, p := range swaps {
		ops = append(ops, TokenSwap{
			Pattern:     regexp.MustCompile(regexp.QuoteMeta(" " + p.from + " ")),
			Replacement: " " + p.to + " ",
			Label:       p.from + " -> " + p.to,
		})
	}
	return ops
}

func tokenSwaps(pairs ...[3]string) domain.Operator {
	var ops multiOp
	for _, p := range pairs {
		ops = append(ops, TokenSwap{Pattern: regexp.MustCompile(p[0]), Replacement: p[1], Label: p[2]})
	}
	return ops
}

// Catalog returns every named operator, in the fixed order in which they run:
// by group, in the order of allGroups, and within a group by position.
func Catalog() []Spec {
	return slices.Concat(coreSpecs(), securitySpecs(), tagSpecs(), contractSpecs(), logicSpecs())
}

// mergeUnique returns the items of base followed by those of more, each once.
func mergeUnique[T comparable](base, more []T) []T {
	out := []T{}
	for _, v := range slices.Concat(base, more) {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// List returns the named list of the operator.
func (s Spec) List(name string) (ListSpec, bool) {
	for _, l := range s.Lists {
		if l.Name == name {
			return l, true
		}
	}
	return ListSpec{}, false
}

// ListNames returns the names of every list of the operator, of any kind.
func (s Spec) ListNames() []string {
	var names []string
	for _, l := range s.Lists {
		names = append(names, l.Name)
	}
	return names
}

// Validate checks that the override only names lists the operator has, and
// that each is given in the form its kind takes.
func (s Spec) Validate(o Override) error {
	checkLists := func(m map[string][]string) error {
		for _, name := range sortedKeys(m) {
			l, ok := s.List(name)
			if !ok {
				return s.noList(name)
			}
			if l.Kind != KindStrings {
				return fmt.Errorf("list %q of operator %q takes {attribute, from, to} objects",
					name, s.Name)
			}
		}
		return nil
	}
	if err := checkLists(o.Lists); err != nil {
		return err
	}
	if err := checkLists(o.Extra); err != nil {
		return err
	}
	if o.Swaps != nil || len(o.SwapsExtra) > 0 {
		if _, ok := s.List("swaps"); !ok {
			return s.noList("swaps")
		}
	}
	return nil
}

func (s Spec) noList(name string) error {
	names := s.ListNames()
	if len(names) == 0 {
		return fmt.Errorf("operator %q has no list %q (it has no lists)", s.Name, name)
	}
	return fmt.Errorf("operator %q has no list %q (valid: %s)",
		s.Name, name, strings.Join(names, ", "))
}

// Lookup returns the catalog entry of the named operator.
func Lookup(name string) (Spec, bool) {
	for _, s := range Catalog() {
		if s.Name == name {
			return s, true
		}
	}
	return Spec{}, false
}

// ValidateOverride checks an override against the operator it names: an
// unknown operator, or a list the operator lacks, is an error listing the valid ones.
func ValidateOverride(name string, o Override) error {
	s, ok := Lookup(name)
	if !ok {
		return UnknownOperatorError(name)
	}
	return s.Validate(o)
}

// UnknownOperatorError is the error for a name that is not in the catalog; it
// lists the valid names.
func UnknownOperatorError(name string) error {
	var names []string
	for _, c := range Catalog() {
		names = append(names, c.Name)
	}
	return fmt.Errorf("unknown operator %q (valid: %s)", name, strings.Join(names, ", "))
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// settings resolves the lists of the operator: the default, replaced by the
// override's list when present, plus its extras, without duplicates.
func (s Spec) settings(o Override, opts Options) Settings {
	set := Settings{Lists: map[string][]string{}, Opts: opts}
	for _, l := range s.Lists {
		switch l.Kind {
		case KindSwaps:
			base := l.DefaultSwaps
			if o.Swaps != nil {
				base = *o.Swaps
			}
			set.Swaps = mergeUnique(base, o.SwapsExtra)
		case KindStrings:
			base := l.Default
			if v, ok := o.Lists[l.Name]; ok {
				base = v
			}
			set.Lists[l.Name] = mergeUnique(base, o.Extra[l.Name])
		}
	}
	return set
}

// Active reports whether the operator runs: its override sets Enabled to true,
// or its group is selected, it is a default operator and the override does not
// set Enabled to false.
func (s Spec) Active(groups []Group, o Override) bool {
	if o.Enabled != nil {
		return *o.Enabled
	}
	return s.OnByDefault && slices.Contains(groups, s.Group)
}

// Resolve returns the operators to run, in catalog order. An operator runs when
// its override sets Enabled to true, or when its group is selected, it is a
// default operator and its override does not set Enabled to false. An override
// naming an unknown operator or a list the operator lacks is an error.
func Resolve(
	groups []Group, overrides map[string]Override, opts Options,
) ([]domain.Operator, error) {
	for _, name := range sortedKeys(overrides) {
		if err := ValidateOverride(name, overrides[name]); err != nil {
			return nil, err
		}
	}
	var ops []domain.Operator
	for _, s := range Catalog() {
		o := overrides[s.Name]
		if s.Active(groups, o) {
			ops = append(ops, s.Build(s.settings(o, opts)))
		}
	}
	return ops, nil
}
