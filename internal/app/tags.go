package app

import "github.com/Endika/tfmutate/internal/operators"

// DetectTagPrefixes deduces the tag namespaces used by the module's files and
// tests.
func (s Service) DetectTagPrefixes(module string) ([]string, error) {
	files, err := s.ReadFiles(module)
	if err != nil {
		return nil, err
	}
	tests, err := s.ReadTests(module)
	if err != nil {
		return nil, err
	}
	return operators.DetectTagPrefixes(files, tests), nil
}
