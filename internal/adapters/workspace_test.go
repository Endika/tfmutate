package adapters

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Endika/tfmutate/internal/domain"
)

func newModule(t *testing.T) string {
	t.Helper()
	module := filepath.Join(t.TempDir(), "mod")
	writeFile(t, filepath.Join(module, "main.tf"), "original\n")
	writeFile(t, filepath.Join(module, "tests", "a.tftest.hcl"), "run \"one\" {\n}\n\nrun \"two\" {\n}\n")
	writeFile(t, filepath.Join(module, ".terraform", "junk"), "x")
	writeFile(t, filepath.Join(module, "sub", ".terraform", "junk"), "x")
	writeFile(t, filepath.Join(module, "sub", "keep.txt"), "k")
	return module
}

func factory(t *testing.T, bin string) *RunnerFactory {
	return &RunnerFactory{ScratchRoot: t.TempDir(), Timeout: 10 * time.Second, Terraform: Terraform{Bin: bin}}
}

func TestCreateCopiesModuleSkippingDotTerraformAndInits(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	bin := fakeTerraform(t, `echo "$PWD|$*" >> `+log)
	f := factory(t, bin)
	module := newModule(t)
	if _, err := f.Create(context.Background(), module, 3); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(f.ScratchRoot, "worker-3", "mod")
	for _, p := range []string{"main.tf", "tests/a.tftest.hcl", "sub/keep.txt"} {
		if _, err := os.Stat(filepath.Join(ws, p)); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{".terraform", "sub/.terraform"} {
		if _, err := os.Stat(filepath.Join(ws, p)); err == nil {
			t.Fatalf("%s was copied", p)
		}
	}
	// Not isolated: the test file is kept as is.
	if _, err := os.Stat(filepath.Join(ws, "tests", "a.tftest.hcl")); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 || !strings.HasSuffix(lines[0], "|init -backend=false -input=false") ||
		!strings.HasSuffix(lines[1], "|validate -json -no-color") || !strings.Contains(string(b), "/mod|") {
		t.Fatalf("log=%q", b)
	}
}

func TestCreateIsolatesRuns(t *testing.T) {
	f := factory(t, fakeTerraform(t, `exit 0`))
	f.Isolate = true
	if _, err := f.Create(context.Background(), newModule(t), 0); err != nil {
		t.Fatal(err)
	}
	got := dirNames(t, filepath.Join(f.ScratchRoot, "worker-0", "mod", "tests"))
	if want := []string{"a__one.tftest.hcl", "a__two.tftest.hcl"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestCreateReplacesStaleWorkspace(t *testing.T) {
	f := factory(t, fakeTerraform(t, `exit 0`))
	stale := filepath.Join(f.ScratchRoot, "worker-0", "mod", "stale.tf")
	writeFile(t, stale, "old")
	if _, err := f.Create(context.Background(), newModule(t), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); err == nil {
		t.Fatal("stale file survived")
	}
}

func TestPrepareFailsWhenInitFails(t *testing.T) {
	bin := fakeTerraform(t, `if [ "$1" = init ]; then echo "provider exploded"; exit 1; fi`)
	_, err := factory(t, bin).Create(context.Background(), newModule(t), 0)
	if err == nil || !strings.Contains(err.Error(), "provider exploded") {
		t.Fatalf("err=%v", err)
	}
}

func TestPrepareInitErrorKeepsLast20Lines(t *testing.T) {
	bin := fakeTerraform(t, `if [ "$1" = init ]; then for i in $(seq 1 30); do echo "line$i"; done; exit 1; fi`)
	_, err := factory(t, bin).Create(context.Background(), newModule(t), 0)
	if err == nil {
		t.Fatal("expected error")
	}
	s := err.Error()
	if strings.Contains(s, "line10\n") || strings.Contains(s, "line10 ") || !strings.Contains(s, "line11\n") || !strings.Contains(s, "line30") {
		t.Fatalf("err=%q", s)
	}
}

func TestCreateFailsWhenTerraformCannotStart(t *testing.T) {
	if _, err := factory(t, "/nonexistent/terraform").Create(context.Background(), newModule(t), 0); err == nil {
		t.Fatal("expected error")
	}
}

func TestCreateFailsWhenModuleMissing(t *testing.T) {
	if _, err := factory(t, fakeTerraform(t, `exit 0`)).Create(context.Background(), filepath.Join(t.TempDir(), "nope"), 0); err == nil {
		t.Fatal("expected error")
	}
}

func runner(t *testing.T, f *RunnerFactory) (domain.TestRunner, string) {
	t.Helper()
	module := newModule(t)
	r, err := f.Create(context.Background(), module, 0)
	if err != nil {
		t.Fatal(err)
	}
	return r, filepath.Join(f.ScratchRoot, "worker-0", "mod")
}

func TestWorkspaceRunParsesJSONAndPassesFlags(t *testing.T) {
	log := filepath.Join(t.TempDir(), "args")
	bin := fakeTerraform(t, `if [ "$1" = test ]; then
echo "$*" > `+log+`
cat main.tf
echo '{"type":"test_run","test_run":{"path":"tests/a.tftest.hcl","run":"one","progress":"complete","status":"fail"}}'
exit 1
fi`)
	r, ws := runner(t, factory(t, bin))
	res, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "mutated\n"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Passed || res.TimedOut || !reflect.DeepEqual(res.FailingTests, []domain.TestID{"a::one"}) {
		t.Fatalf("%+v", res)
	}
	if b, _ := os.ReadFile(log); strings.TrimSpace(string(b)) != "test -json -no-color" {
		t.Fatalf("args=%q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "main.tf")); string(b) != "original\n" {
		t.Fatalf("not restored: %q", b)
	}
}

func TestWorkspaceRunReportsAFailedRestore(t *testing.T) {
	bin := fakeTerraform(t, `if [ "$1" = test ]; then rm main.tf && mkdir main.tf; fi`)
	r, _ := runner(t, factory(t, bin))
	_, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "mutated\n"})
	if err == nil || !strings.Contains(err.Error(), "restore") {
		t.Fatalf("got %v, want the restore error", err)
	}
}

func TestWorkspaceRunSeesTheReplacementAndBaselinePasses(t *testing.T) {
	bin := fakeTerraform(t, `if [ "$1" = test ]; then if grep -q mutated main.tf; then exit 1; fi; fi`)
	r, _ := runner(t, factory(t, bin))
	res, err := r.Run(context.Background(), nil)
	if err != nil || !res.Passed || len(res.FailingTests) != 0 {
		t.Fatalf("baseline %+v %v", res, err)
	}
	res, err = r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "mutated\n"})
	if err != nil || res.Passed {
		t.Fatalf("mutant %+v %v", res, err)
	}
	res, err = r.Run(context.Background(), nil)
	if err != nil || !res.Passed {
		t.Fatalf("after mutant %+v %v", res, err)
	}
}

