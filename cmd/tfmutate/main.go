// Command tfmutate mutation-tests Terraform modules: it applies small changes
// to the .tf files, in five operator groups (core: validations and
// preconditions; security: security attributes and encryption; tags: tag maps
// and prefixed tag keys; contract: postconditions, checks, asserts and
// nullable; logic: ternaries, operators outside conditions, depends_on and
// ignore_changes), and checks that `terraform test` detects each one. Every
// mutation belongs to a named operator: --list-operators prints the catalog, and
// operator blocks of the optional .tfmutate.hcl turn operators on or off and
// replace or extend their lists. A mutant that fails `terraform validate` is
// reported as INVALID, not killed or survived.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/Endika/tfmutate/internal/adapters"
	"github.com/Endika/tfmutate/internal/app"
	tfconfig "github.com/Endika/tfmutate/internal/config"
	"github.com/Endika/tfmutate/internal/domain"
	"github.com/Endika/tfmutate/internal/operators"
)

// version is set at release time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	// A closed stdout/stderr (`| head`) must surface as a write error, not
	// kill the process before the scratch directory and terraform are cleaned up.
	signal.Ignore(syscall.SIGPIPE)
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// Output to stdout/stderr has nowhere to report its own failure.
func outf(w io.Writer, format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }
func outln(w io.Writer, a ...any)               { _, _ = fmt.Fprintln(w, a...) }
func out(w io.Writer, s string)                 { _, _ = fmt.Fprint(w, s) }

