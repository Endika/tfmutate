package operators_test

import (
	"regexp"
	"testing"

	"github.com/Endika/tfmutate/internal/domain"
	"github.com/Endika/tfmutate/internal/operators"
)

func mustRe(s string) *regexp.Regexp { return regexp.MustCompile(s) }

// coreOps returns the operators of the core group with default options.
func coreOps() []domain.Operator {
	return forGroups([]operators.Group{operators.GroupCore}, operators.Options{})
}

// forGroups returns the default operators of the groups, in catalog order.
func forGroups(groups []operators.Group, opts operators.Options) []domain.Operator {
	ops, err := operators.Resolve(groups, nil, opts)
	if err != nil {
		panic(err) // no overrides, so Resolve cannot fail
	}
	return ops
}

// specOp builds the operator of the named catalog entry with its defaults.
func specOp(t *testing.T, name string) domain.Operator {
	t.Helper()
	spec, ok := operators.Lookup(name)
	if !ok {
		t.Fatalf("unknown operator %q", name)
	}
	return spec.Build(operators.Settings{})
}