func TestWorkspaceRunCountsSuiteErrorAsKill(t *testing.T) {
	bin := fakeTerraform(t, `if [ "$1" = test ]; then exit 1; fi`)
	r, _ := runner(t, factory(t, bin))
	res, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Passed || res.TimedOut || len(res.FailingTests) != 0 {
		t.Fatalf("%+v", res)
	}
}

func TestWorkspaceRunTimesOutAndRestoresFile(t *testing.T) {
	bin := fakeTerraform(t, `if [ "$1" = test ]; then sleep 30; fi`)
	f := factory(t, bin)
	f.Timeout = 200 * time.Millisecond
	r, ws := runner(t, f)
	start := time.Now()
	res, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "mutated\n"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.TimedOut || res.Passed {
		t.Fatalf("%+v", res)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "main.tf")); string(b) != "original\n" {
		t.Fatalf("not restored: %q", b)
	}
}

func TestWorkspaceRunParentCancelIsAnErrorAndRestoresFile(t *testing.T) {
	bin := fakeTerraform(t, `if [ "$1" = test ]; then sleep 30; fi`)
	r, ws := runner(t, factory(t, bin))
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(200 * time.Millisecond); cancel() }()
	_, err := r.Run(ctx, &domain.Replacement{File: "main.tf", Text: "mutated\n"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v, want context.Canceled", err)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "main.tf")); string(b) != "original\n" {
		t.Fatalf("not restored: %q", b)
	}
}

func TestWorkspaceRunWithoutTimeoutDoesNotTimeOut(t *testing.T) {
	f := factory(t, fakeTerraform(t, `if [ "$1" = test ]; then sleep 0.3; fi`))
	f.Timeout = 0
	r, _ := runner(t, f)
	res, err := r.Run(context.Background(), nil)
	if err != nil || !res.Passed || res.TimedOut {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestWorkspaceRunFailsWhenFileCannotBeWritten(t *testing.T) {
	r, _ := runner(t, factory(t, fakeTerraform(t, `exit 0`)))
	if _, err := r.Run(context.Background(), &domain.Replacement{File: "missing/dir/x.tf", Text: "x"}); err == nil {
		t.Fatal("expected an error")
	}
}

func TestWorkspaceRunFailsWhenTerraformCannotStart(t *testing.T) {
	f := factory(t, fakeTerraform(t, `exit 0`))
	r, ws := runner(t, f)
	f2 := r.(*workspace)
	f2.terraform.Bin = "/nonexistent/terraform"
	if _, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "m"}); err == nil {
		t.Fatal("expected an error")
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "main.tf")); string(b) != "original\n" {
		t.Fatalf("not restored: %q", b)
	}
}

