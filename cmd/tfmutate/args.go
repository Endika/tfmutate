package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Endika/tfmutate/internal/operators"
)

func defaultTimeout() time.Duration { return 10 * time.Minute }

// config is the parsed command line.
type config struct {
	Module         string
	Since          string   // "" means no scope (also what `--since ""` gives)
	Files          []string // module-relative .tf names; nil means every file
	Jobs           int
	Matrix         bool
	Quiet          bool
	List           bool
	ListOperators  bool
	Version        bool
	Equivalents    string // "" means: the .tfmutate.hcl value, else none
	Timeout        time.Duration
	TimeoutSet     bool   // --timeout was given, so it beats .tfmutate.hcl
	EquivalentsSet bool   // --equivalents was given (even as ""), so it beats .tfmutate.hcl
	CacheDir       string // "" means the default under os.UserCacheDir
	NoCache        bool
	OperatorsSpec  string // --operators value, e.g. "core,tags" or "all"
	OperatorsSet   bool   // --operators was given, so it beats .tfmutate.hcl

	// Settings that only come from .tfmutate.hcl (see mergeFile); read by
	// resolveGroups, resolveTagPrefixes and the operator options.
	ConfigPath string // the .tfmutate.hcl in use, "" when none
	// Groups distinguishes absent (nil) from an explicit empty list; see resolveGroups.
	Groups []string
	// OperatorOverrides are the operator "<name>" blocks, already validated by Load.
	OperatorOverrides map[string]operators.Override
	TagPrefixes       *[]string // nil means auto-detect
	// DeprecatedSecurityAttributesExtra: the file used the obsolete alias; main warns.
	DeprecatedSecurityAttributesExtra bool
}

func usageText() string {
	return `usage: tfmutate [flags] module

Mutation testing for Terraform modules: applies small changes (mutants) to the
.tf files and checks that ` + "`terraform test`" + ` detects every one. Operators come in
groups, selected with --operators:

  core      validations/preconditions: removal and changes to condition operators,
            numbers, contains lists and regexes
  security  security attribute flips, KMS key removal, sse_algorithm swap
  tags      tag-map elements and prefixed tag keys; prefixes are detected from the
            module or set with tag_prefixes
  contract  postcondition, check and assert removal; nullable flip
  logic     ternary swap, operator swap outside conditions, depends_on removal

Selecting a group runs its default operators; opt-in operators (marked O in
--list-operators) only run when enabled in .tfmutate.hcl. "all" selects every
group.

A mutant that makes the module fail ` + "`terraform validate`" + ` is reported as INVALID
(header: ", N invalid"): it counts as neither killed nor survivor. This needs
the module to validate standalone; otherwise detection is off, with a warning.

  module              module directory (must contain tests/; flags may come before or after)

output:
  stdout carries one header line (module, killed/total and the declared equivalent
  count, then the non-zero counts of invalid, timed out and cached mutants) and one detail line per
  SURVIVED, INVALID and TIMEOUT mutant, in that order. The lines of each kind are
  sorted by file and then line.
  Unless -q is given, stderr names the .tfmutate.hcl in use (once per process).

flags:
  --since REF         only mutate .tf lines changed since this git ref (empty means all lines)
  --files LIST        only mutate these files: comma-separated names relative to the module
                      (e.g. main.tf,variables.tf); applied after --since
  -j, --jobs N        mutants evaluated in parallel (default 1)
  --matrix            report duplicate and subsumed tests (isolates every test: slower)
  -q, --quiet         do not print progress per mutant
  --equivalents PATH  declared equivalent mutants (default: the "equivalents" setting of
                      .tfmutate.hcl; none if neither is given; "" forces none)
  --timeout DUR       limit per terraform test run, 0 for none (default: the "timeout"
                      setting of .tfmutate.hcl, else 10m)
  --operators LIST    operator groups, comma-separated: core, security, tags, contract, logic,
                      or all (default: the "operators" setting of .tfmutate.hcl, else core)
  --cache DIR         verdict cache directory (default: the user cache directory + /tfmutate);
                      the cache key covers the module directory and the local ./ or ../
                      module sources it calls, wherever they live
  --no-cache          do not read or write the verdict cache
  --list              print the mutants as JSON lines and exit; runs no terraform
  --list-operators    print the operator catalog and exit; runs no terraform. One line per
                      operator: name, group, D (on by default in its group) or O (opt-in),
                      and active or inactive under the current groups and operator blocks
  --version           print the version and exit

configuration file:
  .tfmutate.hcl, searched in the module directory and then in each parent, holds
  project settings (the nearest file wins; files are not merged). Every field
  is optional and an explicit flag wins over it:

    operators    = ["core", "security"]      # groups: core, security, tags, contract, logic, all
    tag_prefixes = ["org:"]                  # omitted: detected; []: no prefix rule
    equivalents  = "mutation-equivalents.txt"  # relative to the file itself
    timeout      = "10m"                     # Go duration

    # One block per operator (see --list-operators for the names). enabled = true
    # turns an operator on even when its group is not selected; enabled = false
    # turns it off. <list> replaces a default list, <list>_extra adds to it.
    operator "flip_bool" {                   # these two run when security is selected
      attributes_extra = ["my_flag"]         # extra boolean attributes to flip
    }
    operator "value_swap" {
      swaps_extra = [{ attribute = "sse_algorithm", from = "aws:kms", to = "aws:kms:dsse" }]
    }
    operator "remove_validation" {
      enabled = false
    }
    operator "open_cidr" {
      enabled = true                         # opt-in operators need this
    }

    An operator runs when its block says enabled = true, or when its group is
    selected, it is a default (D) operator and the block does not say
    enabled = false. Values must be literals; the file is limited to 1 MiB.

  security_attributes_extra = [...] is deprecated: use
  operator "flip_bool" { attributes_extra = [...] }. It still works and warns on stderr
  (unless -q).
`
}

