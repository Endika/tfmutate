package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Endika/tfmutate/internal/operators"
)

func defaultTimeout() time.Duration { return 10 * time.Minute }

// config is the parsed command line.
type config struct {
	Modules        []string
	Recursive      bool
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
	Groups         []operators.Group // --operators; nil when not given, so .tfmutate.hcl decides
	Reports        []reportSpec
	FailUnder      float64 // minimum mutation score in percent; meaningful when FailUnderSet
	FailUnderSet   bool    // --fail-under was given, so it beats .tfmutate.hcl
}

func usageText() string {
	return `usage: tfmutate [flags] module [module...]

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

  module              module directory (must contain tests/; flags may come before or after).
                      Several modules run one after the other, each with its own
                      .tfmutate.hcl; the same directory given twice runs once. With more than one
                      module the header names each by its path relative to the working directory
                      and --files and --list-operators are rejected

output:
  stdout carries one header line (module, killed/total and the declared equivalent
  count, then the non-zero counts of invalid, timed out and cached mutants) and one detail line per
  SURVIVED, INVALID and TIMEOUT mutant, in that order. The lines of each kind are
  sorted by file and then line.
  Several modules print their reports in order, one blank line apart. Exit status: 2 if any
  module failed to run, else 1 if any has survivors, else 0; --report covers the modules
  that completed.
  Unless -q is given, stderr names the .tfmutate.hcl in use (once per process).

flags:
  -r, --recursive     each argument is a root: every directory under it (itself included) with
                      a tests/ holding a *.tftest.hcl is a module; hidden directories are
                      skipped; no module found is an error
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
  --fail-under PCT    pass while the mutation score (killed / (killed + survivors), in percent) is
                      at least PCT, instead of failing on any survivor; 0 to 100 (default: the
                      "fail_under" setting of .tfmutate.hcl, else any survivor fails)
  --report FORMAT=PATH
                      also write a machine-readable report, for every module that
                      completed, even if another fails (exit 2); repeatable, one file per
                      report, "-" is stdout (after the text report). Formats: json, junit, gitlab
                      (Code Quality), sarif, github (workflow annotations), markdown (job or
                      MR summary). File paths in reports are relative to the working directory
  --list              print the mutants as JSON lines and exit; runs no terraform. Each line
                      carries "module", the module path relative to the working directory
  --list-operators    print the operator catalog and exit; runs no terraform. One line per
                      operator: name, group, D (on by default in its group) or O (opt-in),
                      and active or inactive under the current groups and operator blocks
  --version           print the version and exit

environment:
  --since, --files, --jobs, --matrix, --quiet, --equivalents, --timeout, --operators,
  --cache, --no-cache, --report (comma-separated FORMAT=PATH), --recursive and --fail-under can
  be set through TFMUTATE_<NAME>, e.g. TFMUTATE_FAIL_UNDER=80. Precedence: flag, then variable,
  then .tfmutate.hcl, then default. An empty variable counts as unset, an invalid one is a
  usage error. Other TFMUTATE_* variables are ignored.

configuration file:
  .tfmutate.hcl, searched in the module directory and then in each parent, holds
  project settings (the nearest file wins; files are not merged). Every field
  is optional and an explicit flag wins over it:

    operators    = ["core", "security"]      # groups: core, security, tags, contract, logic, all
    tag_prefixes = ["org:"]                  # omitted: detected; []: no prefix rule
    equivalents  = "mutation-equivalents.txt"  # relative to the file itself
    timeout      = "10m"                     # Go duration
    fail_under   = 80                        # minimum mutation score in percent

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
`
}

// percentFlag is a float flag holding a percentage between 0 and 100.
type percentFlag struct{ v *float64 }

func (f percentFlag) String() string { return "" }

func (f percentFlag) Set(s string) error {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || !(v >= 0 && v <= 100) {
		return fmt.Errorf("%q is not a percentage between 0 and 100", s)
	}
	*f.v = v
	return nil
}

// durationFlag is a duration flag that refuses negative values.
type durationFlag struct{ v *time.Duration }

func (f durationFlag) String() string { return "" }

func (f durationFlag) Set(s string) error {
	d, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	if d < 0 {
		return errors.New("must not be negative")
	}
	*f.v = d
	return nil
}

