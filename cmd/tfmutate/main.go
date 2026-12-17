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
	target
	groups      []operators.Group
	prefixes    []string
	equivalents string
	timeout     time.Duration
}

// target is one module to run: dir is absolute, arg is how the user named it.
type target struct{ arg, dir string }

func run(argv []string, stdout, stderr io.Writer) int {
	cfg, err := parseArgs(argv)
	if errors.Is(err, flag.ErrHelp) {
		out(stdout, usageText())
		return 0
	}
	if err != nil {
		return usageError(stderr, err)
	}
	if cfg.Version {
		outln(stdout, "tfmutate "+version)
		return 0
	}
	targets, err := expandTargets(cfg)
	if err != nil {
		outf(stderr, "tfmutate: %v\n", err)
		return 2
	}
	if err := checkSingleModuleFlags(cfg, len(targets)); err != nil {
		return usageError(stderr, err)
	}
	if cfg.ListOperators {
		return listOperators(cfg, targets[0], stdout, stderr)
	}
	return runModules(cfg, targets, stdout, stderr)
}

func usageError(stderr io.Writer, err error) int {
	outf(stderr, "tfmutate: %v\nrun 'tfmutate --help' for usage\n", err)
	return 2
}

// expandTargets turns the arguments into the modules to run: each directory
// once, in order of first appearance. With --recursive an argument is a root
// searched for modules.
func expandTargets(cfg config) ([]target, error) {
	var targets []target
	seen := map[string]bool{}
	add := func(arg, dir string) {
		if !seen[dir] {
			seen[dir] = true
			targets = append(targets, target{arg, dir})
		}
	}
	for _, arg := range cfg.Modules {
		dir, err := filepath.Abs(arg)
		if err != nil {
			return nil, err
		}
		if !cfg.Recursive {
			add(arg, dir)
			continue
		}
		found, err := adapters.FindModules(dir)
		if err != nil {
			return nil, err
		}
		if len(found) == 0 {
			return nil, fmt.Errorf("%s: no module with tests/*.tftest.hcl found", arg)
		}
		for _, m := range found {
			add(m, m)
		}
	}
	return targets, nil
}

// checkSingleModuleFlags rejects the flags that only make sense for one module.
func checkSingleModuleFlags(cfg config, modules int) error {
	switch {
	case modules > 1 && cfg.Files != nil:
		return errors.New("--files names files of one module: it cannot be used with several modules")
	case modules > 1 && cfg.ListOperators:
		return errors.New("--list-operators needs exactly one module")
	}
	return nil
}

// loadModule checks the module directory and loads its settings and groups.
// The config file in use is announced once, however many modules share it.
func loadModule(cfg config, t target, announced map[string]bool, stderr io.Writer) (
	settings, []operators.Group, error) {
	if info, err := os.Stat(t.dir); err != nil || !info.IsDir() {
		return settings{}, nil, fmt.Errorf("%s: not a directory", t.arg)
	}
	set, err := loadSettings(cfg, t.dir)
	if err != nil {
		return settings{}, nil, err
	}
	if set.filePath != "" && !cfg.Quiet && !announced[set.filePath] {
		announced[set.filePath] = true
		outf(stderr, "tfmutate: using config %s\n", set.filePath)
	}
	groups, err := set.groups()
	return set, groups, err
}

func listOperators(cfg config, t target, stdout, stderr io.Writer) int {
	set, groups, err := loadModule(cfg, t, map[string]bool{}, stderr)
	if err != nil {
		outf(stderr, "tfmutate: %v\n", err)
		return 2
	}
	writeOperatorList(stdout, groups, set.file.OperatorOverrides)
	return 0
}

// resolveInvocation resolves one module against its .tfmutate.hcl.
func resolveInvocation(cfg config, t target, announced map[string]bool, stderr io.Writer) (
	invocation, error) {
	set, groups, err := loadModule(cfg, t, announced, stderr)
	if err != nil {
		return invocation{}, err
	}
	prefixes, auto, err := resolveTagPrefixes(set, t.dir, groups)
	if err != nil {
		return invocation{}, err
	}
	if auto && len(prefixes) > 0 && !cfg.Quiet {
		outf(stderr, "tfmutate: tag prefixes: %s (auto)\n", strings.Join(prefixes, ", "))
	}
	equivalents, err := resolveEquivalents(set.equivalentsPath())
	if err != nil {
		return invocation{}, err
	}
	if !cfg.List {
		if info, err := os.Stat(filepath.Join(t.dir, "tests")); err != nil || !info.IsDir() {
			return invocation{}, fmt.Errorf("%s: no tests/ directory", filepath.Base(t.dir))
		}
	}
	return invocation{set, t, groups, prefixes, equivalents, set.timeout()}, nil
}

