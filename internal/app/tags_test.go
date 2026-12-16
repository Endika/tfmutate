package app_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/Endika/tfmutate/internal/app"
)

func TestDetectTagPrefixesReadsFilesAndTests(t *testing.T) {
	s := app.Service{Source: source{
		files: map[string][]byte{"main.tf": []byte("r \"a\" \"b\" {\n  tags = { \"acme:owner\" = 1 }\n}\n")},
		tests: map[string][]byte{"t.tftest.hcl": []byte("variables {\n  tags = { \"zeta:y\" = 1 }\n}\n")},
	}}
	got, err := s.DetectTagPrefixes("mod")
	if err != nil || !slices.Equal(got, []string{"acme:", "zeta:"}) {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestDetectTagPrefixesReturnsReadErrors(t *testing.T) {
	boom := errors.New("boom")
	for name, src := range map[string]source{
		"files": {filesErr: boom},
		"tests": {testsErr: boom},
	} {
		if _, err := (app.Service{Source: src}).DetectTagPrefixes("mod"); !errors.Is(err, boom) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