// Smoke test against the real binary and a small self-contained module
// (no providers, so init works offline).
func TestRealTerraformOnFixtureModule(t *testing.T) {
	if _, err := exec.LookPath("terraform"); err != nil {
		t.Skip("terraform not on PATH")
	}
	module := filepath.Join(t.TempDir(), "validated-module")
	if err := copyTree(filepath.Join("testdata", "validated-module"), module); err != nil {
		t.Fatal(err)
	}
	f := &RunnerFactory{ScratchRoot: t.TempDir(), Timeout: 2 * time.Minute}
	r, err := f.Create(context.Background(), module, 0)
	if err != nil {
		t.Fatal(err)
	}
	base, err := r.Run(context.Background(), nil)
	if err != nil || !base.Passed {
		t.Fatalf("baseline %+v %v", base, err)
	}
	files, err := ModuleDir{}.Files(module)
	if err != nil {
		t.Fatal(err)
	}
	// A syntactically broken file must count as a kill, not as a tool error.
	broken, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: string(files["main.tf"]) + "\n}}}\n"})
	if err != nil || broken.Passed || broken.TimedOut {
		t.Fatalf("broken %+v %v", broken, err)
	}
}

// Terraform reports a configuration error as a test_run with status error, not
// as a failure before the tests: removing a required child-module argument is
// INVALID, while removing the validation is plainly killed.
func TestRealTerraformBrokenConfigIsInvalid(t *testing.T) {
	if _, err := exec.LookPath("terraform"); err != nil {
		t.Skip("terraform not on PATH")
	}
	module := filepath.Join(t.TempDir(), "required-child-arg")
	if err := copyTree(filepath.Join("testdata", "required-child-arg"), module); err != nil {
		t.Fatal(err)
	}
	f := &RunnerFactory{ScratchRoot: t.TempDir(), Timeout: 2 * time.Minute}
	r, err := f.Create(context.Background(), module, 0)
	if err != nil {
		t.Fatal(err)
	}
	if base, err := r.Run(context.Background(), nil); err != nil || !base.Passed {
		t.Fatalf("baseline %+v %v", base, err)
	}
	files, err := ModuleDir{}.Files(module)
	if err != nil {
		t.Fatal(err)
	}
	src := string(files["main.tf"])
	noArg := strings.Replace(src, "  kms_key_id = var.kms_key_id\n", "", 1)
	if noArg == src {
		t.Fatal("fixture changed: argument not found")
	}
	res, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: noArg})
	if err != nil || !res.Invalid || res.Passed || res.TimedOut {
		t.Fatalf("missing argument %+v %v", res, err)
	}
	noValidation := strings.Replace(src, "length(var.kms_key_id) > 0", "length(var.kms_key_id) >= 0", 1)
	res, err = r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: noValidation})
	if err != nil || res.Invalid || res.Passed || len(res.FailingTests) == 0 {
		t.Fatalf("weakened validation (an error run, validate passes) %+v %v", res, err)
	}
}

func TestCreateFailsWhenIsolatingUnparsableTests(t *testing.T) {
	module := newModule(t)
	writeFile(t, filepath.Join(module, "tests", "bad.tftest.hcl"), "run \"x\" {\n")
	f := factory(t, fakeTerraform(t, `exit 0`))
	f.Isolate = true
	if _, err := f.Create(context.Background(), module, 0); err == nil {
		t.Fatal("expected an error")
	}
}

func TestCreateCopiesReadOnlyDirectories(t *testing.T) {
	module := newModule(t)
	writeFile(t, filepath.Join(module, "ro", "f.txt"), "x")
	if err := os.Chmod(filepath.Join(module, "ro"), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(module, "ro"), 0o755) })
	f := factory(t, fakeTerraform(t, `exit 0`))
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(f.ScratchRoot, "worker-0", "mod", "ro"), 0o755) })
	if _, err := f.Create(context.Background(), module, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.ScratchRoot, "worker-0", "mod", "ro", "f.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestCreateFailsWhenAFileCannotBeRead(t *testing.T) {
	if _, err := os.Stat("/proc/self/mem"); err != nil {
		t.Skip("no /proc/self/mem")
	}
	module := newModule(t)
	if err := os.Symlink("/proc/self/mem", filepath.Join(module, "mem")); err != nil {
		t.Fatal(err)
	}
	if _, err := factory(t, fakeTerraform(t, `exit 0`)).Create(context.Background(), module, 0); err == nil {
		t.Fatal("expected an error")
	}
}

