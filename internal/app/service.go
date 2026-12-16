// Package app orchestrates one mutation run over a module.
package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"

	"github.com/Endika/tfmutate/internal/domain"
	"github.com/Endika/tfmutate/internal/operators"
)

// ErrBaselineFailed means the unmutated suite fails, so mutation results would
// be meaningless.
var ErrBaselineFailed = errors.New("the suite fails without mutations")

// ErrBaselineTimedOut means the unmutated suite timed out.
var ErrBaselineTimedOut = errors.New("the suite timed out without mutations")

// ErrUnknownFile means a requested file is not a top-level .tf file of the module.
var ErrUnknownFile = errors.New("unknown file")

// Service runs mutation testing over a module through its ports.
type Service struct {
	Operators   []domain.Operator
	Runners     domain.RunnerFactory
	Changes     domain.ChangeDetector
	Equivalents domain.EquivalentsRepository
	ReadFiles   func(module string) (map[string][]byte, error)
	ReadTests   func(module string) (map[string][]byte, error)
	ListTests   func(module string) ([]string, error)

	// Cache is nil when the verdict cache is disabled.
	Cache *Cache
}

// Cache groups the ports that make a verdict reusable across runs.
type Cache struct {
	Verdicts      domain.VerdictCache
	Fingerprinter domain.ModuleFingerprinter
	Versioner     domain.ToolVersioner
}

// Options tunes a run. Jobs below 1 means one worker.
type Options struct {
	Since      string
	Files      []string // module-relative .tf names; empty means every file
	Jobs       int
	OnProgress func(o domain.Outcome, done, total int)
	// OnWarning receives non-fatal problems: the first verdict that could not be
	// cached (later failures of the same run are not repeated). It may be called
	// from several goroutines.
	OnWarning func(err error)
}

// Select returns the mutants to run: all of them, or only those on lines
// changed since the reference, then only those in opts.Files when given.
func (s Service) Select(module string, opts Options) ([]domain.Mutant, error) {
	files, err := s.ReadFiles(module)
	if err != nil {
		return nil, err
	}
	for _, name := range opts.Files {
		if _, ok := files[name]; !ok {
			return nil, fmt.Errorf("%s: %w: %s (not a top-level .tf file of the module)",
				filepath.Base(module), ErrUnknownFile, name)
		}
	}
	mutants, err := operators.GenerateMutants(files, s.Operators)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(module), err)
	}
	if opts.Since != "" {
		lines, all, err := s.Changes.ChangedLines(module, opts.Since)
		if err != nil {
			return nil, err
		}
		if !all {
			var changed []domain.Mutant
			for _, m := range mutants {
				if lines[m.File][m.Line] {
					changed = append(changed, m)
				}
			}
			mutants = changed
		}
	}
	if len(opts.Files) == 0 {
		return mutants, nil
	}
	var out []domain.Mutant
	for _, m := range mutants {
		if slices.Contains(opts.Files, m.File) {
			out = append(out, m)
		}
	}
	return out, nil
}

// Run mutation-tests the module.
func (s Service) Run(ctx context.Context, module string, opts Options) (domain.Report, error) {
	mutants, err := s.Select(module, opts)
	if err != nil {
		return domain.Report{}, err
	}
	equivalents, err := s.Equivalents.Load()
	if err != nil {
		return domain.Report{}, err
	}
	tests, err := s.ListTests(module)
	if err != nil {
		return domain.Report{}, err
	}
	name := filepath.Base(module)
	report := domain.Report{Module: name, Equivalents: equivalents, Tests: tests, Scope: opts.Since}
	if len(mutants) == 0 {
		return report, nil
	}

	if err := ctx.Err(); err != nil {
		return domain.Report{}, err
	}
	outcomes := make([]domain.Outcome, len(mutants))
	progress := &progress{total: len(mutants), callback: opts.OnProgress}
	keys, pending, err := s.lookup(ctx, module, mutants, outcomes, progress)
	if err != nil {
		return domain.Report{}, err
	}
	if len(pending) == 0 {
		report.Outcomes = outcomes
		return report, nil
	}
	workers := max(1, min(opts.Jobs, len(pending)))
	runners, err := s.createRunners(ctx, module, name, workers)
	if err != nil {
		return domain.Report{}, err
	}
	if err := runBaseline(ctx, runners[0], name); err != nil {
		return domain.Report{}, err
	}
	b := batch{
		name: name, mutants: mutants, pending: pending, keys: keys,
		outcomes: outcomes, progress: progress, opts: opts,
	}
	if err := s.runPending(ctx, b, runners); err != nil {
		return domain.Report{}, err
	}
	report.Outcomes = outcomes
	return report, nil
}

