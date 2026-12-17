package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Endika/tfmutate/internal/domain"
	"github.com/Endika/tfmutate/internal/operators"
)

const survivorModuleFiles = "variable \"a\" {\n  validation {\n    condition = var.a == var.b\n    error_message = \"x\"\n  }\n}\n"

// addSurvivorModule adds <tree>/<rel> with the same files as fakeSetup's module.
func addSurvivorModule(t *testing.T, tree, rel string) {
	t.Helper()
	dir := filepath.Join(tree, filepath.FromSlash(rel))
	writeAt(t, filepath.Join(dir, "v.tf"), survivorModuleFiles)
	writeAt(t, filepath.Join(dir, "tests", "t.tftest.hcl"), "run \"x\" {\n  command = plan\n}\n")
}

// The survivor module kills 1 of 2 mutants: its score is exactly 50.
func runModule(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut strings.Builder
	code = run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestRunFailUnderPassesAtTheScore(t *testing.T) {
	module, _, _ := fakeSetup(t, survivorScript)
	code, out, errOut := runModule(t, "-q", "--fail-under", "50", module)
	want := "m: 1/2 mutants killed, 0 declared equivalent, score 50.0% (fail under 50%)\n  SURVIVED    v.tf:3  == -> !=\n"
	if code != 0 || out != want {
		t.Errorf("code %d, out %q, err %q", code, out, errOut)
	}
}

func TestRunFailUnderFailsJustAboveTheScore(t *testing.T) {
	module, _, _ := fakeSetup(t, survivorScript)
	code, out, _ := runModule(t, "-q", "--fail-under", "50.5", module)
	if code != 1 || !strings.Contains(out, "score 50.0% (fail under 50.5%)") {
		t.Errorf("code %d, out %q", code, out)
	}
}

func TestRunFailUnderZeroPassesWithSurvivors(t *testing.T) {
	module, _, _ := fakeSetup(t, survivorScript)
	if code, out, _ := runModule(t, "-q", "--fail-under", "0", module); code != 0 || !strings.Contains(out, "SURVIVED") {
		t.Errorf("code %d, out %q", code, out)
	}
}

func TestRunWithoutThresholdTheHeaderHasNoScore(t *testing.T) {
	module, _, _ := fakeSetup(t, survivorScript)
	code, out, _ := runModule(t, "-q", module)
	if code != 1 || strings.Contains(out, "score") {
		t.Errorf("code %d, out %q", code, out)
	}
}

func TestRunFailUnderFromConfigFile(t *testing.T) {
	module, tree, _ := fakeSetup(t, survivorScript)
	writeAt(t, filepath.Join(tree, ".tfmutate.hcl"), "fail_under = 40\n")
	code, out, _ := runModule(t, "-q", module)
	if code != 0 || !strings.Contains(out, "score 50.0% (fail under 40%)") {
		t.Errorf("code %d, out %q", code, out)
	}
}

func TestRunFailUnderFlagBeatsConfigFile(t *testing.T) {
	module, tree, _ := fakeSetup(t, survivorScript)
	writeAt(t, filepath.Join(tree, ".tfmutate.hcl"), "fail_under = 40\n")
	if code, out, _ := runModule(t, "-q", "--fail-under", "90", module); code != 1 || !strings.Contains(out, "fail under 90%") {
		t.Errorf("a stricter flag must fail: code %d, out %q", code, out)
	}
	writeAt(t, filepath.Join(tree, ".tfmutate.hcl"), "fail_under = 90\n")
	if code, _, _ := runModule(t, "-q", "--fail-under", "0", module); code != 0 {
		t.Errorf("an explicit 0 must beat the file: code %d", code)
	}
}

func TestRunFailUnderOutOfRangeIsAUsageError(t *testing.T) {
	module, tree, _ := fakeSetup(t, survivorScript)
	for _, v := range []string{"101", "-1", "NaN", "x"} {
		if code, _, errOut := runModule(t, "-q", "--fail-under="+v, module); code != 2 || !strings.Contains(errOut, "fail-under") {
			t.Errorf("--fail-under=%s: code %d, err %q", v, code, errOut)
		}
	}
	if code, _, errOut := runModule(t, "-q", "--fail-under=100", module); code != 1 {
		t.Errorf("--fail-under=100 is in range: code %d, err %q", code, errOut)
	}
	writeAt(t, filepath.Join(tree, ".tfmutate.hcl"), "fail_under = 150\n")
	if code, _, errOut := runModule(t, "-q", module); code != 2 || !strings.Contains(errOut, ".tfmutate.hcl:1") {
		t.Errorf("config: code %d, err %q", code, errOut)
	}
}

func TestRunEachModuleIsHeldToItsOwnThreshold(t *testing.T) {
	module, tree, _ := fakeSetup(t, survivorScript)
	addSurvivorModule(t, tree, "m2")
	writeAt(t, filepath.Join(module, ".tfmutate.hcl"), "fail_under = 40\n")
	writeAt(t, filepath.Join(tree, "m2", ".tfmutate.hcl"), "fail_under = 60\n")
	t.Chdir(tree)
	code, out, _ := runModule(t, "-q", "m", "m2")
	if code != 1 || !strings.Contains(out, "m: 1/2 mutants killed, 0 declared equivalent, score 50.0% (fail under 40%)") ||
		!strings.Contains(out, "m2: 1/2 mutants killed, 0 declared equivalent, score 50.0% (fail under 60%)") {
		t.Errorf("code %d, out %q", code, out)
	}
	writeAt(t, filepath.Join(tree, "m2", ".tfmutate.hcl"), "fail_under = 50\n")
	if code, _, _ := runModule(t, "-q", "m", "m2"); code != 0 {
		t.Errorf("both reach their threshold: code %d", code)
	}
}

func TestRunJSONReportCarriesScoreAndThreshold(t *testing.T) {
	module, tree, _ := fakeSetup(t, survivorScript)
	path := filepath.Join(tree, "out.json")
	read := func() (doc struct {
		Passed  bool
		Modules []struct {
			Passed    bool
			Score     float64
			FailUnder *float64 `json:"fail_under"`
		}
	}) {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	runModule(t, "-q", "--fail-under", "50", "--report", "json="+path, module)
	if d := read(); !d.Passed || !d.Modules[0].Passed || d.Modules[0].Score != 50 ||
		d.Modules[0].FailUnder == nil || *d.Modules[0].FailUnder != 50 {
		t.Errorf("at threshold: %+v", d)
	}
	runModule(t, "-q", "--fail-under", "51", "--report", "json="+path, module)
	if d := read(); d.Passed || d.Modules[0].Passed {
		t.Errorf("above the score: %+v", d)
	}
	runModule(t, "-q", "--report", "json="+path, module)
	if d := read(); d.Passed || d.Modules[0].FailUnder != nil || d.Modules[0].Score != 50 {
		t.Errorf("no threshold: %+v", d)
	}
}

func lookupFrom(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := env[k]; return v, ok }
}

func TestParseArgsEnvAppliesEveryKind(t *testing.T) {
	env := map[string]string{
		"TFMUTATE_SINCE": "origin/main", "TFMUTATE_FILES": "a.tf,b.tf", "TFMUTATE_JOBS": "4",
		"TFMUTATE_MATRIX": "true", "TFMUTATE_QUIET": "1", "TFMUTATE_EQUIVALENTS": "eq.txt",
		"TFMUTATE_TIMEOUT": "30s", "TFMUTATE_OPERATORS": "security", "TFMUTATE_CACHE": "/c",
		"TFMUTATE_REPORT": "json=a.json,junit=b.xml", "TFMUTATE_RECURSIVE": "T", "TFMUTATE_FAIL_UNDER": "72.5",
	}
	got, err := parseArgsEnv([]string{"mod"}, lookupFrom(env))
	if err != nil {
		t.Fatal(err)
	}
	want := config{
		Modules: []string{"mod"}, Since: "origin/main", Files: []string{"a.tf", "b.tf"}, Jobs: 4,
		Matrix: true, Quiet: true, Recursive: true, Equivalents: "eq.txt", EquivalentsSet: true,
		Timeout: 30 * time.Second, TimeoutSet: true, Groups: []operators.Group{operators.GroupSecurity},
		CacheDir: "/c", FailUnder: 72.5, FailUnderSet: true,
		Reports: []reportSpec{{"json", "a.json"}, {"junit", "b.xml"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	got, err = parseArgsEnv([]string{"mod"}, lookupFrom(map[string]string{"TFMUTATE_NO_CACHE": "true"}))
	if err != nil || !got.NoCache {
		t.Errorf("TFMUTATE_NO_CACHE: %+v %v", got, err)
	}
}

func TestParseArgsEnvFlagWins(t *testing.T) {
	env := lookupFrom(map[string]string{
		"TFMUTATE_JOBS": "4", "TFMUTATE_QUIET": "true", "TFMUTATE_TIMEOUT": "1m", "TFMUTATE_FAIL_UNDER": "90",
		"TFMUTATE_REPORT": "json=env.json", "TFMUTATE_SINCE": "env", "TFMUTATE_RECURSIVE": "true",
	})
	got, err := parseArgsEnv([]string{"-j", "2", "--quiet=false", "--timeout", "0", "--fail-under", "10",
		"--report", "junit=flag.xml", "--since", "", "mod"}, env)
	if err != nil {
		t.Fatal(err)
	}
	if got.Jobs != 2 || got.Quiet || got.Timeout != 0 || got.FailUnder != 10 || got.Since != "" ||
		!reflect.DeepEqual(got.Reports, []reportSpec{{"junit", "flag.xml"}}) || !got.Recursive {
		t.Errorf("flags must win, short aliases included: %+v", got)
	}
	if got, _ = parseArgsEnv([]string{"-r", "mod"}, lookupFrom(map[string]string{"TFMUTATE_RECURSIVE": "false"})); !got.Recursive {
		t.Error("-r must beat TFMUTATE_RECURSIVE=false")
	}
}

func TestParseArgsEnvInvalidNamesTheVariable(t *testing.T) {
	for name, value := range map[string]string{
		"TFMUTATE_JOBS": "many", "TFMUTATE_MATRIX": "maybe", "TFMUTATE_TIMEOUT": "soon",
		"TFMUTATE_FAIL_UNDER": "101", "TFMUTATE_REPORT": "json", "TFMUTATE_QUIET": "2",
	} {
		_, err := parseArgsEnv([]string{"mod"}, lookupFrom(map[string]string{name: value}))
		if err == nil || !strings.HasPrefix(err.Error(), name+": ") {
			t.Errorf("%s=%s: got %v", name, value, err)
		}
	}
	_, err := parseArgsEnv([]string{"mod"}, lookupFrom(map[string]string{"TFMUTATE_TIMEOUT": "-1s"}))
	if err == nil || !strings.HasPrefix(err.Error(), "TFMUTATE_TIMEOUT: ") {
		t.Errorf("negative timeout: %v", err)
	}
}

func TestParseArgsEnvEmptyCountsAsUnset(t *testing.T) {
	got, err := parseArgsEnv([]string{"mod"}, lookupFrom(map[string]string{"TFMUTATE_FAIL_UNDER": "", "TFMUTATE_JOBS": ""}))
	if err != nil || got.FailUnderSet || got.Jobs != 1 {
		t.Errorf("%+v %v", got, err)
	}
}

func TestParseArgsEnvIgnoresVariablesOutsideTheAllowlist(t *testing.T) {
	env := lookupFrom(map[string]string{
		"TFMUTATE_VERSION": "1.2.0", "TFMUTATE_MODULES": "x", "TFMUTATE_ARGS": "--bogus",
		"TFMUTATE_LIST": "true", "TFMUTATE_LIST_OPERATORS": "true", "TFMUTATE_FOO": "1",
	})
	got, err := parseArgsEnv([]string{"mod"}, env)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version || got.List || got.ListOperators || !reflect.DeepEqual(got.Modules, []string{"mod"}) {
		t.Errorf("%+v", got)
	}
}

func TestRunTfmutateVersionVariableDoesNotPrintTheVersion(t *testing.T) {
	module, _, _ := fakeSetup(t, survivorScript)
	t.Setenv("TFMUTATE_VERSION", "1.2.0")
	t.Setenv("TFMUTATE_MODULES", "x")
	code, out, _ := runModule(t, "-q", module)
	if code != 1 || strings.Contains(out, "tfmutate ") || !strings.Contains(out, "SURVIVED") {
		t.Errorf("code %d, out %q", code, out)
	}
}

func TestRunEnvFailUnderBetweenFlagAndConfig(t *testing.T) {
	module, tree, _ := fakeSetup(t, survivorScript)
	writeAt(t, filepath.Join(tree, ".tfmutate.hcl"), "fail_under = 90\n")
	t.Setenv("TFMUTATE_FAIL_UNDER", "40")
	if code, out, _ := runModule(t, "-q", module); code != 0 || !strings.Contains(out, "fail under 40%") {
		t.Errorf("env must beat the file: code %d, out %q", code, out)
	}
	if code, out, _ := runModule(t, "-q", "--fail-under", "95", module); code != 1 || !strings.Contains(out, "fail under 95%") {
		t.Errorf("flag must beat env: code %d, out %q", code, out)
	}
}

func TestRunEnvTimeoutBeatsConfigFile(t *testing.T) {
	// The file allows 1ns; the variable lifts the limit, so nothing times out.
	module, tree, _ := fakeSetup(t, survivorScript)
	writeAt(t, filepath.Join(tree, ".tfmutate.hcl"), "timeout = \"1ns\"\n")
	t.Setenv("TFMUTATE_TIMEOUT", "0")
	if code, out, _ := runModule(t, "-q", module); code != 1 || strings.Contains(out, "TIMEOUT") {
		t.Errorf("code %d, out %q", code, out)
	}
}

func TestRunInvalidEnvIsAUsageError(t *testing.T) {
	module, _, _ := fakeSetup(t, survivorScript)
	t.Setenv("TFMUTATE_JOBS", "many")
	if code, _, errOut := runModule(t, "-q", module); code != 2 || !strings.Contains(errOut, "TFMUTATE_JOBS: ") {
		t.Errorf("code %d, err %q", code, errOut)
	}
}

func TestHeaderNeverRoundsTheScoreUpToTheThreshold(t *testing.T) {
	r := domain.Report{Module: "m", Outcomes: []domain.Outcome{
		{Mutant: domain.Mutant{File: "a.tf", Line: 1}, Killed: true},
		{Mutant: domain.Mutant{File: "a.tf", Line: 2}, Killed: true},
		{Mutant: domain.Mutant{File: "a.tf", Line: 3}},
	}}
	failUnder := 66.7
	got := renderAs(r, "m", false, &failUnder)
	if !strings.Contains(got, "score 66.6% (fail under 66.7%)") {
		t.Errorf("got %q", got)
	}
}

func TestParseArgsEnvCacheFlagOverridesBothVariables(t *testing.T) {
	both := map[string]string{"TFMUTATE_CACHE": "/x", "TFMUTATE_NO_CACHE": "true"}
	if _, err := parseArgsEnv([]string{"mod"}, lookupFrom(both)); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Errorf("both variables alone must stay exclusive: %v", err)
	}
	got, err := parseArgsEnv([]string{"--no-cache", "mod"}, lookupFrom(map[string]string{"TFMUTATE_CACHE": "/x"}))
	if err != nil || !got.NoCache || got.CacheDir != "" {
		t.Errorf("--no-cache over TFMUTATE_CACHE: %+v %v", got, err)
	}
	got, err = parseArgsEnv([]string{"--cache", "/y", "mod"}, lookupFrom(map[string]string{"TFMUTATE_NO_CACHE": "true"}))
	if err != nil || got.NoCache || got.CacheDir != "/y" {
		t.Errorf("--cache over TFMUTATE_NO_CACHE: %+v %v", got, err)
	}
	got, err = parseArgsEnv([]string{"--cache", "/y", "mod"}, lookupFrom(both))
	if err != nil || got.NoCache || got.CacheDir != "/y" {
		t.Errorf("--cache over both variables: %+v %v", got, err)
	}
}