func TestCreateInitsOncePerModuleAndSharesTemplate(t *testing.T) {
	log := filepath.Join(t.TempDir(), "inits")
	bin := fakeTerraform(t, `if [ "$1" = init ]; then echo x >> `+log+`; mkdir -p .terraform/providers; echo bin > .terraform/providers/p; fi`)
	f := factory(t, bin)
	module := newModule(t)
	for n := 0; n < 3; n++ {
		if _, err := f.Create(context.Background(), module, n); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(log)
	if got := strings.Count(string(b), "x"); got != 1 {
		t.Fatalf("init ran %d times", got)
	}
	tmpl := templateDir(t, f, "mod")
	for n := 0; n < 3; n++ {
		w := filepath.Join(f.ScratchRoot, fmt.Sprintf("worker-%d", n), "mod")
		a, err1 := os.Stat(filepath.Join(tmpl, ".terraform", "providers", "p"))
		c, err2 := os.Stat(filepath.Join(w, ".terraform", "providers", "p"))
		if err1 != nil || err2 != nil || !os.SameFile(a, c) {
			t.Fatalf("worker-%d provider not hardlinked: %v %v", n, err1, err2)
		}
	}
}

func TestWorkerMutationDoesNotLeakIntoTemplateOrOtherWorkers(t *testing.T) {
	f := factory(t, fakeTerraform(t, `exit 0`))
	module := newModule(t)
	for n := 0; n < 3; n++ {
		if _, err := f.Create(context.Background(), module, n); err != nil {
			t.Fatal(err)
		}
	}
	w1 := filepath.Join(f.ScratchRoot, "worker-1", "mod", "main.tf")
	if err := os.WriteFile(w1, []byte("mutated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		filepath.Join(templateDir(t, f, "mod"), "main.tf"),
		filepath.Join(f.ScratchRoot, "worker-2", "mod", "main.tf"),
	} {
		if b, _ := os.ReadFile(p); string(b) != "original\n" {
			t.Fatalf("%s=%q", p, b)
		}
	}
}

func TestLinkTreeRecreatesSymlinksAndCopiesOutsideDotTerraform(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src")
	writeFile(t, filepath.Join(src, "a.txt"), "a")
	if err := os.Symlink("a.txt", filepath.Join(src, "ln")); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "dst")
	if err := linkTree(src, dst); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(filepath.Join(dst, "ln")); err != nil || got != "a.txt" {
		t.Fatalf("%q %v", got, err)
	}
	s1, _ := os.Stat(filepath.Join(src, "a.txt"))
	s2, _ := os.Stat(filepath.Join(dst, "a.txt"))
	if os.SameFile(s1, s2) {
		t.Fatal("module file was hardlinked")
	}
}

func TestInDotTerraform(t *testing.T) {
	for rel, want := range map[string]bool{".terraform/x": true, "sub/.terraform/y/z": true, "main.tf": false, "a.terraformx/b": false} {
		if inDotTerraform(rel) != want {
			t.Fatalf("%s", rel)
		}
	}
}

func TestFailedInitIsRetriedOnNextCreate(t *testing.T) {
	flag := filepath.Join(t.TempDir(), "ok")
	bin := fakeTerraform(t, `if [ "$1" = init ] && [ ! -e `+flag+` ]; then echo boom; exit 1; fi`)
	f := factory(t, bin)
	module := newModule(t)
	if _, err := f.Create(context.Background(), module, 0); err == nil {
		t.Fatal("expected error")
	}
	writeFile(t, flag, "1")
	if _, err := f.Create(context.Background(), module, 0); err != nil {
		t.Fatal(err)
	}
}

// templateDir finds the single template directory built for a module name.
func templateDir(t *testing.T, f *RunnerFactory, name string) string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(f.ScratchRoot, "template", "*", name))
	if len(m) != 1 {
		t.Fatalf("templates for %s: %v", name, m)
	}
	return m[0]
}

func TestSameBaseNameModulesGetSeparateTemplates(t *testing.T) {
	f := factory(t, fakeTerraform(t, `exit 0`))
	a, b := newModule(t), newModule(t)
	writeFile(t, filepath.Join(b, "main.tf"), "other\n")
	if _, err := f.Create(context.Background(), a, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Create(context.Background(), b, 1); err != nil {
		t.Fatal(err)
	}
	m, _ := filepath.Glob(filepath.Join(f.ScratchRoot, "template", "*", "mod", "main.tf"))
	if len(m) != 2 {
		t.Fatalf("templates: %v", m)
	}
	if got, _ := os.ReadFile(filepath.Join(f.ScratchRoot, "worker-0", "mod", "main.tf")); string(got) != "original\n" {
		t.Fatalf("worker-0=%q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(f.ScratchRoot, "worker-1", "mod", "main.tf")); string(got) != "other\n" {
		t.Fatalf("worker-1=%q", got)
	}
}

func TestLinkTreeKeepsDirectoryModes(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src")
	writeFile(t, filepath.Join(src, "sub", "f"), "x")
	if err := os.Chmod(filepath.Join(src, "sub"), 0o750); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "dst")
	if err := linkTree(src, dst); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(dst, "sub")); err != nil || st.Mode().Perm() != 0o750 {
		t.Fatalf("%v %v", st, err)
	}
}

func TestLinkTreeCopiesWhenLinkFails(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.EXDEV, syscall.EPERM, syscall.EMLINK, syscall.ENOTSUP} {
		t.Run(errno.Error(), func(t *testing.T) {
			old := link
			link = func(o, n string) error { return &os.LinkError{Op: "link", Old: o, New: n, Err: errno} }
			t.Cleanup(func() { link = old })
			src := filepath.Join(t.TempDir(), "src")
			writeFile(t, filepath.Join(src, ".terraform", "p"), "bin")
			dst := filepath.Join(t.TempDir(), "dst")
			if err := linkTree(src, dst); err != nil {
				t.Fatal(err)
			}
			if b, _ := os.ReadFile(filepath.Join(dst, ".terraform", "p")); string(b) != "bin" {
				t.Fatalf("content=%q", b)
			}
			s1, _ := os.Stat(filepath.Join(src, ".terraform", "p"))
			s2, _ := os.Stat(filepath.Join(dst, ".terraform", "p"))
			if os.SameFile(s1, s2) {
				t.Fatal("expected a copy, got a link")
			}
		})
	}
}