// createRunners creates n runners in sequence: the first Create builds the
// module template (one terraform init); the rest only link it.
func (s Service) createRunners(ctx context.Context, module, name string,
	n int) ([]domain.TestRunner, error) {
	runners := make([]domain.TestRunner, n)
	for w := range runners {
		var err error
		if runners[w], err = s.Runners.Create(ctx, module, w); err != nil {
			if cerr := ctx.Err(); cerr != nil {
				return nil, cerr
			}
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	return runners, ctx.Err()
}

// runBaseline checks that the unmutated suite passes.
func runBaseline(ctx context.Context, runner domain.TestRunner, name string) error {
	base, err := runner.Run(ctx, nil)
	// A cancelled run may report a failed baseline; the cancellation wins.
	if cerr := ctx.Err(); cerr != nil {
		return cerr
	}
	if err != nil {
		return fmt.Errorf("%s: baseline: %w", name, err)
	}
	switch {
	case base.TimedOut:
		return fmt.Errorf("%s: %w", name, ErrBaselineTimedOut)
	case !base.Passed:
		return fmt.Errorf("%s: %w", name, ErrBaselineFailed)
	}
	return nil
}

// batch is the work left after the cache lookup: the mutants at the pending
// indexes are evaluated and their outcomes stored in outcomes.
type batch struct {
	name     string
	mutants  []domain.Mutant
	pending  []int
	keys     []string // nil when the cache is disabled
	outcomes []domain.Outcome
	progress *progress
	opts     Options
}

// runPending evaluates the pending mutants, one lane per runner.
func (s Service) runPending(ctx context.Context, b batch, runners []domain.TestRunner) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg       sync.WaitGroup
		warnOnce sync.Once
		errOnce  sync.Once
		firstErr error
	)
	workers := len(runners)
	// One lane per worker: each workspace evaluates its mutants sequentially.
	for n, runner := range runners {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := n; k < len(b.pending); k += workers {
				i := b.pending[k]
				if runCtx.Err() != nil {
					return
				}
				res, err := runner.Run(runCtx,
					&domain.Replacement{File: b.mutants[i].File, Text: b.mutants[i].MutatedText})
				if err != nil {
					errOnce.Do(func() {
						firstErr = fmt.Errorf("%s: %s: %w", b.name, b.mutants[i].Location(), err)
					})
					cancel()
					return
				}
				b.outcomes[i] = domain.OutcomeFrom(b.mutants[i], res)
				if err := s.remember(b, i); err != nil && b.opts.OnWarning != nil {
					warnOnce.Do(func() { b.opts.OnWarning(err) })
				}
				if runCtx.Err() == nil {
					b.progress.report(b.outcomes[i])
				}
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	return firstErr
}

// remember stores the verdict of mutant i unless the cache is disabled.
func (s Service) remember(b batch, i int) error {
	o := b.outcomes[i]
	// A timeout says more about the machine than about the mutant.
	if b.keys == nil || o.TimedOut {
		return nil
	}
	v := domain.Verdict{Killed: o.Killed, Invalid: o.Invalid, KilledBy: o.KilledBy}
	if err := s.Cache.Verdicts.Put(b.keys[i], v); err != nil {
		return fmt.Errorf("cache: %s: %w", o.Mutant.Location(), err)
	}
	return nil
}

// lookup fills outcomes (and reports progress) for the mutants whose verdict
// is cached and returns the indexes of the rest, plus the cache key of every
// mutant (nil when the cache is disabled).
func (s Service) lookup(ctx context.Context, module string, mutants []domain.Mutant,
	outcomes []domain.Outcome, p *progress) (keys []string, pending []int, err error) {
	if s.Cache == nil {
		pending = make([]int, len(mutants))
		for i := range pending {
			pending[i] = i
		}
		return nil, pending, nil
	}
	fingerprint, err := s.Cache.Fingerprinter.Fingerprint(module)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: fingerprint: %w", filepath.Base(module), err)
	}
	version, err := s.Cache.Versioner.Version(ctx)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, nil, cerr
		}
		return nil, nil, fmt.Errorf("%s: terraform version: %w", filepath.Base(module), err)
	}
	// The module is read now and copied by Create later: an edit in between
	// would be stored under the old key. The window is a few milliseconds.
	cc := domain.CacheContext{
		ModuleFingerprint: fingerprint, ToolVersion: version, Matrix: s.Runners.Isolated(),
	}
	keys = make([]string, len(mutants))
	for i, m := range mutants {
		keys[i] = domain.CacheKey(cc, m)
		v, ok := s.Cache.Verdicts.Get(keys[i])
		if !ok {
			pending = append(pending, i)
			continue
		}
		outcomes[i] = domain.Outcome{
			Mutant: m, Killed: v.Killed, Invalid: v.Invalid, KilledBy: v.KilledBy, Cached: true,
		}
		if ctx.Err() == nil {
			p.report(outcomes[i])
		}
	}
	return keys, pending, ctx.Err()
}

// progress is a thread-safe counter forwarding each outcome to a callback.
type progress struct {
	mu       sync.Mutex
	done     int
	total    int
	callback func(domain.Outcome, int, int)
}

func (p *progress) report(o domain.Outcome) {
	if p.callback == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done++
	p.callback(o, p.done, p.total)
}