// groupsFlag is the --operators flag, validated when it is parsed.
type groupsFlag struct{ v *[]operators.Group }

func (f groupsFlag) String() string { return "" }

func (f groupsFlag) Set(s string) error {
	g, err := operators.ParseGroups(s)
	if err != nil {
		return err
	}
	*f.v = g
	return nil
}

// envFlags are the flags that TFMUTATE_<NAME> can set (upper case, "-" as "_").
// Any other TFMUTATE_* variable is not ours to read: CI templates use some.
var envFlags = []string{
	"since", "files", "jobs", "matrix", "quiet", "equivalents", "timeout",
	"operators", "cache", "no-cache", "report", "recursive", "fail-under",
}

// shortFlag names the one-letter alias of a flag registered under two names.
var shortFlag = map[string]string{"jobs": "j", "quiet": "q", "recursive": "r"}

func envName(flagName string) string {
	return "TFMUTATE_" + strings.ToUpper(strings.ReplaceAll(flagName, "-", "_"))
}

// applyEnv sets, through the flag's own validation, every allowlisted flag
// that the command line did not set. An empty variable counts as unset;
// TFMUTATE_REPORT holds a comma-separated list of FORMAT=PATH. --cache and
// --no-cache exclude each other, so either on the command line silences both
// variables and a job can override a CI-wide one with the opposite flag.
func applyEnv(fs *flag.FlagSet, lookup func(string) (string, bool)) error {
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	cacheGiven := given["cache"] || given["no-cache"]
	for _, name := range envFlags {
		cacheFlag := name == "cache" || name == "no-cache"
		if given[name] || given[shortFlag[name]] || (cacheGiven && cacheFlag) {
			continue
		}
		value, ok := lookup(envName(name))
		if !ok || value == "" {
			continue
		}
		values := []string{value}
		if name == "report" {
			values = strings.Split(value, ",")
		}
		for _, v := range values {
			if err := fs.Set(name, v); err != nil {
				return fmt.Errorf("%s: %w", envName(name), err)
			}
		}
	}
	return nil
}

// parseArgs parses argv (without the program name) with the process
// environment. Positionals and flags may be interleaved. It returns
// flag.ErrHelp for -h/--help.
func parseArgs(argv []string) (config, error) { return parseArgsEnv(argv, os.LookupEnv) }

// parseArgsEnv is parseArgs with the environment given by lookup. The order
// of precedence is flag, then variable, then .tfmutate.hcl, then default.
func parseArgsEnv(argv []string, lookup func(string) (string, bool)) (config, error) {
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
	fs.BoolVar(&cfg.Recursive, "r", false, "")
	fs.BoolVar(&cfg.Recursive, "recursive", false, "")
	fs.StringVar(&cfg.Equivalents, "equivalents", cfg.Equivalents, "")
	fs.Var(groupsFlag{&cfg.Groups}, "operators", "")
	fs.StringVar(&cfg.CacheDir, "cache", "", "")
	fs.BoolVar(&cfg.NoCache, "no-cache", false, "")
	fs.Var(durationFlag{&cfg.Timeout}, "timeout", "")
	fs.Var(percentFlag{&cfg.FailUnder}, "fail-under", "")
	fs.Var(reportFlag{&cfg.Reports}, "report", "")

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
	if err := applyEnv(fs, lookup); err != nil {
		return config{}, err
	}
	switch {
	case len(positional) == 0:
		return config{}, errors.New("the following arguments are required: module")
	case cfg.NoCache && cfg.CacheDir != "":
		return config{}, errors.New("--cache and --no-cache are mutually exclusive")
	}
	if files != "" { // like --since, an empty value means absent
		for _, name := range strings.Split(files, ",") {
			if name = strings.TrimSpace(name); name == "" {
				return config{}, errors.New("--files: empty file name in the list")
			}
			cfg.Files = append(cfg.Files, name)
		}
	}
	cfg.Modules = positional
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "timeout":
			cfg.TimeoutSet = true
		case "equivalents":
			cfg.EquivalentsSet = true
		case "fail-under":
			cfg.FailUnderSet = true
		}
	})
	return cfg, nil
}
