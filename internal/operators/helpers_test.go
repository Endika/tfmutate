package operators_test

import (
	"regexp"

	"github.com/Endika/tfmutate/internal/domain"
	"github.com/Endika/tfmutate/internal/operators"
)

func mustRe(s string) *regexp.Regexp { return regexp.MustCompile(s) }

// coreOps returns the operators of the core group with default options.
func coreOps() []domain.Operator {
	return operators.ForGroups([]operators.Group{operators.GroupCore}, operators.Options{})
}