func TestLinkTreePropagatesOtherLinkErrors(t *testing.T) {
	old := link
	link = func(o, n string) error { return &os.LinkError{Op: "link", Old: o, New: n, Err: syscall.EACCES} }
	t.Cleanup(func() { link = old })
	src := filepath.Join(t.TempDir(), "src")
	writeFile(t, filepath.Join(src, ".terraform", "p"), "bin")
	err := linkTree(src, filepath.Join(t.TempDir(), "dst"))
	if !errors.Is(err, syscall.EACCES) {
		t.Fatalf("err=%v", err)
	}
}

// failFastBin is a fake terraform whose suite fails run "one", then keeps
// running (and would fail "two") unless it is cut off; it logs each phase.
func failFastBin(t *testing.T, marker string) string {
	return fakeTerraform(t, `if [ "$1" = test ]; then
`+failLine+`
sleep 1
echo '{"type":"test_run","test_run":{"path":"tests/a.tftest.hcl","run":"two","progress":"complete","status":"fail"}}'
echo reached-end > `+marker+`
exit 1
fi`)
}

func TestWorkspaceRunStopsAtFirstFailingTestOfAMutant(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "end")
	r, _ := runner(t, factory(t, failFastBin(t, marker)))
	res, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "x"})
	if err != nil || res.Passed || res.TimedOut || !reflect.DeepEqual(res.FailingTests, []domain.TestID{"a::one"}) {
		t.Fatalf("%+v %v", res, err)
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("suite was not cut off")
	}
}

func TestWorkspaceRunBaselineIsNeverCutOff(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "end")
	r, _ := runner(t, factory(t, failFastBin(t, marker)))
	res, err := r.Run(context.Background(), nil)
	if err != nil || res.Passed || !reflect.DeepEqual(res.FailingTests, []domain.TestID{"a::one", "a::two"}) {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("baseline was cut off")
	}
}

func TestWorkspaceRunIsolatedReportsEveryFailure(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "end")
	f := factory(t, failFastBin(t, marker))
	f.Isolate = true
	r, _ := runner(t, f)
	res, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "x"})
	if err != nil || res.Passed || !reflect.DeepEqual(res.FailingTests, []domain.TestID{"a::one", "a::two"}) {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("isolated run was cut off")
	}
}

func TestWorkspaceRunPassingMutantRunsToTheEnd(t *testing.T) {
	bin := fakeTerraform(t, `if [ "$1" = test ]; then `+passLine+`; fi`)
	r, _ := runner(t, factory(t, bin))
	res, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "x"})
	if err != nil || !res.Passed || len(res.FailingTests) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestWorkspaceRunStoppedMutantIsNotPassedEvenIfTerraformExitsZero(t *testing.T) {
	bin := fakeTerraform(t, `if [ "$1" = test ]; then
trap 'exit 0' TERM
`+failLine+`
sleep 30 &
wait
fi`)
	r, _ := runner(t, factory(t, bin))
	res, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "x"})
	if err != nil || res.Passed || res.TimedOut || !reflect.DeepEqual(res.FailingTests, []domain.TestID{"a::one"}) {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestWorkspaceRunTimeoutAfterStopIsStillKilled(t *testing.T) {
	// The suite fails, then ignores TERM; the timeout hits during the grace.
	bin := fakeTerraform(t, `if [ "$1" = test ]; then
trap '' TERM
`+failLine+`
sleep 30
fi`)
	f := factory(t, bin)
	f.Timeout = 500 * time.Millisecond
	f.Terraform.killAfter = 2 * time.Second
	r, _ := runner(t, f)
	res, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "x"})
	if err != nil || res.TimedOut || res.Passed || !reflect.DeepEqual(res.FailingTests, []domain.TestID{"a::one"}) {
		t.Fatalf("%+v %v", res, err)
	}
}

// validateBin fakes terraform: `test` exits 1 after running testBody, and
// `validate` passes on the original module but exits with validateCode on a
// mutated one (main.tf containing "mutated"), logging those calls.
func validateBin(t *testing.T, log string, testBody string, validateCode int) string {
	return fakeTerraform(t, `if [ "$1" = test ]; then
`+testBody+`
exit 1
fi
if [ "$1" = validate ] && grep -q mutated main.tf; then
echo "$*" >> `+log+`
echo mutated-in-place >> `+log+`
exit `+fmt.Sprint(validateCode)+`
fi`)
}

func TestWorkspaceRunSuiteErrorThenFailingValidateIsInvalid(t *testing.T) {
	log := filepath.Join(t.TempDir(), "validate")
	r, ws := runner(t, factory(t, validateBin(t, log, "true", 1)))
	res, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "mutated\n"})
	if err != nil || !res.Invalid || res.Passed || res.TimedOut || len(res.FailingTests) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	b, _ := os.ReadFile(log)
	if string(b) != "validate -json -no-color\nmutated-in-place\n" {
		t.Fatalf("validate called with %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "main.tf")); string(b) != "original\n" {
		t.Fatalf("not restored: %q", b)
	}
}