// session is the state shared by the modules of one invocation.
type session struct {
	cfg            config
	multi          bool
	ctx            context.Context
	cancel         context.CancelFunc
	received       *atomic.Int32
	scratch        string
	sink           *stderrSink
	stdout, stderr io.Writer
	announced      map[string]bool
	completed      []report.Module
	printed        bool
	survived       bool
}

// interrupted is the error of a module cut short by a signal.
type interrupted struct{ signal int }

func (e interrupted) Error() string { return "interrupted" }

// runModules runs every target in order. A module that fails does not stop
// the others; a signal does. The exit status is 128+signal when interrupted,
// else 2 if any module or report failed, 1 if any mutant survived, else 0.
func runModules(cfg config, targets []target, stdout, stderr io.Writer) int {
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

	s := &session{
		cfg: cfg, multi: len(targets) > 1, ctx: ctx, cancel: cancel, received: received,
		scratch: scratch, sink: &stderrSink{w: stderr}, stdout: stdout, stderr: stderr,
		announced: map[string]bool{},
	}
	failed := false
	for _, t := range targets {
		err := s.runTarget(t)
		var stop interrupted
		if errors.As(err, &stop) {
			outln(stderr, "\ntfmutate: interrupted: terraform processes terminated")
			return 128 + stop.signal
		}
		if err != nil {
			outf(stderr, "tfmutate: %v\n", err)
			failed = true
		}
	}
	if len(s.completed) > 0 {
		ropts := report.Options{Version: version, Matrix: cfg.Matrix}
		if err := writeReports(cfg.Reports, s.completed, ropts, stdout); err != nil {
			outf(stderr, "tfmutate: report: %v\n", err)
			failed = true
		}
	}
	switch {
	case failed:
		return 2
	case s.survived:
		return 1
	}
	return 0
}

// runTarget resolves one module and lists or mutates it.
func (s *session) runTarget(t target) error {
	inv, err := resolveInvocation(s.cfg, t, s.announced, s.stderr)
	if err != nil {
		return err
	}
	service, err := newService(inv, s.scratch, s.sink.warn)
	if err != nil {
		return err
	}
	opts := app.Options{
		Since: s.cfg.Since, Files: s.cfg.Files, Jobs: s.cfg.Jobs, OnWarning: s.sink.warn,
	}
	if s.cfg.List {
		return listMutants(service, inv, opts, s.stdout)
	}
	if !s.cfg.Quiet {
		opts.OnProgress = s.sink.progress(s.cancel)
	}
	return s.mutate(service, inv, opts)
}

// mutate runs the mutation test of one module and prints its text report.
func (s *session) mutate(service app.Service, inv invocation, opts app.Options) error {
	result, err := service.Run(s.ctx, inv.dir, opts)
	if err != nil {
		if sig := s.received.Load(); sig != 0 && errors.Is(err, context.Canceled) {
			return interrupted{int(sig)}
		}
		return err
	}
	mod := reportModule(inv.arg, result)
	mod.FailUnder = inv.failUnder()
	name := result.Module
	if s.multi {
		name = mod.Dir
	}
	if s.printed {
		outln(s.stdout)
	}
	s.printed = true
	outln(s.stdout, renderAs(result, name, s.cfg.Matrix, mod.FailUnder))
	s.completed = append(s.completed, mod)
	s.survived = s.survived || !mod.Report.PassesWith(mod.FailUnder)
	return nil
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
func listMutants(service app.Service, inv invocation, opts app.Options, stdout io.Writer) error {
	mutants, err := service.Select(inv.dir, opts)
	if err != nil {
		return err
	}
	return writeMutants(stdout, reportModule(inv.arg, domain.Report{}).Dir, mutants)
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
