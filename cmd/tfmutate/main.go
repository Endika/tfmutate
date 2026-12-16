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
	"time"

	"github.com/Endika/tfmutate/internal/adapters"
	"github.com/Endika/tfmutate/internal/app"
	"github.com/Endika/tfmutate/internal/domain"
	"github.com/Endika/tfmutate/internal/operators"
	"github.com/Endika/tfmutate/internal/report"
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

// invocation is a command line resolved against the module and its
// .tfmutate.hcl: everything a run needs before any work starts.
type invocation struct {
	settings
	module      string
	groups      []operators.Group
	prefixes    []string
	equivalents string
	timeout     time.Duration
}

func run(argv []string, stdout, stderr io.Writer) int {
	inv, code, done := resolveInvocation(argv, stdout, stderr)
	if done {
		return code
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	received, stopSignals := cancelOnSignal(ctx, cancel)
	defer stopSignals()

	scratch, err := os.MkdirTemp("", "tfmutate-")
	if err != nil {
		outf(stderr, "tfmutate: %v\n", err)
		return 2
	}
	defer func() { _ = os.RemoveAll(scratch) }()

	sink := &stderrSink{w: stderr}
	service, err := newService(inv, scratch, sink.warn)
	if err != nil {
		outf(stderr, "tfmutate: %v\n", err)
		return 2
	}
	opts := app.Options{
		Since: inv.flags.Since, Files: inv.flags.Files, Jobs: inv.flags.Jobs, OnWarning: sink.warn,
	}
	if inv.flags.List {
		return listMutants(service, inv.module, opts, stdout, stderr)
	}
	if !inv.flags.Quiet {
		opts.OnProgress = sink.progress(cancel)
	}
	return runMutation(ctx, service, inv, opts, received, stdout, stderr)
}

// resolveInvocation parses the command line and resolves the module settings.
// When done is true the run is over and code is its exit status.
func resolveInvocation(argv []string, stdout, stderr io.Writer) (
	inv invocation, code int, done bool) {
	cfg, err := parseArgs(argv)
	if errors.Is(err, flag.ErrHelp) {
		out(stdout, usageText())
		return inv, 0, true
	}
	if err != nil {
		outf(stderr, "tfmutate: %v\n\n%s", err, usageText())
		return inv, 2, true
	}
	if cfg.Version {
		outln(stdout, "tfmutate "+version)
		return inv, 0, true
	}
	module, err := filepath.Abs(cfg.Module)
	if err != nil {
		outf(stderr, "tfmutate: %v\n", err)
		return inv, 2, true
	}
	if info, err := os.Stat(module); err != nil || !info.IsDir() {
		outf(stderr, "tfmutate: %s: not a directory\n", cfg.Module)
		return inv, 2, true
	}
	set, err := loadSettings(cfg, module)
	if err != nil {
		outf(stderr, "tfmutate: %v\n", err)
		return inv, 2, true
	}
	if set.filePath != "" && !cfg.Quiet {
		outf(stderr, "tfmutate: using config %s\n", set.filePath)
	}
	groups, err := set.groups()
	if err != nil {
		outf(stderr, "tfmutate: %v\n", err)
		return inv, 2, true
	}
	if cfg.ListOperators {
		writeOperatorList(stdout, groups, set.file.OperatorOverrides)
		return inv, 0, true
	}
	prefixes, auto, err := resolveTagPrefixes(set, module, groups)
	if err != nil {
		outf(stderr, "tfmutate: %v\n", err)
		return inv, 2, true
	}
	if auto && len(prefixes) > 0 && !cfg.Quiet {
		outf(stderr, "tfmutate: tag prefixes: %s (auto)\n", strings.Join(prefixes, ", "))
	}
	equivalents, err := resolveEquivalents(set.equivalentsPath())
	if err != nil {
		outf(stderr, "tfmutate: %v\n", err)
		return inv, 2, true
	}
	if !cfg.List {
		if info, err := os.Stat(filepath.Join(module, "tests")); err != nil || !info.IsDir() {
			outf(stderr, "tfmutate: %s: no tests/ directory\n", filepath.Base(module))
			return inv, 2, true
		}
	}
	return invocation{set, module, groups, prefixes, equivalents, set.timeout()}, 0, false
}

// cancelOnSignal cancels the run on the first SIGINT, SIGTERM or SIGHUP. The
// returned counter holds that signal's number (0 if none arrived); stop
// releases the signal handler.
func cancelOnSignal(ctx context.Context, cancel context.CancelFunc) (*atomic.Int32, func()) {
	sigs := make(chan os.Signal, 1)
	notify := []os.Signal{syscall.SIGINT, syscall.SIGTERM}
	// Notify would override an inherited SIG_IGN, so `nohup tfmutate ...` would
	// die when the terminal closes: only handle SIGHUP when it is not ignored.
	if !signal.Ignored(syscall.SIGHUP) {
		notify = append(notify, syscall.SIGHUP)
	}
	signal.Notify(sigs, notify...)
	var received atomic.Int32
	go func() {
		// Only the first signal is acted on. A second one stays in the channel,
		// so a repeated Ctrl-C still waits for terraform's SIGINT grace period.
		select {
		case s := <-sigs:
			received.Store(int32(s.(syscall.Signal)))
			cancel()
		case <-ctx.Done():
		}
	}()
	return &received, func() { signal.Stop(sigs) }
}

// newService wires the adapters. The verdict cache is only opened when the
// run will use it, not for --list.
func newService(inv invocation, scratch string, warn func(error)) (app.Service, error) {
	cfg := inv.flags
	factory := &adapters.RunnerFactory{
		ScratchRoot: scratch, Isolate: cfg.Matrix, Timeout: inv.timeout, Terraform: adapters.Terraform{},
		// Not silenced by -q: a module whose detection is off must be visible.
		Warn: warn,
	}
	ops, err := operators.Resolve(inv.groups, inv.file.OperatorOverrides,
		operators.Options{TagPrefixes: inv.prefixes})
	if err != nil {
		return app.Service{}, err
	}
	service := app.Service{
		Operators:   ops,
		Runners:     factory,
		Changes:     adapters.GitChangeDetector{},
		Equivalents: adapters.EquivalentsFile{Path: inv.equivalents},
		Source:      adapters.ModuleDir{},
	}
	if !cfg.List {
		if cache := openCache(cfg, warn); cache != nil {
			service.Cache = &app.Cache{
				Verdicts:      cache,
				Fingerprinter: adapters.TreeFingerprint{},
				Versioner:     adapters.TerraformVersion{},
			}
		}
	}
	return service, nil
}

// stderrSink serialises what worker goroutines write to stderr.
type stderrSink struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *stderrSink) warn(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	outf(s.w, "tfmutate: warning: %v\n", err)
}

