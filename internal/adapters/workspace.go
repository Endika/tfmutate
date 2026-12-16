package adapters

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Endika/tfmutate/internal/domain"
)

const initTailLines = 20

// RunnerFactory creates one scratch workspace per worker under ScratchRoot.
// The first Create for a module builds ScratchRoot/template/<hash of path>/
// (the module and the local modules it calls, laid out as in the source tree;
// optional isolation, one terraform init in the module); every worker is then
// a linkTree of that template, so init runs once per module. Isolate runs
// every test in its own file so each mutant is checked against all tests
// (needed for the kill matrix), at the cost of speed. Timeout bounds each
// terraform test run and the validate of the template; zero means no limit.
// Use it through a pointer: it holds the per-module state.
type RunnerFactory struct {
	ScratchRoot string
	Isolate     bool
	Timeout     time.Duration
	Terraform   Terraform
	// Warn receives one warning per module whose unmutated template does not pass
	// terraform validate (INVALID detection is then off); nil is silent. It
	// may be called from any goroutine, once per module.
	Warn func(error)

	mu    sync.Mutex
	ready map[string]bool // abs module path -> template built
	// validates records, per module, whether the unmutated module passes
	// terraform validate; if it does not (for example a module that needs
	// provider aliases from its caller), validate says nothing about a mutant.
	validates map[string]bool
}

// Create links the module template into ScratchRoot/worker-N/, building the
// template first if this is the first call for the module.
func (f *RunnerFactory) Create(ctx context.Context, module string,
	worker int) (domain.TestRunner, error) {
	abs, err := filepath.Abs(module)
	if err != nil {
		return nil, err
	}
	plan, err := planLayout(abs)
	if err != nil {
		return nil, err
	}
	template, err := f.ensureTemplate(ctx, abs, plan)
	if err != nil {
		return nil, err
	}
	tree := filepath.Join(f.ScratchRoot, fmt.Sprintf("worker-%d", worker))
	if err := os.RemoveAll(tree); err != nil {
		return nil, err
	}
	if err := linkTree(template, tree); err != nil {
		return nil, fmt.Errorf("link %s: %w", module, err)
	}
	dir := filepath.Join(tree, plan.moduleRel)
	f.mu.Lock()
	validates := f.validates[abs]
	f.mu.Unlock()
	return &workspace{
		dir: dir, timeout: f.Timeout, terraform: f.Terraform, isolated: f.Isolate, validates: validates,
	}, nil
}

// Isolated reports whether every test runs in its own file.
func (f *RunnerFactory) Isolated() bool { return f.Isolate }

// ensureTemplate builds the template once per module; a failed build is not
// remembered, so a later call retries.
func (f *RunnerFactory) ensureTemplate(ctx context.Context, abs string,
	plan layout) (string, error) {
	// Keyed by the absolute path so same-named modules in different places
	// cannot share a template.
	sum := sha256.Sum256([]byte(abs))
	template := filepath.Join(f.ScratchRoot, "template", hex.EncodeToString(sum[:6]))
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ready[abs] {
		return template, nil
	}
	if err := f.copyTemplate(plan, template); err != nil {
		return "", err
	}
	moduleDir := filepath.Join(template, plan.moduleRel)
	if err := f.initTemplate(ctx, moduleDir); err != nil {
		return "", err
	}
	validates, err := f.templateValidates(ctx, moduleDir)
	if err != nil {
		return "", err
	}
	f.markReady(abs, validates)
	return template, nil
}

func (f *RunnerFactory) copyTemplate(plan layout, template string) error {
	if err := os.RemoveAll(template); err != nil {
		return err
	}
	for _, dir := range plan.copies {
		rel, err := filepath.Rel(plan.root, dir)
		if err != nil {
			return err
		}
		if err := copyTree(dir, filepath.Join(template, rel)); err != nil {
			return fmt.Errorf("copy %s: %w", dir, err)
		}
	}
	if f.Isolate {
		return IsolateRuns(filepath.Join(template, plan.moduleRel, "tests"))
	}
	return nil
}

func (f *RunnerFactory) initTemplate(ctx context.Context, template string) error {
	code, out, err := f.Terraform.Run(ctx, template, "init", "-backend=false", "-input=false")
	if err != nil {
		return fmt.Errorf("terraform init in %s: %w", template, err)
	}
	if code != 0 {
		return fmt.Errorf("terraform init in %s failed (exit %d):\n%s",
			template, code, tail(out, initTailLines))
	}
	return nil
}

// templateValidates runs one validate of the unmutated module, which tells
// whether a failing validate can ever mean "broken mutant" here.
func (f *RunnerFactory) templateValidates(ctx context.Context, template string) (bool, error) {
	vctx := ctx
	if f.Timeout > 0 {
		var cancel context.CancelFunc
		vctx, cancel = context.WithTimeout(ctx, f.Timeout)
		defer cancel()
	}
	code, _, err := f.Terraform.Run(vctx, template, "validate", "-json", "-no-color")
	if err != nil {
		return false, fmt.Errorf("terraform validate in %s: %w", template, err)
	}
	return code == 0, nil
}