// parseArgs parses argv (without the program name). Positionals and flags may
// be interleaved. It returns flag.ErrHelp for -h/--help.
func parseArgs(argv []string) (config, error) {
	cfg := config{Jobs: 1, Timeout: defaultTimeout()}
	fs := flag.NewFlagSet("tfmutate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&cfg.Since, "since", "", "")
	var files string
	fs.StringVar(&files, "files", "", "")
	fs.IntVar(&cfg.Jobs, "j", cfg.Jobs, "")
	fs.IntVar(&cfg.Jobs, "jobs", cfg.Jobs, "")
	fs.BoolVar(&cfg.Matrix, "matrix", false, "")
	fs.BoolVar(&cfg.Quiet, "q", false, "")
	fs.BoolVar(&cfg.Quiet, "quiet", false, "")
	fs.BoolVar(&cfg.List, "list", false, "")
	fs.BoolVar(&cfg.ListOperators, "list-operators", false, "")
	fs.BoolVar(&cfg.Version, "version", false, "")
	fs.StringVar(&cfg.Equivalents, "equivalents", cfg.Equivalents, "")
	fs.StringVar(&cfg.OperatorsSpec, "operators", "", "")
	fs.StringVar(&cfg.CacheDir, "cache", "", "")
	fs.BoolVar(&cfg.NoCache, "no-cache", false, "")
	fs.DurationVar(&cfg.Timeout, "timeout", cfg.Timeout, "")

	var positional []string
	rest := argv
	for {
		if err := fs.Parse(rest); err != nil {
			return config{}, err
		}
		rest = fs.Args()
		if len(rest) == 0 {
			break
		}
		positional = append(positional, rest[0])
		rest = rest[1:]
	}
	if cfg.Version {
		return cfg, nil
	}
	switch {
	case len(positional) == 0:
		return config{}, errors.New("the following arguments are required: module")
	case len(positional) > 1:
		return config{}, fmt.Errorf("unrecognized arguments: %v", positional[1:])
	case cfg.NoCache && cfg.CacheDir != "":
		return config{}, errors.New("--cache and --no-cache are mutually exclusive")
	case cfg.Timeout < 0:
		return config{}, errors.New("--timeout must not be negative")
	}
	if files != "" { // like --since, an empty value means absent
		for _, name := range strings.Split(files, ",") {
			if name = strings.TrimSpace(name); name == "" {
				return config{}, errors.New("--files: empty file name in the list")
			}
			cfg.Files = append(cfg.Files, name)
		}
	}
	cfg.Module = positional[0]
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "timeout":
			cfg.TimeoutSet = true
		case "equivalents":
			cfg.EquivalentsSet = true
		case "operators":
			cfg.OperatorsSet = true
		}
	})
	return cfg, nil
}