func TestWorkspaceRunSuiteErrorThenPassingValidateIsKilled(t *testing.T) {
	log := filepath.Join(t.TempDir(), "validate")
	r, _ := runner(t, factory(t, validateBin(t, log, "true", 0)))
	res, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "mutated\n"})
	if err != nil || res.Invalid || res.Passed || res.TimedOut {
		t.Fatalf("%+v %v", res, err)
	}
	if b, _ := os.ReadFile(log); !strings.HasPrefix(string(b), "validate") {
		t.Fatalf("validate not called: %q", b)
	}
}

func TestWorkspaceRunFailingTestRunSkipsValidate(t *testing.T) {
	log := filepath.Join(t.TempDir(), "validate")
	r, _ := runner(t, factory(t, validateBin(t, log, failLine, 1)))
	res, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "mutated\n"})
	if err != nil || res.Invalid || res.Passed || !reflect.DeepEqual(res.FailingTests, []domain.TestID{"a::one"}) {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := os.Stat(log); err == nil {
		t.Fatal("validate ran although a test_run failed")
	}
}

func TestWorkspaceRunPassingSuiteSkipsValidate(t *testing.T) {
	log := filepath.Join(t.TempDir(), "validate")
	bin := fakeTerraform(t, `if [ "$1" = validate ] && grep -q mutated main.tf; then echo called > `+log+`; exit 1; fi`)
	r, _ := runner(t, factory(t, bin))
	res, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "mutated\n"})
	if err != nil || !res.Passed || res.Invalid {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := os.Stat(log); err == nil {
		t.Fatal("validate ran on a passing suite")
	}
}

func TestWorkspaceRunBaselineFailureIsNeverValidated(t *testing.T) {
	log := filepath.Join(t.TempDir(), "validate")
	r, _ := runner(t, factory(t, validateBin(t, log, "true", 1)))
	res, err := r.Run(context.Background(), nil)
	if err != nil || res.Invalid || res.Passed {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := os.Stat(log); err == nil {
		t.Fatal("validate ran on the baseline")
	}
}

func TestWorkspaceRunStoppedRunSkipsValidate(t *testing.T) {
	log := filepath.Join(t.TempDir(), "validate")
	r, _ := runner(t, factory(t, validateBin(t, log, "trap 'exit 1' TERM\n"+failLine+"\nsleep 30 &\nwait", 1)))
	res, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "mutated\n"})
	if err != nil || res.Invalid || !reflect.DeepEqual(res.FailingTests, []domain.TestID{"a::one"}) {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := os.Stat(log); err == nil {
		t.Fatal("validate ran after the early stop")
	}
}

func TestWorkspaceRunValidateTimeoutIsATimeoutAndRestoresFile(t *testing.T) {
	bin := fakeTerraform(t, `if [ "$1" = test ]; then exit 1; fi
if [ "$1" = validate ] && grep -q mutated main.tf; then sleep 30; fi`)
	f := factory(t, bin)
	f.Timeout = 400 * time.Millisecond
	r, ws := runner(t, f)
	res, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "mutated\n"})
	if err != nil || !res.TimedOut || res.Invalid {
		t.Fatalf("%+v %v", res, err)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "main.tf")); string(b) != "original\n" {
		t.Fatalf("not restored: %q", b)
	}
}

func TestWorkspaceRunValidateParentCancelIsAnError(t *testing.T) {
	bin := fakeTerraform(t, `if [ "$1" = test ]; then exit 1; fi
if [ "$1" = validate ] && grep -q mutated main.tf; then sleep 30; fi`)
	r, _ := runner(t, factory(t, bin))
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	if _, err := r.Run(ctx, &domain.Replacement{File: "main.tf", Text: "mutated\n"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestWorkspaceRunValidateCannotStartIsAnError(t *testing.T) {
	// terraform test works, but the binary vanishes before validate runs.
	dir := t.TempDir()
	bin := filepath.Join(dir, "terraform")
	script := "#!/bin/sh\nif [ \"$1\" = test ]; then rm " + bin + "; exit 1; fi\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	f := factory(t, bin)
	r, _ := runner(t, f)
	if _, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "x"}); err == nil {
		t.Fatal("want an infrastructure error")
	}
}

const errorLine = `echo '{"type":"test_run","test_run":{"path":"tests/a.tftest.hcl","run":"one","progress":"complete","status":"error"}}'`

func TestWorkspaceRunErrorOnlyRunsAreValidated(t *testing.T) {
	for _, tc := range []struct {
		name     string
		isolate  bool
		validate int
		invalid  bool
	}{
		{"fail-fast broken", false, 1, true},
		{"fail-fast detected", false, 0, false},
		{"isolated broken", true, 1, true},
		{"isolated detected", true, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := filepath.Join(t.TempDir(), "validate")
			f := factory(t, validateBin(t, log, errorLine+"\n"+errorLine, tc.validate))
			f.Isolate = tc.isolate
			r, ws := runner(t, f)
			res, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "mutated\n"})
			if err != nil || res.Invalid != tc.invalid || res.Passed || res.TimedOut {
				t.Fatalf("%+v %v", res, err)
			}
			if !tc.invalid && !reflect.DeepEqual(res.FailingTests, []domain.TestID{"a::one"}) {
				t.Errorf("a detected mutant keeps its failing tests: %+v", res)
			}
			if b, _ := os.ReadFile(log); !strings.HasPrefix(string(b), "validate -json -no-color\nmutated-in-place") {
				t.Errorf("validate log %q", b)
			}
			if b, _ := os.ReadFile(filepath.Join(ws, "main.tf")); string(b) != "original\n" {
				t.Errorf("not restored: %q", b)
			}
		})
	}
}

