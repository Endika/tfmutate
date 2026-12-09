package operators

import (
	"fmt"
	"strings"

	"github.com/Endika/tfmutate/internal/domain"
)

// Group names a set of mutation operators that are enabled together.
type Group string

// The operator groups, in the fixed order in which their operators run.
const (
	GroupCore     Group = "core"
	GroupSecurity Group = "security"
	GroupTags     Group = "tags"
	GroupContract Group = "contract"
)

// allGroups is the fixed order used by ForGroups and by "all".
var allGroups = []Group{GroupCore, GroupSecurity, GroupTags, GroupContract}

// ValidGroups lists the accepted group names, in order, plus the "all" shorthand.
func ValidGroups() []string {
	var names []string
	for _, g := range allGroups {
		names = append(names, string(g))
	}
	return append(names, "all")
}

// ParseGroups parses a comma-separated list such as "core,tags" or "all".
// Duplicates are dropped; an unknown or empty name is an error that lists the valid ones.
func ParseGroups(spec string) ([]Group, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, fmt.Errorf("operators must not be empty (valid: %s)",
			strings.Join(ValidGroups(), ", "))
	}
	var out []Group
	seen := map[Group]bool{}
	add := func(g Group) {
		if !seen[g] {
			seen[g] = true
			out = append(out, g)
		}
	}
	for _, name := range strings.Split(spec, ",") {
		name = strings.TrimSpace(name)
		if name == "all" {
			for _, g := range allGroups {
				add(g)
			}
			continue
		}
		g := Group(name)
		known := false
		for _, k := range allGroups {
			known = known || g == k
		}
		if !known {
			return nil, fmt.Errorf("unknown operator group %q (valid: %s)",
				name, strings.Join(ValidGroups(), ", "))
		}
		add(g)
	}
	return out, nil
}

// Options carries the settings that tune the operators of a group. The zero
// value selects the defaults.
type Options struct {
	// SecurityAttributesExtra adds boolean attributes to the security flip list.
	SecurityAttributesExtra []string
	// TagPrefixes are the tag namespaces (such as "acme:") whose elements the
	// tags group removes wherever they appear.
	TagPrefixes []string
}

// ForGroups returns the operators of the groups, always in the fixed order
// core, security, tags, contract regardless of the order of the argument.
func ForGroups(groups []Group, opts Options) []domain.Operator {
	want := map[Group]bool{}
	for _, g := range groups {
		want[g] = true
	}
	var ops []domain.Operator
	for _, g := range allGroups {
		if want[g] {
			ops = append(ops, groupOperators(g, opts)...)
		}
	}
	return ops
}

// groupOperators returns the operators of one group.
func groupOperators(g Group, opts Options) []domain.Operator {
	switch g {
	case GroupCore:
		return coreOperators()
	case GroupSecurity:
		return securityOperators(opts.SecurityAttributesExtra)
	case GroupTags:
		return []domain.Operator{TagRemoval{Prefixes: opts.TagPrefixes}}
	case GroupContract:
		return contractOperators()
	}
	return nil
}
