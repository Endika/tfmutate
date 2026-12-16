package operators

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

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
	// Default operators run when their group is selected; the others only run
	// when enabled explicitly.
	Default bool
	Lists   []ListSpec
	Build   func(Settings) domain.Operator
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

func tokenSwaps(pairs ...[3]string) domain.Operator {
	var ops multiOp
	for _, p := range pairs {
		ops = append(ops, TokenSwap{Pattern: regexp.MustCompile(p[0]), Replacement: p[1], Label: p[2]})
	}
	return ops
}

// Catalog returns every named operator, in the fixed order in which they run.
func Catalog() []Spec {
	return []Spec{
		{
			Name: "remove_validation", Group: GroupCore, Default: true,
			Lists: []ListSpec{{Name: "blocks", Default: []string{"validation", "precondition"}}},
			Build: func(s Settings) domain.Operator {
				if len(s.Lists["blocks"]) == 0 {
					return multiOp{}
				}
				return BlockRemoval{Keywords: s.Lists["blocks"]}
			},
		},
		{
			Name: "compare_swap", Group: GroupCore, Default: true,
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
			Name: "boolean_swap", Group: GroupCore, Default: true,
			Build: func(Settings) domain.Operator {
				return tokenSwaps(
					[3]string{` && `, " || ", "&& -> ||"},
					[3]string{` \|\| `, " && ", "|| -> &&"},
				)
			},
		},
		{
			Name: "quantifier_swap", Group: GroupCore, Default: true,
			Build: func(Settings) domain.Operator {
				return tokenSwaps([3]string{`\balltrue\(`, "anytrue(", "alltrue -> anytrue"})
			},
		},
		{
			Name: "negate_call", Group: GroupCore, Default: true,
			Lists: []ListSpec{{Name: "functions", Default: []string{"contains"}}},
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
			Name: "remove_negation", Group: GroupCore, Default: true,
			Build: func(Settings) domain.Operator {
				return TokenSwap{
					Pattern: regexp.MustCompile(`![a-z_]+\(`), Replacement: "", Label: "remove !", CutLen: 1,
				}
			},
		},
		{
			Name: "regex_bound_shift", Group: GroupCore, Default: true,
			Build: func(Settings) domain.Operator { return RegexBoundShift{} },
		},

		{
			Name: "flip_bool", Group: GroupSecurity, Default: true,
			Lists: []ListSpec{{Name: "attributes", Default: securityFlipAttrs}},
			Build: func(s Settings) domain.Operator {
				return SecurityFlip{Attrs: mergeUnique(s.Lists["attributes"], s.Opts.SecurityAttributesExtra)}
			},
		},
		{
			Name: "remove_kms", Group: GroupSecurity, Default: true,
			Lists: []ListSpec{{Name: "attributes", Default: securityKMSAttrs}},
			Build: func(s Settings) domain.Operator {
				return AttributeRemoval{Attrs: s.Lists["attributes"]}
			},
		},
		{
			Name: "value_swap", Group: GroupSecurity, Default: true,
			Lists: []ListSpec{{Name: "swaps", Kind: KindSwaps, DefaultSwaps: []Swap{
				{Attr: "sse_algorithm", From: "aws:kms", To: "AES256"},
				{Attr: "sse_algorithm", From: "aws:kms:dsse", To: "AES256"},
			}}},
			Build: func(s Settings) domain.Operator { return ValueSwap{Swaps: s.Swaps} },
		},

		{
			Name: "tag_removal", Group: GroupTags, Default: true,
			Build: func(s Settings) domain.Operator { return TagRemoval{Prefixes: s.Opts.TagPrefixes} },
		},

		{
			Name: "remove_postcondition", Group: GroupContract, Default: true,
			Build: func(Settings) domain.Operator {
				return BlockRemoval{Keywords: []string{"postcondition"}}
			},
		},
		{
			Name: "remove_check", Group: GroupContract, Default: true,
			Build: func(Settings) domain.Operator {
				return BlockRemoval{Keywords: []string{"check"}, Scope: Scope{TopLevel: true}}
			},
		},
		{
			Name: "remove_assert", Group: GroupContract, Default: true,
			Build: func(Settings) domain.Operator {
				return BlockRemoval{Keywords: []string{"assert"}, Scope: Scope{Parent: "check", KeepLast: true}}
			},
		},
		{
			Name: "flip_nullable", Group: GroupContract, Default: true,
			Build: func(Settings) domain.Operator {
				return SecurityFlip{
					Attrs: []string{"nullable"}, Label: "flip nullable", Blocks: []string{"variable"},
				}
			},
		},
	}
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

func (s Spec) list(name string) (ListSpec, bool) {
	for _, l := range s.Lists {
		if l.Name == name {
			return l, true
		}
	}
	return ListSpec{}, false
}

func (s Spec) listNames(kind ListKind) []string {
	var names []string
	for _, l := range s.Lists {
		if l.Kind == kind {
			names = append(names, l.Name)
		}
	}
	return names
}

// validate checks that the override only names lists the operator has.
func (s Spec) validate(o Override) error {
	checkLists := func(m map[string][]string) error {
		for _, name := range sortedKeys(m) {
			if l, ok := s.list(name); !ok || l.Kind != KindStrings {
				return s.noList(name, s.listNames(KindStrings))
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
	if (o.Swaps != nil || len(o.SwapsExtra) > 0) && len(s.listNames(KindSwaps)) == 0 {
		return s.noList("swaps", s.listNames(KindStrings))
	}
	return nil
}

func (s Spec) noList(name string, valid []string) error {
	if len(valid) == 0 {
		return fmt.Errorf("operator %q has no list %q (it has no lists)", s.Name, name)
	}
	return fmt.Errorf("operator %q has no list %q (valid: %s)",
		s.Name, name, strings.Join(valid, ", "))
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

// Resolve returns the operators to run, in catalog order. An operator runs when
// its override sets Enabled to true, or when its group is selected, it is a
// default operator and its override does not set Enabled to false. An override
// naming an unknown operator or a list the operator lacks is an error.
func Resolve(
	groups []Group, overrides map[string]Override, opts Options,
) ([]domain.Operator, error) {
	catalog := Catalog()
	byName := make(map[string]Spec, len(catalog))
	var names []string
	for _, s := range catalog {
		byName[s.Name] = s
		names = append(names, s.Name)
	}
	for _, name := range sortedKeys(overrides) {
		s, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("unknown operator %q (valid: %s)", name, strings.Join(names, ", "))
		}
		if err := s.validate(overrides[name]); err != nil {
			return nil, err
		}
	}
	var ops []domain.Operator
	for _, s := range catalog {
		o := overrides[s.Name]
		on := s.Default && slices.Contains(groups, s.Group) && (o.Enabled == nil || *o.Enabled)
		if o.Enabled != nil && *o.Enabled {
			on = true
		}
		if on {
			ops = append(ops, s.Build(s.settings(o, opts)))
		}
	}
	return ops, nil
}
