package adapters

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Endika/tfmutate/internal/domain"
)

const (
	// failing statuses of a test_run: a broken validation reports "error".
	statusFail  = "fail"
	statusError = "error"
)

// Terraform runs the terraform binary. Bin "" means "terraform" on PATH.
type Terraform struct {
	Bin string
	// killAfter overrides the SIGINT-to-SIGKILL grace period (tests only).
	killAfter time.Duration
}

// grace is long enough for terraform to destroy what an apply run created.
func (t Terraform) grace() time.Duration {
	if t.killAfter != 0 {
		return t.killAfter
	}
	return 2 * time.Minute
}

// Run runs terraform in dir in its own process group with stdout and stderr
// combined. A non-zero exit status is reported as code, not as an error. When
// ctx ends, the whole group (terraform and its provider plugins) gets SIGINT,
// as on a terminal Ctrl-C, and, after a grace period, SIGKILL; ctx.Err() is
// returned. SIGINT, not SIGTERM: plugins ignore it, so terraform can still
// clean up what it created. After every run the group is SIGKILLed so no
// plugin is left behind.
func (t Terraform) Run(ctx context.Context, dir string,
	args ...string) (code int, out []byte, err error) {
	code, out, _, err = t.RunUntil(ctx, dir, nil, args...)
	return code, out, err
}

// RunUntil is Run with an early exit: stop is called with every output line
// (without its newline) and, the first time it returns true, the group gets
// SIGINT (see Run) and, after the grace period, SIGKILL. The whole output seen
// so far is returned with stopped=true. A nil stop never stops the run.
func (t Terraform) RunUntil(ctx context.Context, dir string, stop func(line []byte) bool,
	args ...string) (code int, out []byte, stopped bool, err error) {
	bin := t.Bin
	if bin == "" {
		bin = "terraform"
	}
	grace := t.grace()
	// The write end is an *os.File we own, so exec starts no copying goroutine:
	// a plugin that inherited it cannot keep Wait blocked after terraform has
	// exited. EOF reaches the reader because the whole group is SIGKILLed after
	// Wait; a holder that escaped the group is handled by the bounded wait below.
	r, w, err := os.Pipe()
	if err != nil {
		return -1, nil, false, err
	}
	defer func() { _ = r.Close() }()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Stdout = w
	cmd.Stderr = w
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGINT) }
	cmd.WaitDelay = grace // then Go kills the leader with SIGKILL

	startErr := cmd.Start()
	_ = w.Close() // the child holds its own copy now
	if startErr != nil {
		return -1, nil, false, startErr
	}
	pgid := cmd.Process.Pid
	signalGroup := func(sig syscall.Signal) { _ = syscall.Kill(-pgid, sig) }

	var (
		buf       bytes.Buffer
		wasStop   atomic.Bool
		killTimer atomic.Pointer[time.Timer]
		readDone  = make(chan struct{})
	)
	go func() {
		defer close(readDone)
		br := bufio.NewReader(r)
		for {
			line, rerr := br.ReadBytes('\n')
			buf.Write(line)
			if stop != nil && !wasStop.Load() && len(line) > 0 &&
				stop(bytes.TrimSuffix(line, []byte("\n"))) {
				wasStop.Store(true)
				signalGroup(syscall.SIGINT)
				killTimer.Store(time.AfterFunc(grace, func() { signalGroup(syscall.SIGKILL) }))
			}
			if rerr != nil {
				return
			}
		}
	}()

	waitErr := cmd.Wait()
	// Whatever happened, no member of the group may outlive the run: plugins
	// can ignore SIGINT or outlive terraform. ESRCH (nobody left) is harmless.
	signalGroup(syscall.SIGKILL)
	select {
	case <-readDone: // EOF: every holder of the pipe is dead
	case <-time.After(grace):
		// A descendant left the group (setsid) and still holds the pipe: stop
		// waiting for EOF and keep what was read so far.
		_ = r.SetReadDeadline(time.Now())
		<-readDone
	}
	if tm := killTimer.Load(); tm != nil {
		tm.Stop()
	}
	code = cmd.ProcessState.ExitCode()
	out = buf.Bytes()
	stopped = wasStop.Load()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return code, out, stopped, ctxErr
	}
	return code, out, stopped, waitFailure(waitErr)
}

// waitFailure is the error of a failed Wait. A non-zero exit is not one, but
// Process.Wait itself can fail (e.g. ECHILD).
func waitFailure(waitErr error) error {
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		return nil
	}
	return waitErr
}

type jsonLine struct {
	Type    string `json:"type"`
	TestRun *struct {
		Path     string `json:"path"`
		Run      string `json:"run"`
		Progress string `json:"progress"`
		Status   string `json:"status"`
	} `json:"test_run"`
}

// failedRun returns the id ("<file stem>::<run>") and the status (fail or
// error) of a terraform test -json line that reports a completed run that did
// not succeed. Lines that are not JSON, other events and skipped or passed
// runs give false. Terraform reports a configuration error as status error.
func failedRun(line []byte) (id domain.TestID, status string, ok bool) {
	var l jsonLine
	if json.Unmarshal(line, &l) != nil || l.Type != "test_run" || l.TestRun == nil {
		return "", "", false
	}
	r := l.TestRun
	if r.Progress != "complete" || (r.Status != statusFail && r.Status != statusError) {
		return "", "", false
	}
	stem := strings.TrimSuffix(path.Base(r.Path), testSuffix)
	// Only the suffix IsolateRuns added: the file's own name may contain "__".
	stem = strings.TrimSuffix(stem, isolatedSeparator+r.Run)
	return domain.NewTestID(stem, r.Run), r.Status, true
}

// isFailedTestRun is the stop predicate of a fail-fast run.
func isFailedTestRun(line []byte) bool {
	_, _, failed := failedRun(line)
	return failed
}

// hasAssertionFailure reports whether some run in the output of terraform test
// -json has status fail, as opposed to error (a broken configuration).
func hasAssertionFailure(out []byte) bool {
	for _, line := range bytes.Split(out, []byte("\n")) {
		if _, status, ok := failedRun(line); ok && status == statusFail {
			return true
		}
	}
	return false
}

// ParseTestJSON returns the sorted, de-duplicated ids ("<file stem>::<run>") of
// the runs that failed in the output of terraform test -json. Lines that are
// not JSON are ignored; skipped runs are not failures.
func ParseTestJSON(out []byte) []domain.TestID {
	var failing []domain.TestID
	for _, line := range bytes.Split(out, []byte("\n")) {
		if id, _, ok := failedRun(line); ok {
			failing = append(failing, id)
		}
	}
	slices.Sort(failing)
	return slices.Compact(failing)
}
