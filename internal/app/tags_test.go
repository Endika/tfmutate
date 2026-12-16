package app_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/Endika/tfmutate/internal/app"
)

func TestDetectTagPrefixesReadsFilesAndTests(t *testing.T) {
	s := app.Service{
		ReadFiles: func(string) (map[string][]byte, error) {
			return map[string][]byte{"main.tf": []byte("r \"a\" \"b\" {\n  tags = { \"acme:owner\" = 1 }\n}\n")}, nil
		},
		ReadTests: func(string) (map[string][]byte, error) {
			return map[string][]byte{"t.tftest.hcl": []byte("variables {\n  tags = { \"zeta:y\" = 1 }\n}\n")}, nil
		},
	}
	got, err := s.DetectTagPrefixes("mod")
	if err != nil || !slices.Equal(got, []string{"acme:", "zeta:"}) {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestDetectTagPrefixesReturnsReadErrors(t *testing.T) {
	boom := errors.New("boom")
	ok := func(string) (map[string][]byte, error) { return nil, nil }
	fail := func(string) (map[string][]byte, error) { return nil, boom }
	for name, s := range map[string]app.Service{
		"files": {ReadFiles: fail, ReadTests: ok},
		"tests": {ReadFiles: ok, ReadTests: fail},
	} {
		if _, err := s.DetectTagPrefixes("mod"); !errors.Is(err, boom) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