// markReady records a built template; the caller holds f.mu.
func (f *RunnerFactory) markReady(abs string, validates bool) {
	if f.ready == nil {
		f.ready = map[string]bool{}
		f.validates = map[string]bool{}
	}
	f.ready[abs] = true
	f.validates[abs] = validates
	if !validates && f.Warn != nil {
		f.Warn(errors.New(filepath.Base(abs) + ": does not validate standalone; INVALID detection off"))
	}
}

func tail(out []byte, n int) string {
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	return strings.Join(lines[max(len(lines)-n, 0):], "\n")
}

// copyTree copies src to dst following symlinks and skipping every .terraform
// and .git.
func copyTree(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return copyFile(src, dst, info.Mode().Perm())
	}
	if err := os.MkdirAll(dst, info.Mode().Perm()|0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if skipDir(e.Name()) {
			continue
		}
		if err := copyTree(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// workspace is a scratch copy of a module where mutants run one at a time.
type workspace struct {
	dir       string
	timeout   time.Duration
	terraform Terraform
	// isolated workspaces (kill matrix) need every failure, so never fail fast.
	isolated bool
	// validates: the unmutated module passes terraform validate, so a failing
	// validate on a mutant means the mutant is broken.
	validates bool
}

// Run applies the replacement (nil is the baseline), runs the suite and always
// restores the original file. A mutant run in a non-isolated workspace stops at
// the first failing test; the baseline and isolated runs never do. A timeout
// is a result; a cancelled parent context or an infrastructure failure is an
// error.
func (w *workspace) Run(ctx context.Context,
	r *domain.Replacement) (res domain.TestRunResult, err error) {
	if r != nil {
		restore, aerr := w.apply(r)
		defer func() {
			if rerr := restore(); rerr != nil {
				err = errors.Join(err, rerr)
			}
		}()
		if aerr != nil {
			return res, aerr
		}
	}
	runCtx := ctx
	if w.timeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, w.timeout)
		defer cancel()
	}
	var stop func([]byte) bool
	if r != nil && !w.isolated {
		stop = isFailedTestRun
	}
	suite, err := w.exec(ctx, runCtx, stop, "test", "-json", "-no-color")
	if err != nil {
		return res, err
	}
	if suite.timedOut {
		return domain.TestRunResult{TimedOut: true}, nil
	}
	failing := ParseTestJSON(suite.out)
	if !suite.stopped && suite.code == 0 {
		return domain.TestRunResult{Passed: true, FailingTests: failing}, nil
	}
	killed := domain.TestRunResult{FailingTests: failing}
	if r == nil || !w.validates || hasAssertionFailure(suite.out) {
		return killed, nil
	}
	return w.classifyBroken(ctx, runCtx, killed)
}

// apply writes the replacement and returns the func that restores the
// original file; restore is never nil, and is a no-op if nothing was written.
func (w *workspace) apply(r *domain.Replacement) (restore func() error, err error) {
	restore = func() error { return nil }
	target := filepath.Join(w.dir, r.File)
	original, err := os.ReadFile(target)
	if err != nil {
		return restore, err
	}
	restore = func() error {
		if err := os.WriteFile(target, original, 0o644); err != nil {
			return fmt.Errorf("restore %s: %w", target, err)
		}
		return nil
	}
	return restore, os.WriteFile(target, []byte(r.Text), 0o644)
}

// suiteRun is the outcome of one terraform invocation; timedOut means the
// invocation hit the run timeout and has no other fields.
type suiteRun struct {
	code     int
	out      []byte
	stopped  bool
	timedOut bool
}

// exec runs terraform in the workspace and maps a timeout to timedOut, a
// cancelled parent context or an infrastructure failure to an error.
func (w *workspace) exec(ctx, runCtx context.Context, stop func([]byte) bool,
	args ...string) (suiteRun, error) {
	code, out, stopped, err := w.terraform.RunUntil(runCtx, w.dir, stop, args...)
	if stopped && errors.Is(err, context.DeadlineExceeded) {
		err = nil // the verdict (killed) was known before the timeout hit
	}
	switch {
	case ctx.Err() != nil:
		return suiteRun{}, ctx.Err()
	case errors.Is(err, context.DeadlineExceeded):
		return suiteRun{timedOut: true}, nil
	case err != nil:
		return suiteRun{}, err
	}
	return suiteRun{code: code, out: out, stopped: stopped}, nil
}

// classifyBroken handles a failing mutant run in which no run has status fail
// and so only has errors: terraform reports a broken configuration as a run
// with status error, so the mutant is either detected (an error a test
// provokes) or simply broken. The mutated file is still in place (restored by
// Run's defer), so ask validate, but only when the unmutated module validates.
// This costs one extra validate per such mutant. A baseline (r == nil) is
// never classified.
func (w *workspace) classifyBroken(ctx, runCtx context.Context,
	killed domain.TestRunResult) (domain.TestRunResult, error) {
	v, err := w.exec(ctx, runCtx, nil, "validate", "-json", "-no-color")
	switch {
	case err != nil:
		return domain.TestRunResult{}, err
	case v.timedOut:
		return domain.TestRunResult{TimedOut: true}, nil
	case v.code != 0:
		return domain.TestRunResult{Invalid: true}, nil
	}
	return killed, nil
}
