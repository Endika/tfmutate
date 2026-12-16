package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	tfconfig "github.com/Endika/tfmutate/internal/config"
	"github.com/Endika/tfmutate/internal/operators"
)

// settings are the two inputs of a run, kept apart: what the command line
// gave and what the nearest .tfmutate.hcl says. Each effective setting is
// resolved from both, with the precedence explicit flag > file > default.
type settings struct {
	flags    config
	file     tfconfig.Config // zero value when there is no file
	filePath string          // "" when there is no file
}

// loadSettings pairs the command line with the nearest .tfmutate.hcl above the module.
func loadSettings(flags config, module string) (settings, error) {
	path, ok, err := tfconfig.Find(module)
	if err != nil || !ok {
		return settings{flags: flags}, err
	}
	fc, err := tfconfig.Load(path)
	if err != nil {
		return settings{flags: flags}, err
	}
	return settings{flags: flags, file: fc, filePath: path}, nil
}

// timeout is --timeout, else the file's timeout, else the flag default.
func (s settings) timeout() time.Duration {
	if s.file.TimeoutSet && !s.flags.TimeoutSet {
		return s.file.Timeout
	}
	return s.flags.Timeout
}

// equivalentsPath is --equivalents (even ""), else the file's, else "" (none).
func (s settings) equivalentsPath() string {
	if s.flags.EquivalentsSet {
		return s.flags.Equivalents
	}
	return s.file.EquivalentsPath()
}

// resolveEquivalents checks that the chosen equivalents file exists; "" means none.
func resolveEquivalents(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("equivalents file: %w", err)
	}
	return path, nil
}

// groups picks the operator groups: explicit --operators, else the
// "operators" setting of .tfmutate.hcl, else core. Either source is validated.
func (s settings) groups() ([]operators.Group, error) {
	switch {
	case s.flags.OperatorsSet:
		return operators.ParseGroups(s.flags.OperatorsSpec)
	case s.file.Groups != nil:
		// An explicit empty list is an error, like --operators "".
		g, err := operators.ParseGroups(strings.Join(s.file.Groups, ","))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.filePath, err)
		}
		return g, nil
	}
	return []operators.Group{operators.GroupCore}, nil
}

// failUnder is --fail-under, else the file's fail_under; nil means no threshold.
func (s settings) failUnder() *float64 {
	if s.flags.FailUnderSet {
		v := s.flags.FailUnder
		return &v
	}
	return s.file.FailUnder
}