func TestWorkspaceRunAnyFailLineSkipsValidate(t *testing.T) {
	log := filepath.Join(t.TempDir(), "validate")
	f := factory(t, validateBin(t, log, errorLine+"\n"+failLine, 1))
	f.Isolate = true // sees every line: an error and a fail
	r, _ := runner(t, f)
	res, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "mutated\n"})
	if err != nil || res.Invalid || res.Passed {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := os.Stat(log); err == nil {
		t.Fatal("validate ran although a run failed an assertion")
	}
}

func TestWorkspaceRunBaselineTimeoutIsTimedOut(t *testing.T) {
	bin := fakeTerraform(t, `if [ "$1" = test ]; then sleep 30; fi`)
	f := factory(t, bin)
	f.Timeout = 400 * time.Millisecond
	r, _ := runner(t, f)
	res, err := r.Run(context.Background(), nil)
	if err != nil || !res.TimedOut {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestWorkspaceRunModuleThatDoesNotValidateNeverYieldsInvalid(t *testing.T) {
	// validate fails even on the unmutated module (e.g. it needs provider
	// aliases from its caller): its failure says nothing about a mutant.
	log := filepath.Join(t.TempDir(), "calls")
	bin := fakeTerraform(t, `if [ "$1" = test ]; then exit 1; fi
if [ "$1" = validate ]; then echo "$PWD" >> `+log+`; exit 1; fi`)
	r, _ := runner(t, factory(t, bin))
	res, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "mutated\n"})
	if err != nil || res.Invalid || res.Passed || res.TimedOut {
		t.Fatalf("%+v %v", res, err)
	}
	if b, _ := os.ReadFile(log); strings.Count(string(b), "\n") != 1 {
		t.Fatalf("validate must run once, on the template only: %q", b)
	}
}

func TestPrepareFailsWhenValidateCannotStart(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "terraform")
	// init succeeds and removes the binary, so validate cannot start.
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nrm "+bin+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := factory(t, bin).Create(context.Background(), newModule(t), 0); err == nil || !strings.Contains(err.Error(), "terraform validate") {
		t.Fatalf("err = %v", err)
	}
}

func TestCreateWarnsOncePerModuleThatDoesNotValidate(t *testing.T) {
	var lines []string
	bin := fakeTerraform(t, `if [ "$1" = validate ]; then exit 1; fi`)
	f := factory(t, bin)
	f.Warn = func(e error) { lines = append(lines, e.Error()) }
	module := newModule(t)
	for w := 0; w < 3; w++ {
		if _, err := f.Create(context.Background(), module, w); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"mod: does not validate standalone; INVALID detection off"}; !reflect.DeepEqual(lines, want) {
		t.Fatalf("lines = %q, want %q", lines, want)
	}
}

func TestCreateDoesNotWarnWhenTheModuleValidates(t *testing.T) {
	f := factory(t, fakeTerraform(t, `exit 0`))
	f.Warn = func(e error) { t.Errorf("unexpected warning %q", e) }
	if _, err := f.Create(context.Background(), newModule(t), 0); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareValidateHonoursTheTimeout(t *testing.T) {
	bin := fakeTerraform(t, `if [ "$1" = validate ]; then sleep 30; fi`)
	f := factory(t, bin)
	f.Timeout = 400 * time.Millisecond
	start := time.Now()
	_, err := f.Create(context.Background(), newModule(t), 0)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "terraform validate") {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 8*time.Second {
		t.Fatalf("took %v", time.Since(start))
	}
}

func TestTail(t *testing.T) {
	cases := []struct {
		name string
		out  string
		n    int
		want string
	}{
		{"fewer lines than n", "a\nb\n", 3, "a\nb"},
		{"exactly n lines", "a\nb\nc\n", 3, "a\nb\nc"},
		{"more lines than n", "a\nb\nc\nd\n", 2, "c\nd"},
		{"empty output", "", 3, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tail([]byte(tc.out), tc.n); got != tc.want {
				t.Errorf("tail(%q, %d) = %q, want %q", tc.out, tc.n, got, tc.want)
			}
		})
	}
}

