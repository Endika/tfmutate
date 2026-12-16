package main

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runBuiltTool builds the real binary and runs it against examples/basic with
// the locally installed terraform. The example needs no network.
func runBuiltTool(t *testing.T, args ...string) (stdout string, exit int) {
	t.Helper()
	if _, err := exec.LookPath("terraform"); err != nil {
		t.Skip("terraform is not installed")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not on PATH")
	}
	bin := filepath.Join(t.TempDir(), "tfmutate")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	module := filepath.Join("..", "..", "examples", "basic")
	argv := append([]string{"-q", "--cache", t.TempDir()}, args...)
	cmd := exec.Command(bin, append(argv, module)...)
	var outBuf strings.Builder
	cmd.Stdout = &outBuf
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return outBuf.String(), 0
	case errors.As(err, &ee):
		return outBuf.String(), ee.ExitCode()
	}
	t.Fatalf("running tfmutate: %v", err)
	return "", -1
}

func TestExampleEndToEndPasses(t *testing.T) {
	out, exit := runBuiltTool(t)
	if exit != 0 {
		t.Fatalf("exit %d, want 0; stdout:\n%s", exit, out)
	}
	want := "basic: 16/19 mutants killed, 3 declared equivalent\n"
	if out != want {
		t.Errorf("stdout %q, want %q", out, want)
	}
}

func TestExampleEndToEndSurvivorsFailWithoutEquivalents(t *testing.T) {
	out, exit := runBuiltTool(t, "--equivalents", "")
	if exit != 1 {
		t.Fatalf("exit %d, want 1; stdout:\n%s", exit, out)
	}
	want := "basic: 16/19 mutants killed, 0 declared equivalent\n" +
		"  SURVIVED    main.tf:14  remove validation\n" +
		"  SURVIVED    main.tf:15  > -> >=\n" +
		"  SURVIVED    main.tf:15  number length(var.name) > 0 -> 1\n"
	if out != want {
		t.Errorf("stdout %q, want %q", out, want)
	}
}

func TestVersionFlagPrintsVersionWithoutModule(t *testing.T) {
	var stdout, stderr strings.Builder
	if code := run([]string{"--version"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d, want 0; stderr: %s", code, stderr.String())
	}
	if want := "tfmutate " + version + "\n"; stdout.String() != want {
		t.Errorf("stdout %q, want %q", stdout.String(), want)
	}
	if version != "dev" {
		t.Errorf("default version %q, want dev", version)
	}
	if stderr.Len() != 0 {
		t.Errorf("unexpected stderr %q", stderr.String())
	}
}
