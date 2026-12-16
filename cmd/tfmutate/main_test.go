package main

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	tfconfig "github.com/Endika/tfmutate/internal/config"
	"github.com/Endika/tfmutate/internal/domain"
	"github.com/Endika/tfmutate/internal/operators"
)

func mutantAt(file string, line int, desc string) domain.Mutant {
	return domain.Mutant{File: file, Line: line, Description: desc, SourceLine: desc}
}

func TestRenderFormat(t *testing.T) {
	if got, want := render(domain.Report{Module: "m"}, false), "m: nothing to mutate"; got != want {
		t.Errorf("empty: got %q, want %q", got, want)
	}
	if got, want := render(domain.Report{Module: "m", Scope: "origin/main"}, false), "m: nothing to mutate (changes since origin/main)"; got != want {
		t.Errorf("empty scoped: got %q, want %q", got, want)
	}

	eq := mutantAt("b.tf", 9, "x")
	surv := mutantAt("a.tf", 4, "== -> !=")
	report := domain.Report{
		Module: "m",
		Scope:  "origin/main",
		Outcomes: []domain.Outcome{
			{Mutant: mutantAt("a.tf", 1, "k1"), Killed: true, KilledBy: []string{"x"}},
			{Mutant: mutantAt("a.tf", 2, "k2"), Killed: true, KilledBy: []string{"x"}},
			{Mutant: surv},
			{Mutant: eq},
		},
		Equivalents: domain.Equivalents{domain.EquivalentOf("m", eq): {}},
		Tests:       []string{"x"},
	}
	want := "m: 2/4 mutants killed (changes since origin/main), 1 declared equivalent\n  SURVIVED    a.tf:4  == -> !="
	if got := render(report, false); got != want {
		t.Errorf("got %q, want %q", got, want)
	}

	report.Outcomes = report.Outcomes[:2]
	report.Equivalents = nil
	report.Scope = ""
	wantMatrix := "m: 2/2 mutants killed, 0 declared equivalent\n" +
		"\nTest x mutant matrix (candidates for review):\n  none"
	if got := render(report, true); got != wantMatrix {
		t.Errorf("matrix: got %q, want %q", got, wantMatrix)
	}
}