func TestCreateSkipsGitMetadata(t *testing.T) {
	f := factory(t, fakeTerraform(t, "exit 0"))
	module := newModule(t)
	writeFile(t, filepath.Join(module, ".git", "HEAD"), "ref: refs/heads/main")
	writeFile(t, filepath.Join(module, "sub", ".git"), "gitdir: ../.git/modules/sub")
	if _, err := f.Create(context.Background(), module, 0); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(f.ScratchRoot, "worker-0", "mod")
	for _, p := range []string{".git", "sub/.git"} {
		if _, err := os.Stat(filepath.Join(ws, p)); err == nil {
			t.Fatalf("%s was copied", p)
		}
	}
}

const checkSibling = `test -f ../shared/main.tf || exit 1
echo "$PWD" >> `

func writeSiblingTree(t *testing.T) (root string) {
	t.Helper()
	root = t.TempDir()
	writeFile(t, filepath.Join(root, "mods", "app", "main.tf"), "module \"s\" {\n  source = \"../shared\"\n}\n")
	writeFile(t, filepath.Join(root, "mods", "app", "tests", "a.tftest.hcl"), "run \"one\" {\n}\n")
	writeFile(t, filepath.Join(root, "mods", "shared", "main.tf"), "shared\n")
	return root
}

func TestCreateCopiesLocalSiblingModuleWithItsLayout(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	f := factory(t, fakeTerraform(t, checkSibling+log))
	root := writeSiblingTree(t)
	r, err := f.Create(context.Background(), filepath.Join(root, "mods", "app"), 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), &domain.Replacement{File: "main.tf", Text: "mutant\n"}); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(f.ScratchRoot, "worker-2", "app")
	if _, err := os.Stat(filepath.Join(ws, "..", "shared", "main.tf")); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	if n := len(strings.Split(strings.TrimSpace(string(b)), "\n")); n != 3 {
		t.Fatalf("init, validate and test must all see the dependency: %q", b)
	}
}

func TestCreateKeepsDepthWhenDependencyIsInAnotherBranch(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a", "app", "main.tf"), "module \"s\" {\n  source = \"../../b/shared\"\n}\n")
	writeFile(t, filepath.Join(root, "b", "shared", "main.tf"), "shared\n")
	f := factory(t, fakeTerraform(t, `test -f ../../b/shared/main.tf || exit 1`))
	if _, err := f.Create(context.Background(), filepath.Join(root, "a", "app"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.ScratchRoot, "worker-0", "a", "app", "main.tf")); err != nil {
		t.Fatal(err)
	}
}

func TestCreateCopiesADependencyThatContainsTheModuleOnce(t *testing.T) {
	for _, nested := range []string{"nested", "a/nested"} {
		t.Run(nested, func(t *testing.T) {
			root := t.TempDir()
			up := strings.Repeat("../", strings.Count(nested, "/")+1)
			writeFile(t, filepath.Join(root, "main.tf"), "top\n")
			writeFile(t, filepath.Join(root, nested, "main.tf"),
				"module \"p\" {\n  source = \""+up+"\"\n}\n")
			f := factory(t, fakeTerraform(t, `test -f `+up+`main.tf || exit 1`))
			if _, err := f.Create(context.Background(), filepath.Join(root, nested), 0); err != nil {
				t.Fatal(err)
			}
			ws := filepath.Join(f.ScratchRoot, "worker-0")
			for _, p := range []string{"main.tf", nested + "/main.tf"} {
				if _, err := os.Stat(filepath.Join(ws, p)); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestRealTerraformOnModuleWithLocalSibling(t *testing.T) {
	if _, err := exec.LookPath("terraform"); err != nil {
		t.Skip("terraform not on PATH")
	}
	root := filepath.Join(t.TempDir(), "sibling-module")
	if err := copyTree(filepath.Join("testdata", "sibling-module"), root); err != nil {
		t.Fatal(err)
	}
	f := &RunnerFactory{ScratchRoot: t.TempDir(), Timeout: 2 * time.Minute}
	r, err := f.Create(context.Background(), filepath.Join(root, "app"), 0)
	if err != nil {
		t.Fatal(err)
	}
	base, err := r.Run(context.Background(), nil)
	if err != nil || !base.Passed {
		t.Fatalf("baseline %+v %v", base, err)
	}
}

// A run that reads another run's outputs must still be valid once isolated.
func TestRealTerraformIsolatedChainedRunsBaselinePasses(t *testing.T) {
	if _, err := exec.LookPath("terraform"); err != nil {
		t.Skip("terraform not on PATH")
	}
	module := filepath.Join(t.TempDir(), "chained-runs")
	if err := copyTree(filepath.Join("testdata", "chained-runs"), module); err != nil {
		t.Fatal(err)
	}
	f := &RunnerFactory{ScratchRoot: t.TempDir(), Timeout: 2 * time.Minute, Isolate: true}
	r, err := f.Create(context.Background(), module, 0)
	if err != nil {
		t.Fatal(err)
	}
	base, err := r.Run(context.Background(), nil)
	if err != nil || !base.Passed {
		t.Fatalf("baseline %+v %v", base, err)
	}
}