// progress prints each outcome; cancel stops the run if nobody reads stderr
// any more.
func (s *stderrSink) progress(cancel context.CancelFunc) func(domain.Outcome, int, int) {
	return func(o domain.Outcome, done, total int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		// Nobody is reading the progress any more (`| head`): stop the run.
		if _, err := fmt.Fprintln(s.w, progressLine(o, done, total)); err != nil {
			cancel()
		}
	}
}

// listMutants prints the mutants that a run would evaluate.
func listMutants(service app.Service, module string, opts app.Options,
	stdout, stderr io.Writer) int {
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

// runMutation runs the mutation test and prints the report; the exit status
// is 0 when every mutant was killed, 1 otherwise, 2 on error and 128+signal
// when interrupted.
func runMutation(ctx context.Context, service app.Service, inv invocation, opts app.Options,
	received *atomic.Int32, stdout, stderr io.Writer) int {
	result, err := service.Run(ctx, inv.module, opts)
	if err != nil {
		if sig := received.Load(); sig != 0 && errors.Is(err, context.Canceled) {
			outln(stderr, "\ntfmutate: interrupted: terraform processes terminated")
			return 128 + int(sig)
		}
		outf(stderr, "tfmutate: %v\n", err)
		return 2
	}
	outln(stdout, render(result, inv.flags.Matrix))
	mods := []report.Module{reportModule(inv.flags.Module, result)}
	ropts := report.Options{Version: version, Matrix: inv.flags.Matrix}
	if err := writeReports(inv.flags.Reports, mods, ropts, stdout); err != nil {
		outf(stderr, "tfmutate: report: %v\n", err)
		return 2
	}
	if result.Passed() {
		return 0
	}
	return 1
}

// openCache returns the verdict cache, or nil when it is disabled or no cache
// directory can be determined (then a warning is printed once).
func openCache(cfg config, warn func(error)) *adapters.DirCache {
	if cfg.NoCache {
		return nil
	}
	dir := cfg.CacheDir
	if dir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			warn(fmt.Errorf("verdict cache disabled: %w", err))
			return nil
		}
		dir = filepath.Join(base, "tfmutate")
	}
	return &adapters.DirCache{Dir: dir, Warn: warn}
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

// resolveTagPrefixes returns the tag prefixes of the tags group: the explicit
// "tag_prefixes" list of .tfmutate.hcl (an empty list means no prefix rule),
// else the prefixes detected from the module (auto is then true). Nothing is
// read when the tags group is not selected.
func resolveTagPrefixes(s settings, module string,
	groups []operators.Group) (prefixes []string, auto bool, err error) {
	if !slices.Contains(groups, operators.GroupTags) {
		return nil, false, nil
	}
	if s.file.TagPrefixes != nil {
		return *s.file.TagPrefixes, false, nil
	}
	prefixes, err = app.DetectTagPrefixes(adapters.ModuleDir{}, module)
	return prefixes, true, err
}