func TestRenderMatrixFindings(t *testing.T) {
	a, b := mutantAt("a.tf", 1, "a"), mutantAt("a.tf", 2, "b")
	report := domain.Report{
		Module: "m",
		Outcomes: []domain.Outcome{
			{Mutant: a, Killed: true, KilledBy: []string{"t1", "t2", "t3"}},
			{Mutant: b, Killed: true, KilledBy: []string{"t3"}},
		},
		Tests: []string{"t1", "t2", "t3", "t4"},
	}
	want := "m: 2/2 mutants killed, 0 declared equivalent\n" +
		"\nTest x mutant matrix (candidates for review):\n" +
		"  DUPLICATE   t1 = t2\n" +
		"  SUBSUMED    t1  <  t3\n" +
		"  SUBSUMED    t2  <  t3\n" +
		"  NO KILLS    t4"
	if got := render(report, true); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderTimeouts(t *testing.T) {
	report := domain.Report{
		Module: "m",
		Outcomes: []domain.Outcome{
			{Mutant: mutantAt("a.tf", 2, "remove validation"), Killed: true, TimedOut: true},
			{Mutant: mutantAt("a.tf", 4, "== -> !=")},
		},
	}
	want := "m: 1/2 mutants killed, 0 declared equivalent, 1 timed out\n" +
		"  SURVIVED    a.tf:4  == -> !=\n" +
		"  TIMEOUT     a.tf:2  remove validation"
	if got := render(report, false); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestProgressLine(t *testing.T) {
	m := mutantAt("a.tf", 2, "d")
	cases := []struct {
		o    domain.Outcome
		want string
	}{
		{domain.Outcome{Mutant: m, Killed: true}, "  [3/9] killed   a.tf:2  d"},
		{domain.Outcome{Mutant: m}, "  [3/9] SURVIVED a.tf:2  d"},
		{domain.Outcome{Mutant: m, Killed: true, TimedOut: true}, "  [3/9] TIMEOUT  a.tf:2  d"},
		{domain.Outcome{Mutant: m, Killed: true, Cached: true}, "  [3/9] killed   a.tf:2  d  (cached)"},
		{domain.Outcome{Mutant: m, Cached: true}, "  [3/9] SURVIVED a.tf:2  d  (cached)"},
	}
	for _, c := range cases {
		if got := progressLine(c.o, 3, 9); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

func TestParseArgs(t *testing.T) {
	const eq = ""
	tests := []struct {
		name string
		argv []string
		want config
	}{
		{"flags first", []string{"-j", "4", "--matrix", "mod"},
			config{Module: "mod", Jobs: 4, Matrix: true, Equivalents: eq, Timeout: 10 * time.Minute}},
		{"module first", []string{"mod", "--since", "origin/main", "--timeout", "30s"},
			config{Module: "mod", Jobs: 1, Since: "origin/main", Equivalents: eq, Timeout: 30 * time.Second, TimeoutSet: true}},
		{"module between", []string{"-q", "mod", "--jobs=2", "--list", "--equivalents", "x.txt"},
			config{Module: "mod", Jobs: 2, Quiet: true, List: true, Equivalents: "x.txt", EquivalentsSet: true, Timeout: 10 * time.Minute}},
		{"empty equivalents is explicit", []string{"--equivalents", "", "mod"},
			config{Module: "mod", Jobs: 1, EquivalentsSet: true, Timeout: 10 * time.Minute}},
		{"zero timeout means none", []string{"--timeout", "0", "mod"},
			config{Module: "mod", Jobs: 1, Equivalents: eq, TimeoutSet: true}},
		{"files trimmed", []string{"--files", "a.tf, b.tf", "mod"},
			config{Module: "mod", Jobs: 1, Files: []string{"a.tf", "b.tf"}, Equivalents: eq, Timeout: 10 * time.Minute}},
		{"cache dir", []string{"--cache", "/c", "mod"},
			config{Module: "mod", Jobs: 1, CacheDir: "/c", Equivalents: eq, Timeout: 10 * time.Minute}},
		{"operators", []string{"--operators", "security", "mod"},
			config{Module: "mod", Jobs: 1, OperatorsSpec: "security", OperatorsSet: true, Equivalents: eq, Timeout: 10 * time.Minute}},
		{"no cache", []string{"--no-cache", "mod"},
			config{Module: "mod", Jobs: 1, NoCache: true, Equivalents: eq, Timeout: 10 * time.Minute}},
		{"empty since is absent", []string{"--since", "", "mod"},
			config{Module: "mod", Jobs: 1, Equivalents: eq, Timeout: 10 * time.Minute}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseArgs(tc.argv)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestParseArgsErrors(t *testing.T) {
	for _, argv := range [][]string{
		{"--jobs", "x", "mod"},
		{},
		{"a", "b"},
		{"--timeout", "soon", "mod"},
		{"--timeout", "-1s", "mod"},
		{"--nope", "mod"},
		{"mod", "--since"},
		{"--files", "a.tf,,b.tf", "mod"},
		{"--files", "a.tf, ", "mod"},
		{"--cache", "/c", "--no-cache", "mod"},
	} {
		if _, err := parseArgs(argv); err == nil {
			t.Errorf("%v: expected an error", argv)
		}
	}
	if _, err := parseArgs([]string{"-h"}); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("-h: got %v, want flag.ErrHelp", err)
	}
}

func TestListMutantsJSONL(t *testing.T) {
	ms := []domain.Mutant{{File: "a.tf", Line: 3, Description: "a < b & \"c\" -> é", SourceLine: "x <y>", MutatedText: "abc"}}
	var sb strings.Builder
	if err := writeMutants(&sb, ms); err != nil {
		t.Fatal(err)
	}
	want := `{"file":"a.tf","line":3,"description":"a < b & \"c\" -> é","source_line":"x <y>","mutated_sha256":"ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"}` + "\n"
	if sb.String() != want {
		t.Errorf("got %q, want %q", sb.String(), want)
	}
}

func TestRunExitCodes(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir()) // a mutated run may leave its scratch dir behind
	module := t.TempDir()
	if err := os.WriteFile(filepath.Join(module, "v.tf"), []byte("variable \"a\" {\n  validation {\n    condition = var.a == var.b\n    error_message = \"x\"\n  }\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut strings.Builder
	if code := run([]string{"--list", module}, &out, &errOut); code != 0 || strings.Count(out.String(), "\n") == 0 {
		t.Errorf("--list: code %d, out %q, err %q", code, out.String(), errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{module}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "no tests/ directory") {
		t.Errorf("no tests/: code %d, err %q", code, errOut.String())
	}
	errOut.Reset()
	if code := run([]string{"--jobs", "x", module}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "usage:") {
		t.Errorf("bad flag: code %d, err %q", code, errOut.String())
	}
	out.Reset()
	if code := run([]string{"-h"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "usage:") {
		t.Errorf("-h: code %d, out %q", code, out.String())
	}
}

func TestListMutantsEveryLine(t *testing.T) {
	ms := []domain.Mutant{
		{File: "a.tf", Line: 1, Description: "d1", SourceLine: "s1", MutatedText: "abc"},
		{File: "b.tf", Line: 22, Description: "d2", SourceLine: "s2", MutatedText: ""},
	}
	var sb strings.Builder
	if err := writeMutants(&sb, ms); err != nil {
		t.Fatal(err)
	}
	want := `{"file":"a.tf","line":1,"description":"d1","source_line":"s1","mutated_sha256":"ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"}` + "\n" +
		`{"file":"b.tf","line":22,"description":"d2","source_line":"s2","mutated_sha256":"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"}` + "\n"
	if sb.String() != want {
		t.Errorf("got %q, want %q", sb.String(), want)
	}
}

// fakeSetup puts a fake terraform first in PATH and a private TMPDIR, and
// returns a module <tree>/m with one validation, one test, and tree.
func fakeSetup(t *testing.T, script string) (module, tree, tmp string) {
	t.Helper()
	bin := t.TempDir()
	// `terraform version -json` is answered here, for the cache key.
	versionStub := "if [ \"$1\" = version ]; then echo '{\"terraform_version\":\"1.2.3\"}'; exit 0; fi\n"
	if err := os.WriteFile(filepath.Join(bin, "terraform"), []byte("#!/bin/sh\n"+versionStub+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	tmp = t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("XDG_CACHE_HOME", t.TempDir()) // never touch the real verdict cache
	tree = t.TempDir()
	module = filepath.Join(tree, "m")
	if err := os.MkdirAll(filepath.Join(module, "tests"), 0o750); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(module, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("v.tf", "variable \"a\" {\n  validation {\n    condition = var.a == var.b\n    error_message = \"x\"\n  }\n}\n")
	write("tests/t.tftest.hcl", "run \"x\" {\n  command = plan\n}\n")
	return module, tree, tmp
}

// Passes unless the validation block is removed: "== -> !=" survives.
const survivorScript = `if [ "$1" = test ] && ! grep -q validation v.tf; then exit 1; fi`

func TestRunSurvivorExitsOne(t *testing.T) {
	module, _, _ := fakeSetup(t, survivorScript)
	var out, errOut strings.Builder
	code := run([]string{"-q", module}, &out, &errOut)
	want := "m: 1/2 mutants killed, 0 declared equivalent\n  SURVIVED    v.tf:3  == -> !=\n"
	if code != 1 || out.String() != want {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

const declaredEquivalent = "m | v.tf | == -> != | condition = var.a == var.b\n"

func writeAt(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRunEquivalentsFromConfigFileRelativeToIt(t *testing.T) {
	module, tree, _ := fakeSetup(t, survivorScript)
	writeAt(t, filepath.Join(tree, "cfg", "eq.txt"), declaredEquivalent)
	writeAt(t, filepath.Join(tree, ".tfmutate.hcl"), "equivalents = \"cfg/eq.txt\"\n")
	var out, errOut strings.Builder
	// The working directory is not the file's directory.
	if code := run([]string{"-q", module}, &out, &errOut); code != 0 {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
	if want := "m: 1/2 mutants killed, 1 declared equivalent\n"; out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}

func TestRunConventionalEquivalentsPathIsNotSearched(t *testing.T) {
	module, tree, _ := fakeSetup(t, survivorScript)
	writeAt(t, filepath.Join(tree, "scripts", "mutation-equivalents.txt"), declaredEquivalent)
	var out, errOut strings.Builder
	if code := run([]string{"-q", module}, &out, &errOut); code != 1 {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestRunConfigFileWithoutEquivalentsDeclaresNone(t *testing.T) {
	module, tree, _ := fakeSetup(t, survivorScript)
	writeAt(t, filepath.Join(tree, "scripts", "mutation-equivalents.txt"), declaredEquivalent)
	writeAt(t, filepath.Join(tree, ".tfmutate.hcl"), "timeout = \"1m\"\n")
	var out, errOut strings.Builder
	if code := run([]string{"-q", module}, &out, &errOut); code != 1 {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestRunExplicitEquivalentsBeatConfigFile(t *testing.T) {
	module, tree, _ := fakeSetup(t, survivorScript)
	writeAt(t, filepath.Join(tree, "explicit.txt"), declaredEquivalent)
	writeAt(t, filepath.Join(tree, ".tfmutate.hcl"), "equivalents = \"missing.txt\"\n")
	var out, errOut strings.Builder
	code := run([]string{"-q", "--equivalents", filepath.Join(tree, "explicit.txt"), module}, &out, &errOut)
	if code != 0 {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestRunEmptyEquivalentsFlagBeatsConfigFile(t *testing.T) {
	module, tree, _ := fakeSetup(t, survivorScript)
	writeAt(t, filepath.Join(tree, "eq.txt"), declaredEquivalent)
	writeAt(t, filepath.Join(tree, ".tfmutate.hcl"), "equivalents = \"eq.txt\"\n")
	var out, errOut strings.Builder
	code := run([]string{"-q", "--equivalents", "", module}, &out, &errOut)
	if want := "m: 1/2 mutants killed, 0 declared equivalent\n  SURVIVED    v.tf:3  == -> !=\n"; code != 1 || out.String() != want {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestRunNamesTheConfigFileUnlessQuiet(t *testing.T) {
	module, tree, _ := fakeSetup(t, survivorScript)
	cfgPath := filepath.Join(tree, ".tfmutate.hcl")
	writeAt(t, cfgPath, "timeout = \"1m\"\n")
	var out, errOut strings.Builder
	run([]string{module}, &out, &errOut)
	if strings.Count(errOut.String(), "using config ") != 1 ||
		!strings.Contains(errOut.String(), "using config "+cfgPath+"\n") || strings.Contains(out.String(), "using config") {
		t.Errorf("out %q, err %q", out.String(), errOut.String())
	}
	out.Reset()
	errOut.Reset()
	run([]string{"-q", module}, &out, &errOut)
	if strings.Contains(errOut.String(), "using config") {
		t.Errorf("-q must not print it: %q", errOut.String())
	}
}

func TestRunMissingConfigEquivalentsIsError(t *testing.T) {
	module, tree, _ := fakeSetup(t, survivorScript)
	writeAt(t, filepath.Join(tree, ".tfmutate.hcl"), "equivalents = \"missing.txt\"\n")
	var out, errOut strings.Builder
	code := run([]string{"-q", module}, &out, &errOut)
	if code != 2 || !strings.HasPrefix(errOut.String(), "tfmutate: equivalents file") || out.Len() != 0 {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestRunInvalidConfigFileIsErrorWithLine(t *testing.T) {
	module, tree, _ := fakeSetup(t, survivorScript)
	cfgPath := filepath.Join(tree, ".tfmutate.hcl")
	writeAt(t, cfgPath, "\ntimeout = \"soon\"\n")
	var out, errOut strings.Builder
	code := run([]string{"-q", module}, &out, &errOut)
	if code != 2 || !strings.HasPrefix(errOut.String(), "tfmutate: "+cfgPath+":2") {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestMergeFilePrecedence(t *testing.T) {
	prefixes := []string{"p:"}
	enabled := true
	fc := tfconfig.Config{
		Groups: []string{"core"}, TagPrefixes: &prefixes, Equivalents: "e.txt", Timeout: "2m",
		OperatorOverrides:                 map[string]operators.Override{"flip_bool": {Enabled: &enabled}},
		DeprecatedSecurityAttributesExtra: true, Dir: "/base",
	}
	got := mergeFile(config{Timeout: defaultTimeout()}, fc)
	if got.Timeout != 2*time.Minute || got.Equivalents != "/base/e.txt" ||
		!reflect.DeepEqual(got.Groups, []string{"core"}) || got.TagPrefixes != &prefixes ||
		!reflect.DeepEqual(got.OperatorOverrides, fc.OperatorOverrides) ||
		!got.DeprecatedSecurityAttributesExtra {
		t.Errorf("file values not applied: %+v", got)
	}
	got = mergeFile(config{Timeout: 5 * time.Second, TimeoutSet: true, Equivalents: "flag.txt", EquivalentsSet: true}, fc)
	if got.Timeout != 5*time.Second || got.Equivalents != "flag.txt" {
		t.Errorf("flags must win: %+v", got)
	}
	got = mergeFile(config{EquivalentsSet: true}, fc)
	if got.Equivalents != "" {
		t.Errorf("an explicit empty --equivalents must win: %+v", got)
	}
	got = mergeFile(config{Timeout: 0, TimeoutSet: true}, fc)
	if got.Timeout != 0 {
		t.Errorf("an explicit --timeout 0 must win: %+v", got)
	}
}

func TestRunTimeoutFlagBeatsConfigFile(t *testing.T) {
	// The file allows 1ns; the flag lifts the limit, so the run must succeed.
	module, tree, _ := fakeSetup(t, survivorScript)
	writeAt(t, filepath.Join(tree, ".tfmutate.hcl"), "timeout = \"1ns\"\n")
	var out, errOut strings.Builder
	if code := run([]string{"-q", "--timeout", "0", module}, &out, &errOut); code != 1 || strings.Contains(out.String(), "TIMEOUT") {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestRunMissingExplicitEquivalentsIsError(t *testing.T) {
	module, _, _ := fakeSetup(t, survivorScript)
	var out, errOut strings.Builder
	code := run([]string{"-q", "--equivalents", filepath.Join(t.TempDir(), "nope.txt"), module}, &out, &errOut)
	if code != 2 || !strings.Contains(errOut.String(), "equivalents file") || out.Len() != 0 {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestRunBaselineFailureExitsTwo(t *testing.T) {
	module, _, tmp := fakeSetup(t, `if [ "$1" = test ]; then exit 1; fi`)
	var out, errOut strings.Builder
	code := run([]string{"-q", module}, &out, &errOut)
	if code != 2 || out.Len() != 0 || !strings.Contains(errOut.String(), "m: the suite fails without mutations") {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
	assertNoScratch(t, tmp)
}

func TestListMissingModuleExitsTwo(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	var out, errOut strings.Builder
	code := run([]string{"--list", filepath.Join(t.TempDir(), "nope")}, &out, &errOut)
	if code != 2 || out.Len() != 0 || !strings.Contains(errOut.String(), "not a directory") {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestRunInterrupted(t *testing.T) {
	for _, tc := range []struct {
		sig  syscall.Signal
		code int
	}{{syscall.SIGINT, 130}, {syscall.SIGTERM, 143}, {syscall.SIGHUP, 129}} {
		t.Run(tc.sig.String(), func(t *testing.T) {
			started := filepath.Join(t.TempDir(), "started")
			// Bounded: at most ~10 s even if the signal never arrives.
			module, _, tmp := fakeSetup(t, `if [ "$1" = test ]; then
  : > `+started+`
  i=0; while [ $i -lt 100 ]; do sleep 0.1; i=$((i+1)); done
fi`)
			done := make(chan struct{})
			go func() {
				for i := 0; i < 200; i++ {
					if _, err := os.Stat(started); err == nil {
						break
					}
					select {
					case <-done:
						return
					case <-time.After(50 * time.Millisecond):
					}
				}
				select {
				case <-done:
				default:
					_ = syscall.Kill(os.Getpid(), tc.sig)
				}
			}()
			var out, errOut strings.Builder
			code := run([]string{"-q", module}, &out, &errOut)
			close(done)
			if code != tc.code || !strings.Contains(errOut.String(), "interrupted: terraform processes terminated") || out.Len() != 0 {
				t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
			}
			assertNoScratch(t, tmp)
		})
	}
}

type brokenPipe struct{}

func (brokenPipe) Write([]byte) (int, error) { return 0, syscall.EPIPE }

func TestListToClosedPipeExitsTwoAndCleansUp(t *testing.T) {
	module, _, tmp := fakeSetup(t, "exit 0")
	var errOut strings.Builder
	if code := run([]string{"--list", module}, brokenPipe{}, &errOut); code != 2 || !strings.Contains(errOut.String(), "broken pipe") {
		t.Errorf("code %d, err %q", code, errOut.String())
	}
	assertNoScratch(t, tmp)
}

func TestParseErrorNamesModuleAndFileOnce(t *testing.T) {
	module, _, _ := fakeSetup(t, "exit 0")
	if err := os.WriteFile(filepath.Join(module, "v.tf"), []byte("variable \"a\" {\n  x = = 1\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--list", module}, {"-q", module}} {
		var out, errOut strings.Builder
		code := run(args, &out, &errOut)
		msg := errOut.String()
		if code != 2 || !strings.HasPrefix(msg, "tfmutate: m: v.tf:2,") || strings.Count(msg, "v.tf") != 1 {
			t.Errorf("%v: code %d, err %q", args, code, msg)
		}
	}
}

func assertNoScratch(t *testing.T, tmp string) {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(tmp, "tfmutate-*"))
	if err != nil || len(left) != 0 {
		t.Errorf("scratch dirs left in TMPDIR: %v (%v)", left, err)
	}
}

func TestRunStopsWhenProgressPipeCloses(t *testing.T) {
	module, _, tmp := fakeSetup(t, survivorScript)
	var out strings.Builder
	if code := run([]string{module}, &out, brokenPipe{}); code != 2 || out.Len() != 0 {
		t.Errorf("code %d, out %q", code, out.String())
	}
	assertNoScratch(t, tmp)
}

func TestRunKeepsIgnoredSIGHUPIgnored(t *testing.T) {
	signal.Ignore(syscall.SIGHUP)
	defer signal.Reset(syscall.SIGHUP)
	dir := t.TempDir()
	started, proceed := filepath.Join(dir, "started"), filepath.Join(dir, "proceed")
	// Bounded: waits at most ~10 s for the test to create `proceed`.
	module, _, _ := fakeSetup(t, `if [ "$1" = test ]; then
  : > `+started+`
  i=0; while [ $i -lt 100 ] && [ ! -e `+proceed+` ]; do sleep 0.1; i=$((i+1)); done
fi`)
	go func() {
		for i := 0; i < 200; i++ {
			if _, err := os.Stat(started); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		_ = syscall.Kill(os.Getpid(), syscall.SIGHUP)
		time.Sleep(200 * time.Millisecond)
		_ = os.WriteFile(proceed, nil, 0o600)
	}()
	var out, errOut strings.Builder
	code := run([]string{"-q", module}, &out, &errOut)
	if code != 1 || strings.Contains(errOut.String(), "interrupted") {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestFilesUnknownExitsTwoNamingTheFile(t *testing.T) {
	module := t.TempDir()
	if err := os.WriteFile(filepath.Join(module, "v.tf"), []byte("variable \"a\" {\n  validation {\n    condition = var.a == var.b\n    error_message = \"x\"\n  }\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(module, "tests"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(module, "tests", "x.tftest.hcl"), []byte("run \"x\" {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"nope.tf", "tests/x.tftest.hcl"} {
		for _, extra := range [][]string{{"--list"}, {"-q"}} {
			var out, errOut strings.Builder
			code := run(append(extra, "--files", "v.tf,"+name, module), &out, &errOut)
			if code != 2 || out.Len() != 0 || !strings.Contains(errOut.String(), filepath.Base(module)+": unknown file: "+name+" (not a top-level .tf file of the module)") {
				t.Errorf("%s %v: code %d, out %q, err %q", name, extra, code, out.String(), errOut.String())
			}
		}
	}
}

func TestListHonoursFiles(t *testing.T) {
	module := t.TempDir()
	body := []byte("variable \"a\" {\n  validation {\n    condition = var.a == var.b\n    error_message = \"x\"\n  }\n}\n")
	for _, f := range []string{"a.tf", "b.tf"} {
		if err := os.WriteFile(filepath.Join(module, f), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out, errOut strings.Builder
	if code := run([]string{"--list", "--files", "b.tf", module}, &out, &errOut); code != 0 {
		t.Fatalf("code %d, err %q", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"file":"b.tf"`) || strings.Contains(out.String(), `"file":"a.tf"`) {
		t.Errorf("out %q", out.String())
	}
}

func TestRenderCachedCount(t *testing.T) {
	r := domain.Report{Module: "m", Outcomes: []domain.Outcome{
		{Mutant: mutantAt("a.tf", 1, "a"), Killed: true, Cached: true},
		{Mutant: mutantAt("a.tf", 2, "b"), Killed: true},
		{Mutant: mutantAt("a.tf", 3, "c"), Killed: true, TimedOut: true, Cached: false},
	}}
	want := "m: 3/3 mutants killed, 0 declared equivalent, 1 timed out, 1 cached\n  TIMEOUT     a.tf:3  c"
	if got := render(r, false); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	r.Outcomes[2].TimedOut = false
	if got, want := render(r, false), "m: 3/3 mutants killed, 0 declared equivalent, 1 cached"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	r.Outcomes[0].Cached = false
	if got, want := render(r, false), "m: 3/3 mutants killed, 0 declared equivalent"; got != want {
		t.Errorf("none cached: got %q, want %q", got, want)
	}
}

// countingScript records every terraform test invocation in file.
func countingScript(file string) string {
	return `if [ "$1" = test ]; then echo x >> ` + file + `; fi` + "\n" + survivorScript
}

func TestRunSecondRunComesFromCache(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "calls")
	module, _, _ := fakeSetup(t, countingScript(counter))
	cache := t.TempDir()
	var out1, err1 strings.Builder
	if code := run([]string{"--cache", cache, module}, &out1, &err1); code != 1 {
		t.Fatalf("first: code %d, err %q", code, err1.String())
	}
	first, _ := os.ReadFile(counter)
	if strings.Contains(out1.String(), "cached") || strings.Contains(err1.String(), "(cached)") {
		t.Errorf("cold run mentions the cache: %q %q", out1.String(), err1.String())
	}
	var out2, err2 strings.Builder
	if code := run([]string{"--cache", cache, module}, &out2, &err2); code != 1 {
		t.Fatalf("second: code %d, err %q", code, err2.String())
	}
	second, _ := os.ReadFile(counter)
	if string(first) != string(second) {
		t.Errorf("terraform test ran again: %q then %q", first, second)
	}
	want := "m: 1/2 mutants killed, 0 declared equivalent, 2 cached\n  SURVIVED    v.tf:3  == -> !=\n"
	if out2.String() != want || strings.Count(err2.String(), "(cached)") != 2 {
		t.Errorf("out %q, err %q", out2.String(), err2.String())
	}
}

func TestRunNoCacheNeverCaches(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "calls")
	module, _, _ := fakeSetup(t, countingScript(counter))
	cache := t.TempDir()
	// Every place a cache could end up in: the default location and --cache's.
	t.Setenv("XDG_CACHE_HOME", cache)
	for range 2 {
		var out, errOut strings.Builder
		if code := run([]string{"-q", "--no-cache", module}, &out, &errOut); code != 1 || strings.Contains(out.String(), "cached") {
			t.Fatalf("code %d, out %q, err %q", code, out.String(), errOut.String())
		}
	}
	b, _ := os.ReadFile(counter)
	if n := strings.Count(string(b), "x"); n != 6 { // (baseline + 2 mutants) twice
		t.Errorf("terraform test ran %d times, want 6", n)
	}
	if entries, _ := os.ReadDir(cache); len(entries) != 0 {
		t.Errorf("cache written: %v", entries)
	}
}

func TestRunCacheAndNoCacheConflictExitsTwo(t *testing.T) {
	module, _, _ := fakeSetup(t, "exit 0")
	var out, errOut strings.Builder
	if code := run([]string{"--cache", t.TempDir(), "--no-cache", module}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "mutually exclusive") {
		t.Errorf("code %d, err %q", code, errOut.String())
	}
}

func TestRunDefaultCacheFollowsUserCacheDir(t *testing.T) {
	module, _, _ := fakeSetup(t, survivorScript)
	home := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", home)
	var out, errOut strings.Builder
	run([]string{"-q", module}, &out, &errOut)
	if entries, _ := os.ReadDir(filepath.Join(home, "tfmutate")); len(entries) == 0 {
		t.Errorf("nothing under %s/tfmutate; err %q", home, errOut.String())
	}
}

func TestRunWithoutUserCacheDirWarnsAndRuns(t *testing.T) {
	module, _, _ := fakeSetup(t, survivorScript)
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("HOME", "")
	var out, errOut strings.Builder
	code := run([]string{"-q", module}, &out, &errOut)
	if code != 1 || strings.Count(errOut.String(), "verdict cache disabled") != 1 {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestRunWithoutUsableCacheDirWarnsOnce(t *testing.T) {
	module, _, _ := fakeSetup(t, survivorScript)
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut strings.Builder
	// A cache "directory" below a regular file: every Put fails.
	code := run([]string{"-q", "-j", "4", "--cache", filepath.Join(file, "c"), module}, &out, &errOut)
	if code != 1 || strings.Count(errOut.String(), "warning:") != 1 || !strings.Contains(errOut.String(), "cache:") {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestRunOperatorsGroups(t *testing.T) {
	module := t.TempDir()
	writeAt(t, filepath.Join(module, "v.tf"), "variable \"a\" {\n  validation {\n    condition = var.a == var.b\n    error_message = \"x\"\n  }\n}\n")
	list := func(args ...string) (int, string, string) {
		var out, errOut strings.Builder
		code := run(append(append([]string{"--list", "-q"}, args...), module), &out, &errOut)
		return code, out.String(), errOut.String()
	}
	_, base, _ := list()
	if base == "" {
		t.Fatal("no core mutants")
	}
	for _, args := range [][]string{{"--operators", "core"}, {"--operators", "all"}, {"--operators", "security,core"}} {
		if code, got, e := list(args...); code != 0 || got != base {
			t.Errorf("%v: code %d, err %q, output differs from the default core", args, code, e)
		}
	}
	// A file setting applies when the flag is absent; the flag wins over it.
	writeAt(t, filepath.Join(module, ".tfmutate.hcl"), "operators = [\"security\"]\n")
	if code, got, _ := list(); code != 0 || got != "" {
		t.Errorf("file operators=security: code %d, got %q, want no mutants", code, got)
	}
	if code, got, _ := list("--operators", "core"); code != 0 || got != base {
		t.Errorf("flag over file: code %d, got %q", code, got)
	}
	// Unknown groups, from either source, exit 2 listing the valid ones.
	for _, tc := range []struct {
		name string
		args []string
		file string
	}{
		{"flag", []string{"--operators", "bad"}, "operators = [\"core\"]\n"},
		{"empty flag", []string{"--operators", ""}, ""},
		{"file", nil, "operators = [\"bad\"]\n"},
	} {
		writeAt(t, filepath.Join(module, ".tfmutate.hcl"), tc.file)
		code, got, e := list(tc.args...)
		if code != 2 || got != "" || !strings.Contains(e, "core, security, tags, contract, logic, all") {
			t.Errorf("%s: code %d, out %q, err %q", tc.name, code, got, e)
		}
	}
}

func TestRunEmptyOperatorsInFileIsAnError(t *testing.T) {
	module := t.TempDir()
	writeAt(t, filepath.Join(module, "v.tf"), "variable \"a\" {}\n")
	cfgPath := filepath.Join(module, ".tfmutate.hcl")
	for name, src := range map[string]string{"empty": "operators = []\n", "bad": "operators = [\"nope\"]\n"} {
		wantMsg := map[string]string{"empty": "operators must not be empty", "bad": "unknown operator group"}[name]
		writeAt(t, cfgPath, src)
		var out, errOut strings.Builder
		code := run([]string{"--list", "-q", module}, &out, &errOut)
		if code != 2 || !strings.Contains(errOut.String(), cfgPath) || !strings.Contains(errOut.String(), "core, security, tags, contract, logic, all") || !strings.Contains(errOut.String(), wantMsg) {
			t.Errorf("%s: code %d, err %q", name, code, errOut.String())
		}
	}
}

func TestRunTagsGroupResolvesPrefixes(t *testing.T) {
	module := t.TempDir()
	writeAt(t, filepath.Join(module, "main.tf"), "locals {\n  t = { \"acme:owner\" = 1 }\n  u = { \"zeta:x\" = 2 }\n}\nr \"a\" \"b\" {\n  tags = { \"acme:team\" = 3 }\n}\n")
	writeAt(t, filepath.Join(module, "tests", "t.tftest.hcl"), "run \"x\" {\n  variables = { tags = { \"zeta:y\" = 1 } }\n}\n")
	list := func(args ...string) (int, string, string) {
		var out, errOut strings.Builder
		code := run(append(append([]string{"--list", "--operators", "tags"}, args...), module), &out, &errOut)
		return code, out.String(), errOut.String()
	}
	descs := func(out string) string {
		var d []string
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			if i := strings.Index(line, "remove tag "); i >= 0 {
				d = append(d, strings.SplitN(line[i:], `"`, 2)[0])
			}
		}
		return strings.Join(d, "|")
	}
	// Auto-detection: both namespaces, announced on stderr, nothing on stdout.
	code, out, errOut := list()
	if code != 0 || !strings.Contains(errOut, "tag prefixes: acme:, zeta: (auto)\n") || strings.Contains(out, "tag prefixes") {
		t.Fatalf("code %d, out %q, err %q", code, out, errOut)
	}
	if got := strings.Count(out, "\n"); got != 3 {
		t.Errorf("auto: %d mutants, want 3: %q", got, out)
	}
	// -q hides the announcement.
	if _, _, e := list("-q"); strings.Contains(e, "tag prefixes") {
		t.Errorf("-q must not print it: %q", e)
	}
	// An explicit list wins and is not announced.
	writeAt(t, filepath.Join(module, ".tfmutate.hcl"), "tag_prefixes = [\"zeta:\"]\n")
	code, out, errOut = list()
	if code != 0 || strings.Contains(errOut, "tag prefixes") || strings.Contains(out, "acme:owner") || !strings.Contains(out, "zeta:x") {
		t.Errorf("explicit: code %d, out %q, err %q", code, out, errOut)
	}
	// An empty list means no prefix rule: only the tags context remains.
	writeAt(t, filepath.Join(module, ".tfmutate.hcl"), "tag_prefixes = []\n")
	code, out, errOut = list()
	if got := descs(out); code != 0 || got != "remove tag acme:team" || strings.Contains(errOut, "tag prefixes") {
		t.Errorf("empty: code %d, descs %q, err %q", code, got, errOut)
	}
	// Nothing detected: nothing announced.
	bare := t.TempDir()
	writeAt(t, filepath.Join(bare, "main.tf"), "r \"a\" \"b\" {\n  tags = { Name = \"n\" }\n}\n")
	var bo, be strings.Builder
	if code := run([]string{"--list", "--operators", "tags", bare}, &bo, &be); code != 0 || be.String() != "" || strings.Count(bo.String(), "\n") != 1 {
		t.Errorf("no prefixes: code %d, out %q, err %q", code, bo.String(), be.String())
	}
	// Other groups do not announce anything.
	writeAt(t, filepath.Join(module, ".tfmutate.hcl"), "")
	var o, e strings.Builder
	run([]string{"--list", module}, &o, &e)
	if strings.Contains(e.String(), "tag prefixes") {
		t.Errorf("core run announced prefixes: %q", e.String())
	}
}

func TestRenderInvalid(t *testing.T) {
	r := domain.Report{Module: "m", Outcomes: []domain.Outcome{
		{Mutant: mutantAt("a.tf", 1, "a"), Killed: true, Cached: true},
		{Mutant: mutantAt("a.tf", 2, "b"), Invalid: true},
		{Mutant: mutantAt("a.tf", 3, "c"), Killed: true, TimedOut: true},
		{Mutant: mutantAt("a.tf", 4, "d")},
		{Mutant: mutantAt("a.tf", 5, "e"), Invalid: true},
	}}
	// Suffix order: equivalent, invalid, timed out, cached. Lines: SURVIVED, INVALID, TIMEOUT.
	want := "m: 2/5 mutants killed, 0 declared equivalent, 2 invalid, 1 timed out, 1 cached\n" +
		"  SURVIVED    a.tf:4  d\n" +
		"  INVALID     a.tf:2  b\n" +
		"  INVALID     a.tf:5  e\n" +
		"  TIMEOUT     a.tf:3  c"
	if got := render(r, false); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	// An invalid mutant declared equivalent is still INVALID.
	r.Equivalents = domain.Equivalents{domain.EquivalentOf("m", r.Outcomes[1].Mutant): {}}
	if got := render(r, false); !strings.Contains(got, "0 declared equivalent, 2 invalid") {
		t.Errorf("got %q", got)
	}
}

func TestRenderWithoutInvalidIsUnchanged(t *testing.T) {
	r := domain.Report{Module: "m", Outcomes: []domain.Outcome{{Mutant: mutantAt("a.tf", 1, "a"), Killed: true}}}
	if got, want := render(r, false), "m: 1/1 mutants killed, 0 declared equivalent"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestProgressLineInvalid(t *testing.T) {
	m := mutantAt("a.tf", 2, "d")
	if got, want := progressLine(domain.Outcome{Mutant: m, Invalid: true}, 3, 9), "  [3/9] INVALID  a.tf:2  d"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// "==" -> "!=" breaks validate; removing the validation is caught by the suite.
const invalidScript = `if [ "$1" = test ] && { grep -q '!=' v.tf || ! grep -q validation v.tf; }; then exit 1; fi
if [ "$1" = validate ] && grep -q '!=' v.tf; then exit 1; fi`

func TestRunInvalidMutantDoesNotFailTheRun(t *testing.T) {
	module, _, _ := fakeSetup(t, invalidScript)
	var out, errOut strings.Builder
	code := run([]string{"-q", module}, &out, &errOut)
	want := "m: 1/2 mutants killed, 0 declared equivalent, 1 invalid\n  INVALID     v.tf:3  == -> !=\n"
	if code != 0 || out.String() != want {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestRunWarnsEvenWhenQuietIfTheModuleDoesNotValidate(t *testing.T) {
	module, _, _ := fakeSetup(t, survivorScript+"\nif [ \"$1\" = validate ]; then exit 1; fi")
	var out, errOut strings.Builder
	run([]string{"-q", module}, &out, &errOut)
	if n := strings.Count(errOut.String(), "tfmutate: warning: m: does not validate standalone; INVALID detection off\n"); n != 1 {
		t.Errorf("stderr %q", errOut.String())
	}
}

func TestRunDoesNotWarnWhenTheModuleValidates(t *testing.T) {
	module, _, _ := fakeSetup(t, survivorScript)
	var out, errOut strings.Builder
	run([]string{"-q", module}, &out, &errOut)
	if strings.Contains(errOut.String(), "validate") {
		t.Errorf("stderr %q", errOut.String())
	}
}

func TestRenderSortsSurvivedInvalidAndTimeoutByFileThenLine(t *testing.T) {
	r := domain.Report{Module: "m", Outcomes: []domain.Outcome{
		{Mutant: mutantAt("b.tf", 48, "s3")}, {Mutant: mutantAt("b.tf", 45, "s2")},
		{Mutant: mutantAt("a.tf", 89, "s1")}, {Mutant: mutantAt("a.tf", 51, "s0")},
		{Mutant: mutantAt("b.tf", 7, "i1"), Invalid: true}, {Mutant: mutantAt("a.tf", 70, "i0"), Invalid: true},
		{Mutant: mutantAt("c.tf", 9, "t2"), Killed: true, TimedOut: true},
		{Mutant: mutantAt("a.tf", 120, "t1"), Killed: true, TimedOut: true},
		{Mutant: mutantAt("a.tf", 15, "t0"), Killed: true, TimedOut: true},
	}}
	want := "m: 3/9 mutants killed, 0 declared equivalent, 2 invalid, 3 timed out\n" +
		"  SURVIVED    a.tf:51  s0\n  SURVIVED    a.tf:89  s1\n" +
		"  SURVIVED    b.tf:45  s2\n  SURVIVED    b.tf:48  s3\n" +
		"  INVALID     a.tf:70  i0\n  INVALID     b.tf:7  i1\n" +
		"  TIMEOUT     a.tf:15  t0\n  TIMEOUT     a.tf:120  t1\n  TIMEOUT     c.tf:9  t2"
	if got := render(r, false); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// operatorModule is a module with a validation, a security resource and a
// contract-free body, to tell the operators apart in --list.
func operatorModule(t *testing.T, cfg string) string {
	t.Helper()
	module := t.TempDir()
	writeAt(t, filepath.Join(module, "v.tf"), "variable \"a\" {\n  validation {\n    condition = var.a == var.b\n    error_message = \"x\"\n  }\n}\n"+
		"resource \"r\" \"x\" {\n  encrypted = true\n  my_flag = true\n}\n")
	if cfg != "" {
		writeAt(t, filepath.Join(module, ".tfmutate.hcl"), cfg)
	}
	return module
}

func listDescriptions(t *testing.T, module string, args ...string) []string {
	t.Helper()
	var out, errOut strings.Builder
	if code := run(append(append([]string{"--list", "-q"}, args...), module), &out, &errOut); code != 0 {
		t.Fatalf("code %d, err %q", code, errOut.String())
	}
	var got []string
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var m struct{ Description string }
		if line == "" {
			continue
		}
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatal(err)
		}
		got = append(got, m.Description)
	}
	return got
}

func TestRunOperatorBlocks(t *testing.T) {
	t.Run("without blocks only core runs", func(t *testing.T) {
		got := listDescriptions(t, operatorModule(t, ""))
		if !reflect.DeepEqual(got, []string{"remove validation", "== -> !="}) {
			t.Errorf("got %q", got)
		}
	})
	t.Run("number_shift can be turned off", func(t *testing.T) {
		module := operatorModule(t, "operator \"number_shift\" { enabled = false }\n")
		writeAt(t, filepath.Join(module, "w.tf"), "variable \"b\" {\n  validation {\n    condition = var.b > 3\n    error_message = \"x\"\n  }\n}\n")
		for _, d := range listDescriptions(t, module) {
			if strings.HasPrefix(d, "number ") {
				t.Errorf("number_shift still runs: %q", d)
			}
		}
		module = operatorModule(t, "")
		writeAt(t, filepath.Join(module, "w.tf"), "variable \"b\" {\n  validation {\n    condition = var.b > 3\n    error_message = \"x\"\n  }\n}\n")
		if got := listDescriptions(t, module); !slices.Contains(got, "number var.b > 3 -> 4") {
			t.Errorf("number_shift missing by default: %q", got)
		}
	})
	t.Run("a block turns a core operator off and another outside the group on", func(t *testing.T) {
		got := listDescriptions(t, operatorModule(t, `
operator "remove_validation" { enabled = false }
operator "flip_bool" { enabled = true }
`))
		if !reflect.DeepEqual(got, []string{"== -> !=", "flip encrypted"}) {
			t.Errorf("got %q", got)
		}
	})
	t.Run("an empty list leaves the operator with no values", func(t *testing.T) {
		got := listDescriptions(t, operatorModule(t, `
operator "flip_bool" {
  enabled    = true
  attributes = []
}
`))
		if !reflect.DeepEqual(got, []string{"remove validation", "== -> !="}) {
			t.Errorf("got %q", got)
		}
	})
	t.Run("a list replaces and an extra list adds", func(t *testing.T) {
		got := listDescriptions(t, operatorModule(t, `
operator "flip_bool" {
  enabled          = true
  attributes       = ["my_flag"]
  attributes_extra = ["encrypted", "my_flag"]
}
`))
		if !reflect.DeepEqual(got, []string{"remove validation", "== -> !=", "flip encrypted", "flip my_flag"}) {
			t.Errorf("got %q", got)
		}
	})
	t.Run("the flag selects groups and the block still wins", func(t *testing.T) {
		got := listDescriptions(t, operatorModule(t, "operator \"flip_bool\" { enabled = false }\n"),
			"--operators", "security")
		if len(got) != 0 {
			t.Errorf("got %q", got)
		}
	})
	t.Run("an invalid block is a usage error naming file and line", func(t *testing.T) {
		module := operatorModule(t, "\noperator \"nope\" {}\n")
		var out, errOut strings.Builder
		code := run([]string{"--list", "-q", module}, &out, &errOut)
		want := filepath.Join(module, ".tfmutate.hcl") + ":2"
		if code != 2 || !strings.Contains(errOut.String(), want) || !strings.Contains(errOut.String(), "flip_bool") {
			t.Errorf("code %d, err %q", code, errOut.String())
		}
	})
}

func TestRunListOperators(t *testing.T) {
	module := operatorModule(t, `
operator "remove_validation" { enabled = false }
operator "flip_bool" { enabled = true }
`)
	var out, errOut strings.Builder
	if code := run([]string{"--list-operators", "-q", module}, &out, &errOut); code != 0 || errOut.Len() != 0 {
		t.Fatalf("code %d, err %q", code, errOut.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != len(operators.Catalog()) {
		t.Fatalf("got %d lines, want one per catalog operator:\n%s", len(lines), out.String())
	}
	want := map[string]string{
		"remove_validation": "remove_validation core D inactive",
		"compare_swap":      "compare_swap core D active",
		"flip_bool":         "flip_bool security D active",
		"remove_kms":        "remove_kms security D inactive",
	}
	for i, spec := range operators.Catalog() {
		if !strings.HasPrefix(lines[i], spec.Name+" ") {
			t.Errorf("line %d is %q, want the catalog order (%s)", i, lines[i], spec.Name)
		}
		if w, ok := want[spec.Name]; ok && lines[i] != w {
			t.Errorf("got %q, want %q", lines[i], w)
		}
	}
	// It follows the groups of the flag, and needs no tests/ directory or terraform.
	out.Reset()
	if code := run([]string{"--list-operators", "-q", "--operators", "security", module}, &out, &errOut); code != 0 ||
		!strings.Contains(out.String(), "remove_kms security D active\n") ||
		!strings.Contains(out.String(), "compare_swap core D inactive\n") {
		t.Errorf("code %d, out %q", code, out.String())
	}
}

func TestRunLogicGroup(t *testing.T) {
	module := func(cfg string) string {
		m := operatorModule(t, cfg)
		writeAt(t, filepath.Join(m, "l.tf"), "locals {\n  n = var.a ? 1 : 2\n  o = var.a == var.b\n}\n"+
			"data \"r\" \"y\" {\n  depends_on = [r.x]\n}\nresource \"r\" \"z\" {\n  depends_on = [r.x]\n  lifecycle {\n    ignore_changes = [tags]\n  }\n}\n")
		return m
	}
	logic := []string{"ternary swap var.a", "== -> !=", "remove depends_on", "ignore_changes remove tags"}
	count := func(got []string, d string) int {
		n := 0
		for _, g := range got {
			if g == d {
				n++
			}
		}
		return n
	}
	// ignore_changes_removal is opt-in inside the group.
	got := listDescriptions(t, module(""), "--operators", "logic")
	if !slices.Equal(got, logic[:3]) {
		t.Errorf("--operators logic: %q, want %q", got, logic[:3])
	}
	got = listDescriptions(t, module("operator \"ignore_changes_removal\" { enabled = true }\n"), "--operators", "logic")
	if !slices.Equal(got, logic) {
		t.Errorf("--operators logic with ignore_changes_removal: %q, want %q", got, logic)
	}
	if got := listDescriptions(t, module("operator \"ignore_changes_removal\" { enabled = true }\n")); !slices.Contains(got, logic[3]) {
		t.Errorf("ignore_changes_removal enabled alone: %q", got)
	}
	for _, g := range [][]string{listDescriptions(t, module("")), listDescriptions(t, module(""), "--operators", "core,security,tags,contract")} {
		if slices.Contains(g, logic[0]) || slices.Contains(g, logic[2]) || slices.Contains(g, logic[3]) {
			t.Errorf("logic runs without its group: %q", g)
		}
		// Core mutates only the condition, so the one == outside it is logic's.
		if count(g, "== -> !=") != 1 {
			t.Errorf("core output: %q", g)
		}
	}
	var listed, errOut strings.Builder
	if code := run([]string{"--list-operators", module("")}, &listed, &errOut); code != 0 ||
		!strings.Contains(listed.String(), "ternary_swap logic D inactive\n") {
		t.Errorf("default --list-operators: %q %q", listed.String(), errOut.String())
	}
	all := listDescriptions(t, module(""), "--operators", "all")
	if count(all, "== -> !=") != 2 || !slices.Contains(all, logic[0]) {
		t.Errorf("all: %q", all)
	}
	off := listDescriptions(t, module("operator \"ternary_swap\" { enabled = false }\n"), "--operators", "logic")
	if !slices.Equal(off, logic[1:3]) {
		t.Errorf("ternary_swap disabled: %q", off)
	}
	on := listDescriptions(t, module("operator \"ternary_swap\" { enabled = true }\n"))
	if !slices.Contains(on, logic[0]) || slices.Contains(on, logic[2]) {
		t.Errorf("ternary_swap enabled alone: %q", on)
	}
}

func TestRunListOperatorsMarksOptInOperators(t *testing.T) {
	// Every O operator of the catalog prints O; none is active without its block.
	module := operatorModule(t, "")
	var out, errOut strings.Builder
	if code := run([]string{"--list-operators", "--operators", "all", module}, &out, &errOut); code != 0 {
		t.Fatal(errOut.String())
	}
	optIn := 0
	for i, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		spec := operators.Catalog()[i]
		if !spec.OnByDefault {
			optIn++
		}
		kind := map[bool]string{true: "D", false: "O"}[spec.OnByDefault]
		if f := strings.Fields(line); len(f) != 4 || f[2] != kind || f[3] != map[bool]string{true: "active", false: "inactive"}[spec.OnByDefault] {
			t.Errorf("line %q for %+v", line, spec.Name)
		}
	}
	for _, name := range []string{"flip_bool_extended", "aws_value_swap", "open_cidr"} {
		if !strings.Contains(out.String(), name+" security O inactive\n") {
			t.Errorf("%s is not listed as an inactive O operator: %q", name, out.String())
		}
	}
	// The logic operators are D inside a group that is selected here, but one.
	if !strings.Contains(out.String(), "ternary_swap logic D active\n") ||
		!strings.Contains(out.String(), "ignore_changes_removal logic O inactive\n") {
		t.Errorf("logic operators are not listed as expected: %q", out.String())
	}
	for _, name := range []string{"flip_variable_default", "remove_optional_default", "loosen_type"} {
		if !strings.Contains(out.String(), name+" contract O inactive\n") {
			t.Errorf("%s is not listed as an inactive O operator: %q", name, out.String())
		}
	}
	if optIn < 6 {
		t.Errorf("only %d opt-in operators listed", optIn)
	}
}

func TestRunOptInSecurityOperators(t *testing.T) {
	cfgFree := func(cfg string) string {
		module := operatorModule(t, cfg)
		writeAt(t, filepath.Join(module, "s.tf"), "resource \"aws_db_instance\" \"d\" {\n  multi_az = false\n  cidr_blocks = [\"10.0.0.0/8\"]\n  effect = \"Deny\"\n}\n")
		return module
	}
	optIn := []string{"flip multi_az", "cidr_blocks 10.0.0.0/8 -> 0.0.0.0/0", "effect Deny -> Allow"}
	got := listDescriptions(t, cfgFree(""), "--operators", "security")
	for _, d := range optIn {
		if slices.Contains(got, d) {
			t.Errorf("%q runs without its block: %q", d, got)
		}
	}
	got = listDescriptions(t, cfgFree(`
operator "flip_bool_extended" { enabled = true }
operator "aws_value_swap" { enabled = true }
operator "open_cidr" { enabled = true }
`))
	for _, d := range optIn {
		if !slices.Contains(got, d) {
			t.Errorf("%q missing with its block enabled: %q", d, got)
		}
	}
}

func TestRunOptInContractOperators(t *testing.T) {
	module := func(cfg string) string {
		m := operatorModule(t, cfg)
		writeAt(t, filepath.Join(m, "c.tf"), "variable \"flag\" {\n  type    = object({ n = optional(string, \"x\") })\n  default = true\n}\n")
		return m
	}
	optIn := []string{`flip default of variable "flag"`, `remove optional default of "n"`, `loosen type of variable "flag"`}
	got := listDescriptions(t, module(""), "--operators", "contract")
	for _, d := range optIn {
		if slices.Contains(got, d) {
			t.Errorf("%q runs without its block: %q", d, got)
		}
	}
	// Enabled by their block even when contract is not selected.
	got = listDescriptions(t, module(`
operator "flip_variable_default" { enabled = true }
operator "remove_optional_default" { enabled = true }
operator "loosen_type" { enabled = true }
`))
	for _, d := range optIn {
		if !slices.Contains(got, d) {
			t.Errorf("%q missing with its block enabled: %q", d, got)
		}
	}
}

func TestRunDeprecatedSecurityAttributesExtraWarns(t *testing.T) {
	cfg := "security_attributes_extra = [\"my_flag\"]\noperator \"flip_bool\" { enabled = true }\n"
	module := operatorModule(t, cfg)
	const warning = "tfmutate: warning: security_attributes_extra is deprecated; use operator \"flip_bool\""
	var out, errOut strings.Builder
	got := ""
	if code := run([]string{"--list", module}, &out, &errOut); code != 0 {
		t.Fatalf("code %d", code)
	}
	got = errOut.String()
	if strings.Count(got, warning) != 1 {
		t.Errorf("want the warning once, got %q", got)
	}
	// Still works: the alias adds my_flag to the flip list, next to the block.
	if d := listDescriptions(t, module); !reflect.DeepEqual(d,
		[]string{"remove validation", "== -> !=", "flip encrypted", "flip my_flag"}) {
		t.Errorf("got %q", d)
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"--list", "-q", module}, &out, &errOut); code != 0 || errOut.Len() != 0 {
		t.Errorf("-q must silence the warning: code %d, err %q", code, errOut.String())
	}
	// Without the alias there is no warning.
	module = operatorModule(t, "operator \"flip_bool\" { enabled = true }\n")
	errOut.Reset()
	if code := run([]string{"--list", module}, &out, &errOut); code != 0 || strings.Contains(errOut.String(), "deprecated") {
		t.Errorf("code %d, err %q", code, errOut.String())
	}
}

func TestRunDeprecatedAliasDoesNotReenableFlipBool(t *testing.T) {
	module := operatorModule(t, "security_attributes_extra = [\"my_flag\"]\noperator \"flip_bool\" { enabled = false }\n")
	if got := listDescriptions(t, module, "--operators", "security"); len(got) != 0 {
		t.Errorf("got %q, want no mutants", got)
	}
}
