package main

import (
	"fmt"
	"os"
	"strings"

	tfconfig "github.com/Endika/tfmutate/internal/config"
	"github.com/Endika/tfmutate/internal/operators"
)

// loadFileConfig merges the nearest .tfmutate.hcl above the module into cfg.
// Precedence: explicit flag > file > default.
// It also returns the path of the file used ("" when there is none).
func loadFileConfig(cfg config, module string) (config, string, error) {
	path, ok, err := tfconfig.Find(module)
	if err != nil || !ok {
		return cfg, "", err
	}
	fc, err := tfconfig.Load(path)
	if err != nil {
		return cfg, "", err
	}
	cfg = mergeFile(cfg, fc)
	cfg.ConfigPath = path
	return cfg, path, nil
}

// mergeFile applies the file settings that the command line did not set.
func mergeFile(cfg config, fc tfconfig.Config) config {
	if !cfg.EquivalentsSet {
		cfg.Equivalents = fc.EquivalentsPath()
	}
	if d, ok := fc.TimeoutDuration(); ok && !cfg.TimeoutSet {
		cfg.Timeout = d
	}
	cfg.Groups = fc.Groups
	cfg.OperatorOverrides = fc.OperatorOverrides
	cfg.TagPrefixes = fc.TagPrefixes
	cfg.DeprecatedSecurityAttributesExtra = fc.DeprecatedSecurityAttributesExtra
	return cfg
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

// resolveGroups picks the operator groups: explicit --operators, else the
// "operators" setting of .tfmutate.hcl, else core. Either source is validated.
func resolveGroups(cfg config) ([]operators.Group, error) {
	switch {
	case cfg.OperatorsSet:
		return operators.ParseGroups(cfg.OperatorsSpec)
	case cfg.Groups != nil:
		// An explicit empty list is an error, like --operators "".
		g, err := operators.ParseGroups(strings.Join(cfg.Groups, ","))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", cfg.ConfigPath, err)
		}
		return g, nil
	}
	return []operators.Group{operators.GroupCore}, nil
}
