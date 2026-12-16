package adapters

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Endika/tfmutate/internal/domain"
)

// fakeTerraform writes a #!/bin/sh script and returns its path.
func fakeTerraform(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "terraform")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTerraformRunCombinesOutputAndReturnsExitCode(t *testing.T) {
	bin := fakeTerraform(t, `echo "out $1 $2"; echo "err" >&2; pwd; exit 3`)
	dir := t.TempDir()
	code, out, err := Terraform{Bin: bin}.Run(context.Background(), dir, "a", "b")
	if err != nil || code != 3 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	resolved, _ := filepath.EvalSymlinks(dir)
	if s := string(out); !strings.Contains(s, "out a b") || !strings.Contains(s, "err") || !strings.Contains(s, resolved) {
		t.Fatalf("out=%q", s)
	}
}

func TestTerraformRunFailsWhenBinaryMissing(t *testing.T) {
	code, _, err := Terraform{Bin: "/nonexistent/terraform"}.Run(context.Background(), t.TempDir(), "x")
	if err == nil || code != -1 {
		t.Fatal("expected an error")
	}
}

func TestTerraformDefaultsToTerraformOnPath(t *testing.T) {
	dir := filepath.Dir(fakeTerraform(t, `echo found-on-path`))
	t.Setenv("PATH", dir)
	_, out, err := Terraform{}.Run(context.Background(), t.TempDir())
	if err != nil || !strings.Contains(string(out), "found-on-path") {
		t.Fatalf("%q %v", out, err)
	}
}

func TestRunTerraformKillsProcessGroupOnCancel(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	bin := fakeTerraform(t, `sleep 300 &
echo $! > `+pidFile+`
wait`)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, err := Terraform{Bin: bin}.Run(ctx, t.TempDir())
		done <- err
	}()

	var pid int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(pidFile); err == nil && strings.TrimSpace(string(b)) != "" {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("child pid never written")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err=%v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("child %d still alive", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitGone polls until pid no longer exists.
func waitGone(t *testing.T, pid int, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("process %d still alive after %v", pid, within)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func TestTerraformRunKillsLeftoverChildOnNonZeroExit(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	bin := fakeTerraform(t, `sleep 30 &
echo $! > `+pidFile+`
exit 1`)
	start := time.Now()
	code, _, err := Terraform{Bin: bin}.Run(context.Background(), t.TempDir())
	if err != nil || code != 1 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("stalled %v", d)
	}
	waitGone(t, readPID(t, pidFile), 3*time.Second)
}

func TestTerraformRunKillsPluginsHoldingPipesAfterExit(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	bin := fakeTerraform(t, `sleep 30 &
echo $! > `+pidFile+`
echo done
exit 0`)
	code, out, err := Terraform{Bin: bin, killAfter: 200 * time.Millisecond}.Run(context.Background(), t.TempDir())
	if err != nil || code != 0 || !strings.Contains(string(out), "done") {
		t.Fatalf("code=%d err=%v out=%q", code, err, out)
	}
	waitGone(t, readPID(t, pidFile), 3*time.Second)
}

func TestTerraformRunEscalationKillsIntIgnoringPlugins(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	// The plugin ignores SIGINT and has its own stdio; terraform dies on it.
	bin := fakeTerraform(t, `sh -c 'trap "" INT; exec sleep 30' </dev/null >/dev/null 2>&1 &
echo $! > `+pidFile+`
wait`)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, _, err := Terraform{Bin: bin, killAfter: 300 * time.Millisecond}.Run(ctx, t.TempDir())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v", err)
	}
	waitGone(t, readPID(t, pidFile), 3*time.Second)
}

func TestTerraformRunSIGKILLsIntIgnoringLeader(t *testing.T) {
	bin := fakeTerraform(t, `trap '' INT
for i in $(seq 1 100); do sleep 0.1; done`)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err := Terraform{Bin: bin, killAfter: 300 * time.Millisecond}.Run(ctx, t.TempDir())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestTerraformRunDefaultGraceLetsIntHandlerFinish(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "mark")
	bin := fakeTerraform(t, `trap 'sleep 0.5; echo ok > `+mark+`; exit 0' INT
sleep 30 &
wait`)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, _, _ = Terraform{Bin: bin}.Run(ctx, t.TempDir())
	if _, err := os.Stat(mark); err != nil {
		t.Fatalf("INT handler was cut short: %v", err)
	}
}

func TestTerraformRunSendsSIGINTToTheLeaderAndThePluginOnCancel(t *testing.T) {
	dir := t.TempDir()
	plugin, leader, ready := filepath.Join(dir, "plugin"), filepath.Join(dir, "leader"), filepath.Join(dir, "ready")
	bin := fakeTerraform(t, pyPlugin(plugin, ready)+`
trap 'echo ok > `+leader+`; sleep 1; exit 0' INT
trap 'echo term > `+leader+`; exit 0' TERM
while [ ! -e `+ready+` ]; do sleep 0.05; done
sleep 30 &
wait`)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		waitFile(t, ready, 5*time.Second)
		cancel()
	}()
	_, _, err := Terraform{Bin: bin, killAfter: 3 * time.Second}.Run(ctx, t.TempDir())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
	if b, _ := os.ReadFile(leader); strings.TrimSpace(string(b)) != "ok" {
		t.Fatalf("leader did not get SIGINT: %q", b)
	}
	waitFile(t, plugin, 3*time.Second)
}