func run(argv []string, stdout, stderr io.Writer) int {
	cfg, err := parseArgs(argv)
	if errors.Is(err, flag.ErrHelp) {
		out(stdout, usageText())
		return 0
	}
	if err != nil {
		outf(stderr, "tfmutate: %v\n\n%s", err, usageText())
		return 2
	}
	if cfg.Version {
		outln(stdout, "tfmutate "+version)
		return 0
	}
	module, err := filepath.Abs(cfg.Module)
	if err != nil {
		outf(stderr, "tfmutate: %v\n", err)
		return 2
	}
	if info, err := os.Stat(module); err != nil || !info.IsDir() {
		outf(stderr, "tfmutate: %s: not a directory\n", cfg.Module)
		return 2
	}
	cfg, used, err := loadFileConfig(cfg, module)
	if err != nil {
		outf(stderr, "tfmutate: %v\n", err)
		return 2
	}
	if used != "" && !cfg.Quiet {
		outf(stderr, "tfmutate: using config %s\n", used)
	}
	groups, err := resolveGroups(cfg)
	if err != nil {
		outf(stderr, "tfmutate: %v\n", err)
		return 2
	}
	if cfg.DeprecatedSecurityAttributesExtra && !cfg.Quiet {
		outf(stderr, "tfmutate: warning: security_attributes_extra is deprecated; "+
			"use operator \"flip_bool\" { attributes_extra = [...] }\n")
	}
	if cfg.ListOperators {
		writeOperatorList(stdout, groups, cfg.OperatorOverrides)
		return 0
	}
	prefixes, auto, err := resolveTagPrefixes(cfg, module, groups)
	if err != nil {
		outf(stderr, "tfmutate: %v\n", err)
		return 2
	}
	if auto && len(prefixes) > 0 && !cfg.Quiet {
		outf(stderr, "tfmutate: tag prefixes: %s (auto)\n", strings.Join(prefixes, ", "))
	}
	equivalents, err := resolveEquivalents(cfg.Equivalents)
	if err != nil {
		outf(stderr, "tfmutate: %v\n", err)
		return 2
	}
	if !cfg.List {
		if info, err := os.Stat(filepath.Join(module, "tests")); err != nil || !info.IsDir() {
			outf(stderr, "tfmutate: %s: no tests/ directory\n", filepath.Base(module))
			return 2
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sigs := make(chan os.Signal, 1)
	notify := []os.Signal{syscall.SIGINT, syscall.SIGTERM}
	// Notify would override an inherited SIG_IGN, so `nohup tfmutate ...` would
	// die when the terminal closes: only handle SIGHUP when it is not ignored.
	if !signal.Ignored(syscall.SIGHUP) {
		notify = append(notify, syscall.SIGHUP)
	}
	signal.Notify(sigs, notify...)
	defer signal.Stop(sigs)
	var received atomic.Int32
	go func() {
		// Only the first signal is acted on. A second one stays in the channel,
		// so a repeated Ctrl-C still waits for terraform's SIGTERM grace period.
		select {
		case s := <-sigs:
			received.Store(int32(s.(syscall.Signal)))
			cancel()
		case <-ctx.Done():
		}
	}()

	scratch, err := os.MkdirTemp("", "tfmutate-")
	if err != nil {
		outf(stderr, "tfmutate: %v\n", err)
		return 2
	}
	defer func() { _ = os.RemoveAll(scratch) }()

	// cfg.Matrix feeds both Isolate (runner) and Options.Matrix (cache key): keep them equal.
	factory := &adapters.RunnerFactory{
		ScratchRoot: scratch, Isolate: cfg.Matrix, Timeout: cfg.Timeout, Terraform: adapters.Terraform{},
	}
	ops, err := operators.Resolve(groups, cfg.OperatorOverrides,
		operators.Options{TagPrefixes: prefixes})
	if err != nil {
		outf(stderr, "tfmutate: %v\n", err)
		return 2
	}
	service := app.Service{
		Operators:   ops,
		Runners:     factory,
		Changes:     adapters.GitChangeDetector{},
		Equivalents: adapters.EquivalentsFile{Path: equivalents},
		ReadFiles:   adapters.ReadModuleFiles,
		ListTests:   adapters.ListTests,
	}

	if !cfg.List {
		if cache := openCache(cfg, stderr); cache != nil {
			service.VerdictCache = cache
			service.ModuleFingerprinter = adapters.TreeFingerprint{}
			service.ToolVersioner = adapters.TerraformVersion{}
		}
	}

	opts := app.Options{Since: cfg.Since, Files: cfg.Files, Jobs: cfg.Jobs, Matrix: cfg.Matrix}
	var stderrMu sync.Mutex // progress and warnings come from worker goroutines
	opts.OnWarning = func(err error) {
		stderrMu.Lock()
		defer stderrMu.Unlock()
		outf(stderr, "tfmutate: warning: %v\n", err)
	}
	// Not silenced by -q: a module whose detection is off must be visible.
	factory.Warn = func(line string) { opts.OnWarning(errors.New(line)) }
	if cfg.List {
		mutants, err := service.Select(module, opts)
		if err != nil {
			outf(stderr, "tfmutate: %v\n", err)
			return 2
		}
		if err := writeMutants(stdout, mutants); err != nil {
			outf(stderr, "tfmutate: %v\n", err)
			return 2
		}
		return 0
	}

	if !cfg.Quiet {
		opts.OnProgress = func(o domain.Outcome, done, total int) {
			stderrMu.Lock()
			defer stderrMu.Unlock()
			// Nobody is reading the progress any more (`| head`): stop the run.
			if _, err := fmt.Fprintln(stderr, progressLine(o, done, total)); err != nil {
				cancel()
			}
		}
	}
	report, err := service.Run(ctx, module, opts)
	if err != nil {
		if sig := received.Load(); sig != 0 && errors.Is(err, context.Canceled) {
			outln(stderr, "\ntfmutate: interrupted: terraform processes terminated")
			return 128 + int(sig)
		}
		outf(stderr, "tfmutate: %v\n", err)
		return 2
	}
	outln(stdout, render(report, cfg.Matrix))
	if report.Passed() {
		return 0
	}
	return 1
}

// openCache returns the verdict cache, or nil when it is disabled or no cache
// directory can be determined (then a warning is printed once).
func openCache(cfg config, stderr io.Writer) *adapters.DirCache {
	if cfg.NoCache {
		return nil
	}
	dir := cfg.CacheDir
	if dir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			outf(stderr, "tfmutate: warning: verdict cache disabled: %v\n", err)
			return nil
		}
		dir = filepath.Join(base, "tfmutate")
	}
	return &adapters.DirCache{Dir: dir, Warn: stderr}
}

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

// writeOperatorList prints one line per catalog operator, in catalog order:
// name, group, D (default in its group) or O (opt-in), and active or inactive.
func writeOperatorList(
	w io.Writer, groups []operators.Group, overrides map[string]operators.Override,
) {
	for _, s := range operators.Catalog() {
		kind, state := "O", "inactive"
		if s.OnByDefault {
			kind = "D"
		}
		if s.Active(groups, overrides[s.Name]) {
			state = "active"
		}
		outf(w, "%s %s %s %s\n", s.Name, s.Group, kind, state)
	}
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

// resolveTagPrefixes returns the tag prefixes of the tags group: the explicit
// "tag_prefixes" list of .tfmutate.hcl (an empty list means no prefix rule),
// else the prefixes detected from the module (auto is then true). Nothing is
// read when the tags group is not selected.
func resolveTagPrefixes(cfg config, module string,
	groups []operators.Group) (prefixes []string, auto bool, err error) {
	if !slices.Contains(groups, operators.GroupTags) {
		return nil, false, nil
	}
	if cfg.TagPrefixes != nil {
		return *cfg.TagPrefixes, false, nil
	}
	files, err := adapters.ReadModuleFiles(module)
	if err != nil {
		return nil, false, err
	}
	tests, err := adapters.ReadModuleTests(module)
	if err != nil {
		return nil, false, err
	}
	return operators.DetectTagPrefixes(files, tests), true, nil
}
