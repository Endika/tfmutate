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
	ListTests   func(module string) ([]string, error)

	// Cache ports; a nil VerdictCache disables the cache.
	VerdictCache        domain.VerdictCache
	ModuleFingerprinter domain.ModuleFingerprinter
	ToolVersioner       domain.ToolVersioner
}

// Options tunes a run. Jobs below 1 means one worker.
type Options struct {
	Since string
	Files []string // module-relative .tf names; empty means every file
	Jobs  int
	// Matrix is part of the cache key. It must match the runner factory's
	// isolation setting: the cache cannot tell them apart.
	Matrix     bool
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
	keys, pending, err := s.lookup(ctx, module, mutants, opts, outcomes, progress)
	if err != nil {
		return domain.Report{}, err
	}
	if len(pending) == 0 {
		report.Outcomes = outcomes
		return report, nil
	}
	// Created in sequence: the first Create builds the module template (one
	// terraform init); the rest only link it.
	workers := max(1, min(opts.Jobs, len(pending)))
	runners := make([]domain.TestRunner, workers)
	for n := range runners {
		if runners[n], err = s.Runners.Create(ctx, module, n); err != nil {
			if cerr := ctx.Err(); cerr != nil {
				return domain.Report{}, cerr
			}
			return domain.Report{}, fmt.Errorf("%s: %w", name, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return domain.Report{}, err
	}
	base, err := runners[0].Run(ctx, nil)
	// A cancelled run may report a failed baseline; the cancellation wins.
	if cerr := ctx.Err(); cerr != nil {
		return domain.Report{}, cerr
	}
	if err != nil {
		return domain.Report{}, fmt.Errorf("%s: baseline: %w", name, err)
	}
	switch {
	case base.TimedOut:
		return domain.Report{}, fmt.Errorf("%s: %w", name, ErrBaselineTimedOut)
	case !base.Passed:
		return domain.Report{}, fmt.Errorf("%s: %w", name, ErrBaselineFailed)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg       sync.WaitGroup
		warnOnce sync.Once
		errOnce  sync.Once
		firstErr error
	)
	// One lane per worker: each workspace evaluates its mutants sequentially.
	for n, runner := range runners {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := n; k < len(pending); k += workers {
				i := pending[k]
				if runCtx.Err() != nil {
					return
				}
				res, err := runner.Run(runCtx,
					&domain.Replacement{File: mutants[i].File, Text: mutants[i].MutatedText})
				if err != nil {
					errOnce.Do(func() { firstErr = fmt.Errorf("%s: %s: %w", name, mutants[i].Location(), err) })
					cancel()
					return
				}
				outcomes[i] = domain.OutcomeFrom(mutants[i], res)
				// A timeout says more about the machine than about the mutant.
				if keys != nil && !outcomes[i].TimedOut {
					o := outcomes[i]
					v := domain.Verdict{Killed: o.Killed, Invalid: o.Invalid, KilledBy: o.KilledBy}
					if err := s.VerdictCache.Put(keys[i], v); err != nil && opts.OnWarning != nil {
						warnOnce.Do(func() {
							opts.OnWarning(fmt.Errorf("cache: %s: %w", mutants[i].Location(), err))
						})
					}
				}
				if runCtx.Err() == nil {
					progress.report(outcomes[i])
				}
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return domain.Report{}, err
	}
	if firstErr != nil {
		return domain.Report{}, firstErr
	}
	report.Outcomes = outcomes
	return report, nil
}

// lookup fills outcomes (and reports progress) for the mutants whose verdict
// is cached and returns the indexes of the rest, plus the cache key of every
// mutant (nil when the cache is disabled).
func (s Service) lookup(ctx context.Context, module string, mutants []domain.Mutant, opts Options,
	outcomes []domain.Outcome, p *progress) (keys []string, pending []int, err error) {
	if s.VerdictCache == nil {
		pending = make([]int, len(mutants))
		for i := range pending {
			pending[i] = i
		}
		return nil, pending, nil
	}
	fingerprint, err := s.ModuleFingerprinter.Fingerprint(module)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: fingerprint: %w", filepath.Base(module), err)
	}
	version, err := s.ToolVersioner.Version(ctx)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, nil, cerr
		}
		return nil, nil, fmt.Errorf("%s: terraform version: %w", filepath.Base(module), err)
	}
	// The module is read now and copied by Create later: an edit in between
	// would be stored under the old key. The window is a few milliseconds.
	cc := domain.CacheContext{
		ModuleFingerprint: fingerprint, ToolVersion: version, Matrix: opts.Matrix,
	}
	keys = make([]string, len(mutants))
	for i, m := range mutants {
		keys[i] = domain.CacheKey(cc, m)
		v, ok := s.VerdictCache.Get(keys[i])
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
