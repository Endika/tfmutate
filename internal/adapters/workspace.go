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
// The first Create for a module builds ScratchRoot/template/<hash of path>/<module> (copy,
// optional isolation, one terraform init); every worker is then a linkTree of
// that template, so init runs once per module. Isolate runs every test in its
// own file so each mutant is checked against all tests (needed for the kill
// matrix), at the cost of speed. Timeout bounds each terraform test run and the
// validate of the template; zero
// means no limit. Use it through a pointer: it holds the per-module state.
type RunnerFactory struct {
	ScratchRoot string
	Isolate     bool
	Timeout     time.Duration
	Terraform   Terraform
	// Warn receives one line per module whose unmutated template does not pass
	// terraform validate (INVALID detection is then off); nil is silent. It
	// may be called from any goroutine, once per module.
	Warn func(line string)

	mu    sync.Mutex
	ready map[string]bool // abs module path -> template built
	// validates records, per module, whether the unmutated module passes
	// terraform validate; if it does not (for example a module that needs
	// provider aliases from its caller), validate says nothing about a mutant.
	validates map[string]bool
}

// Create links the module template into ScratchRoot/worker-N/<module>,
// building the template first if this is the first call for the module.
func (f *RunnerFactory) Create(ctx context.Context, module string,
	worker int) (domain.TestRunner, error) {
	abs, err := filepath.Abs(module)
	if err != nil {
		return nil, err
	}
	template, err := f.ensureTemplate(ctx, abs)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(f.ScratchRoot, fmt.Sprintf("worker-%d", worker), filepath.Base(abs))
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	if err := linkTree(template, dir); err != nil {
		return nil, fmt.Errorf("link %s: %w", module, err)
	}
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
func (f *RunnerFactory) ensureTemplate(ctx context.Context, abs string) (string, error) {
	// Keyed by the absolute path so same-named modules in different places
	// cannot share a template.
	sum := sha256.Sum256([]byte(abs))
	template := filepath.Join(f.ScratchRoot, "template", hex.EncodeToString(sum[:6]),
		filepath.Base(abs))
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ready[abs] {
		return template, nil
	}
	if err := os.RemoveAll(template); err != nil {
		return "", err
	}
	if err := copyTree(abs, template); err != nil {
		return "", fmt.Errorf("copy %s: %w", abs, err)
	}
	if f.Isolate {
		if err := IsolateRuns(filepath.Join(template, "tests")); err != nil {
			return "", err
		}
	}
	code, out, err := f.Terraform.Run(ctx, template, "init", "-backend=false", "-input=false")
	if err != nil {
		return "", fmt.Errorf("terraform init in %s: %w", template, err)
	}
	if code != 0 {
		return "", fmt.Errorf("terraform init in %s failed (exit %d):\n%s",
			template, code, tail(out, initTailLines))
	}
	// One validate of the unmutated module tells whether a failing validate
	// can ever mean "broken mutant" here.
	vctx := ctx
	if f.Timeout > 0 {
		var cancel context.CancelFunc
		vctx, cancel = context.WithTimeout(ctx, f.Timeout)
		defer cancel()
	}
	vcode, _, err := f.Terraform.Run(vctx, template, "validate", "-json", "-no-color")
	if err != nil {
		return "", fmt.Errorf("terraform validate in %s: %w", template, err)
	}
	if f.ready == nil {
		f.ready = map[string]bool{}
		f.validates = map[string]bool{}
	}
	f.ready[abs] = true
	f.validates[abs] = vcode == 0
	if vcode != 0 && f.Warn != nil {
		f.Warn(filepath.Base(abs) + ": does not validate standalone; INVALID detection off")
	}
	return template, nil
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
		target := filepath.Join(w.dir, r.File)
		original, rerr := os.ReadFile(target)
		if rerr != nil {
			return res, rerr
		}
		defer func() {
			if rerr := os.WriteFile(target, original, 0o644); rerr != nil {
				err = errors.Join(err, fmt.Errorf("restore %s: %w", target, rerr))
			}
		}()
		if werr := os.WriteFile(target, []byte(r.Text), 0o644); werr != nil {
			return res, werr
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
	code, out, stopped, rerr := w.terraform.RunUntil(runCtx, w.dir, stop, "test", "-json", "-no-color")
	if stopped && errors.Is(rerr, context.DeadlineExceeded) {
		rerr = nil // the verdict (killed) was known before the timeout hit
	}
	switch {
	case ctx.Err() != nil:
		return res, ctx.Err()
	case errors.Is(rerr, context.DeadlineExceeded):
		return domain.TestRunResult{TimedOut: true}, nil
	case rerr != nil:
		return res, rerr
	}
	failing := ParseTestJSON(out)
	if !stopped && code == 0 {
		return domain.TestRunResult{Passed: true, FailingTests: failing}, nil
	}
	killed := domain.TestRunResult{FailingTests: failing}
	// A failing mutant run in which no run has status fail only has errors:
	// terraform reports a broken configuration as a run with status error, so
	// the mutant is either detected (an error a test provokes) or simply
	// broken. The mutated file is still in place (restored by the defer), so
	// ask validate, but only when the unmutated module validates. This costs
	// one extra validate per such mutant. A baseline (r == nil) is never
	// classified.
	if r == nil || !w.validates || hasAssertionFailure(out) {
		return killed, nil
	}
	vcode, _, _, verr := w.terraform.RunUntil(runCtx, w.dir, nil, "validate", "-json", "-no-color")
	switch {
	case ctx.Err() != nil:
		return res, ctx.Err()
	case errors.Is(verr, context.DeadlineExceeded):
		return domain.TestRunResult{TimedOut: true}, nil
	case verr != nil:
		return res, verr
	}
	if vcode != 0 {
		return domain.TestRunResult{Invalid: true}, nil
	}
	return killed, nil
}