// pyPlugin returns a shell command line that runs a fake provider plugin: a
// python child that handles SIGINT by writing mark, and writes ready once its
// handler is installed. Python is needed because a background job of a
// non-interactive sh has SIGINT ignored and a trap cannot undo that.
func pyPlugin(mark, ready string) string {
	return `python3 -c 'import signal, sys, time
def handler(*_):
    open(sys.argv[1], "w").write("ok")
    sys.exit(0)
signal.signal(signal.SIGINT, handler)
open(sys.argv[2], "w").write("ok")
time.sleep(30)' ` + mark + " " + ready + " </dev/null >/dev/null 2>&1 &"
}

// waitFile polls until path exists.
func waitFile(t *testing.T, path string, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s never appeared", path)
}

func TestTerraformGrace(t *testing.T) {
	if got := (Terraform{}).grace(); got != 2*time.Minute {
		t.Fatalf("default grace %v", got)
	}
	if got := (Terraform{killAfter: 250 * time.Millisecond}).grace(); got != 250*time.Millisecond {
		t.Fatalf("override grace %v", got)
	}
}

const (
	failLine = `echo '{"type":"test_run","test_run":{"path":"tests/a.tftest.hcl","run":"one","progress":"complete","status":"fail"}}'`
	passLine = `echo '{"type":"test_run","test_run":{"path":"tests/a.tftest.hcl","run":"one","progress":"complete","status":"pass"}}'`
)

