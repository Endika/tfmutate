// Package config reads the optional .tfmutate.hcl file that holds the
// project-specific settings of tfmutate.
package config

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

// FileName is the name of the configuration file looked up above a module.
const FileName = ".tfmutate.hcl"

// Config is the content of a .tfmutate.hcl file. Every field is optional:
// the zero value means "not set".
type Config struct {
	// Operators distinguishes absent (nil: default) from an explicit empty list.
	Operators []string
	// TagPrefixes distinguishes absent (nil: detect automatically) from an
	// explicit empty list (no prefix rule).
	TagPrefixes             *[]string
	Equivalents             string // as written; relative paths are relative to Dir
	Timeout                 string // Go duration, validated by Load
	SecurityAttributesExtra []string
	Dir                     string // directory of the file, base of relative paths
}

// EquivalentsPath returns the equivalents path resolved against the file's
// directory, or "" when the field is not set.
func (c Config) EquivalentsPath() string {
	if c.Equivalents == "" || filepath.IsAbs(c.Equivalents) {
		return c.Equivalents
	}
	return filepath.Join(c.Dir, c.Equivalents)
}

// TimeoutDuration returns the parsed timeout; ok is false when it is not set.
func (c Config) TimeoutDuration() (d time.Duration, ok bool) {
	if c.Timeout == "" {
		return 0, false
	}
	d, err := time.ParseDuration(c.Timeout)
	return d, err == nil
}

// Find looks for FileName in module and then in each parent directory.
func Find(module string) (path string, ok bool, err error) {
	dir, err := filepath.Abs(module)
	if err != nil {
		return "", false, err
	}
	for {
		candidate := filepath.Join(dir, FileName)
		info, statErr := os.Stat(candidate)
		switch {
		case statErr == nil && !info.IsDir():
			return candidate, true, nil
		case statErr != nil && !errors.Is(statErr, os.ErrNotExist):
			return "", false, statErr
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false, nil
		}
		dir = parent
	}
}

// Load reads and validates a configuration file. An unknown field, a value of
// the wrong type or an invalid timeout is an error that names file:line.
func Load(path string) (Config, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return Config{}, err
	}
	file, diags := hclsyntax.ParseConfig(src, path, hcl.InitialPos)
	if diags.HasErrors() {
		return Config{}, diagError(diags)
	}
	if file == nil {
		return Config{}, fmt.Errorf("%s: cannot parse", path)
	}
	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		return Config{}, fmt.Errorf("%s: unexpected body type %T", path, file.Body)
	}
	cfg := Config{Dir: filepath.Dir(abs)}
	if len(body.Blocks) > 0 {
		b := body.Blocks[0]
		return Config{}, fmt.Errorf("%s: unexpected block %q (only attributes are allowed)",
			pos(b.TypeRange), b.Type)
	}
	// Source order, so the first error reported is the first one in the file.
	attrs := make([]*hclsyntax.Attribute, 0, len(body.Attributes))
	for _, a := range body.Attributes {
		attrs = append(attrs, a)
	}
	slices.SortFunc(attrs, func(a, b *hclsyntax.Attribute) int {
		return cmp.Compare(a.SrcRange.Start.Byte, b.SrcRange.Start.Byte)
	})
	for _, attr := range attrs {
		name := attr.Name
		var d hcl.Diagnostics
		switch name {
		case "operators":
			d = gohcl.DecodeExpression(attr.Expr, nil, &cfg.Operators)
			if !d.HasErrors() && cfg.Operators == nil {
				cfg.Operators = []string{} // explicit [] stays distinguishable from absent
			}
		case "tag_prefixes":
			var v []string
			if d = gohcl.DecodeExpression(attr.Expr, nil, &v); !d.HasErrors() {
				if v == nil {
					v = []string{}
				}
				for _, p := range v {
					if !strings.HasSuffix(p, ":") { // also rejects ""
						return Config{}, fmt.Errorf("%s: tag_prefixes: %q must end with \":\"",
							pos(attr.Expr.Range()), p)
					}
				}
				cfg.TagPrefixes = &v
			}
		case "security_attributes_extra":
			d = gohcl.DecodeExpression(attr.Expr, nil, &cfg.SecurityAttributesExtra)
		case "equivalents":
			d = gohcl.DecodeExpression(attr.Expr, nil, &cfg.Equivalents)
		case "timeout":
			if d = gohcl.DecodeExpression(attr.Expr, nil, &cfg.Timeout); !d.HasErrors() {
				dur, perr := time.ParseDuration(cfg.Timeout)
				if perr != nil {
					return Config{}, fmt.Errorf("%s: timeout: %w", pos(attr.Expr.Range()), perr)
				}
				if dur < 0 {
					return Config{}, fmt.Errorf("%s: timeout must not be negative", pos(attr.Expr.Range()))
				}
			}
		default:
			return Config{}, fmt.Errorf("%s: unknown field %q", pos(attr.NameRange), name)
		}
		if d.HasErrors() {
			return Config{}, diagError(d)
		}
	}
	return cfg, nil
}

func pos(r hcl.Range) string { return fmt.Sprintf("%s:%d", r.Filename, r.Start.Line) }

// diagError returns the first error of diags; hcl formats it as file:line,col.
func diagError(diags hcl.Diagnostics) error { return diags.Errs()[0] }
