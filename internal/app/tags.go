package app

import (
	"github.com/Endika/tfmutate/internal/domain"
	"github.com/Endika/tfmutate/internal/operators"
)

// DetectTagPrefixes deduces the tag namespaces used by the module's files and
// tests.
func DetectTagPrefixes(src domain.ModuleSource, module string) ([]string, error) {
	files, err := src.Files(module)
	if err != nil {
		return nil, err
	}
	tests, err := src.Tests(module)
	if err != nil {
		return nil, err
	}
	return operators.DetectTagPrefixes(files, tests), nil
}