// waitGroupGone polls until no process of the group pgid exists.
func waitGroupGone(t *testing.T, pgid int, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		if err := syscall.Kill(-pgid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			t.Fatalf("process group %d still alive after %v", pgid, within)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestRunUntilStopsAtFirstMatchAndKillsTheWholeGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "leader.pid")
	// The leader ignores INT and so does a plugin child holding the output.
	bin := fakeTerraform(t, `echo $$ > `+pidFile+`
trap '' INT
sh -c 'trap "" INT; sleep 60' &
echo starting
`+failLine+`
sleep 60`)
	start := time.Now()
	_, out, stopped, err := Terraform{Bin: bin, killAfter: 300 * time.Millisecond}.RunUntil(
		context.Background(), t.TempDir(), isFailedTestRun)
	if err != nil || !stopped {
		t.Fatalf("stopped=%v err=%v", stopped, err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
	if !strings.Contains(string(out), "starting") || !reflect.DeepEqual(ParseTestJSON(out), []domain.TestID{"a::one"}) {
		t.Fatalf("out=%q", out)
	}
	waitGroupGone(t, readPID(t, pidFile), 3*time.Second)
}

func TestRunUntilRunsToTheEndWhenNothingMatches(t *testing.T) {
	bin := fakeTerraform(t, passLine+`
sleep 0.3
printf 'tail without newline'
exit 2`)
	var lines []string
	code, out, stopped, err := Terraform{Bin: bin}.RunUntil(context.Background(), t.TempDir(),
		func(l []byte) bool { lines = append(lines, string(l)); return isFailedTestRun(l) })
	if err != nil || stopped || code != 2 {
		t.Fatalf("code=%d stopped=%v err=%v", code, stopped, err)
	}
	if !strings.HasSuffix(string(out), "tail without newline") || len(lines) != 2 || lines[1] != "tail without newline" || strings.Contains(lines[0], "\n") {
		t.Fatalf("out=%q lines=%q", out, lines)
	}
}

func TestRunUntilNilStopNeverStops(t *testing.T) {
	bin := fakeTerraform(t, failLine+"\n"+failLine)
	_, out, stopped, err := Terraform{Bin: bin}.RunUntil(context.Background(), t.TempDir(), nil)
	if err != nil || stopped || strings.Count(string(out), "\n") != 2 {
		t.Fatalf("stopped=%v err=%v out=%q", stopped, err, out)
	}
}

func TestRunUntilCallsStopOnlyUntilItFires(t *testing.T) {
	bin := fakeTerraform(t, "echo a\necho b\necho c")
	calls := 0
	_, out, stopped, _ := Terraform{Bin: bin}.RunUntil(context.Background(), t.TempDir(),
		func([]byte) bool { calls++; return true })
	if !stopped || calls != 1 || !strings.Contains(string(out), "a\n") {
		t.Fatalf("calls=%d stopped=%v out=%q", calls, stopped, out)
	}
}

func TestRunUntilReturnsContextErrorWhenCancelled(t *testing.T) {
	bin := fakeTerraform(t, `sleep 30`)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, _, stopped, err := Terraform{Bin: bin, killAfter: 200 * time.Millisecond}.RunUntil(ctx, t.TempDir(), isFailedTestRun)
	if !errors.Is(err, context.DeadlineExceeded) || stopped {
		t.Fatalf("stopped=%v err=%v", stopped, err)
	}
}

func TestIsFailedTestRun(t *testing.T) {
	cases := map[string]bool{
		`{"type":"test_run","test_run":{"path":"a.tftest.hcl","run":"r","progress":"complete","status":"fail"}}`:  true,
		`{"type":"test_run","test_run":{"path":"a.tftest.hcl","run":"r","progress":"complete","status":"error"}}`: true,
		`{"type":"test_run","test_run":{"path":"a.tftest.hcl","run":"r","progress":"complete","status":"pass"}}`:  false,
		`{"type":"test_run","test_run":{"path":"a.tftest.hcl","run":"r","progress":"starting","status":"fail"}}`:  false,
		`{"type":"log","test_run":{"path":"a.tftest.hcl","run":"r","progress":"complete","status":"fail"}}`:       false,
		`not json`: false,
		``:         false,
	}
	for line, want := range cases {
		if got := isFailedTestRun([]byte(line)); got != want {
			t.Errorf("%q: got %v", line, got)
		}
	}
}

func TestRunUntilNeverPassesEmptyLinesToStop(t *testing.T) {
	bin := fakeTerraform(t, "echo a\necho b")
	var lines []string
	_, _, _, err := Terraform{Bin: bin}.RunUntil(context.Background(), t.TempDir(),
		func(l []byte) bool { lines = append(lines, string(l)); return false })
	if err != nil || !reflect.DeepEqual(lines, []string{"a", "b"}) {
		t.Fatalf("lines=%q err=%v", lines, err)
	}
}

func TestRunUntilSendsSIGINTToTheLeaderAndThePluginOnStop(t *testing.T) {
	dir := t.TempDir()
	plugin, leader, ready := filepath.Join(dir, "plugin"), filepath.Join(dir, "leader"), filepath.Join(dir, "ready")
	bin := fakeTerraform(t, pyPlugin(plugin, ready)+`
trap 'echo ok > `+leader+`; sleep 1; exit 0' INT
trap 'echo term > `+leader+`; exit 0' TERM
while [ ! -e `+ready+` ]; do sleep 0.05; done
`+failLine+`
sleep 30 &
wait`)
	_, _, stopped, err := Terraform{Bin: bin, killAfter: 3 * time.Second}.RunUntil(context.Background(), t.TempDir(), isFailedTestRun)
	if err != nil || !stopped {
		t.Fatalf("stopped=%v err=%v", stopped, err)
	}
	if b, _ := os.ReadFile(leader); strings.TrimSpace(string(b)) != "ok" {
		t.Fatalf("leader did not get SIGINT: %q", b)
	}
	waitFile(t, plugin, 3*time.Second)
}

func TestRunUntilReturnsWhenAProcessEscapedTheGroupHoldingTheOutput(t *testing.T) {
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("setsid not available")
	}
	pidFile := filepath.Join(t.TempDir(), "escaped.pid")
	// The escaped sleep keeps stdout/stderr open in its own session.
	bin := fakeTerraform(t, `echo before
setsid sh -c 'echo $$ > `+pidFile+`; exec sleep 60' &
sleep 0.3
echo after`)
	t.Cleanup(func() {
		if b, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	start := time.Now()
	code, out, stopped, err := Terraform{Bin: bin, killAfter: 500 * time.Millisecond}.RunUntil(context.Background(), t.TempDir(), nil)
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
	if err != nil || code != 0 || stopped || !strings.Contains(string(out), "before") || !strings.Contains(string(out), "after") {
		t.Fatalf("code=%d stopped=%v err=%v out=%q", code, stopped, err, out)
	}
}

func TestWaitFailureIgnoresNonZeroExitOnly(t *testing.T) {
	exitErr := exec.Command("sh", "-c", "exit 3").Run()
	var ee *exec.ExitError
	if !errors.As(exitErr, &ee) {
		t.Fatalf("setup: %v is not an ExitError", exitErr)
	}
	other := errors.New("wait: no child processes")
	if got := waitFailure(nil); got != nil {
		t.Errorf("nil = %v", got)
	}
	if got := waitFailure(exitErr); got != nil {
		t.Errorf("exit status 3 = %v, want nil", got)
	}
	if got := waitFailure(other); !errors.Is(got, other) {
		t.Errorf("Wait failure = %v, want it reported", got)
	}
}

func TestTerraformRunFailsWhenNoPipeCanBeCreated(t *testing.T) {
	dir := t.TempDir()
	var old syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &old); err != nil {
		t.Skip(err)
	}
	low := syscall.Rlimit{Cur: 64, Max: old.Max}
	if old.Cur < low.Cur {
		t.Skip("descriptor limit already tiny")
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &low); err != nil {
		t.Skip(err)
	}
	var held []*os.File
	t.Cleanup(func() {
		for _, f := range held {
			_ = f.Close()
		}
		_ = syscall.Setrlimit(syscall.RLIMIT_NOFILE, &old)
	})
	for {
		f, err := os.Open(os.DevNull)
		if err != nil {
			break
		}
		held = append(held, f)
	}
	code, out, stopped, err := Terraform{Bin: "terraform"}.RunUntil(context.Background(), dir, nil, "version")
	if err == nil || code != -1 || out != nil || stopped {
		t.Fatalf("code=%d out=%q stopped=%v err=%v, want -1, no output, an error", code, out, stopped, err)
	}
}
