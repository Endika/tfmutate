package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A module whose v.tf says "# strict" kills every mutant; any other survives
// the == -> != mutation (see survivorScript).
const strictScript = `if [ "$1" = test ]; then
  grep -q validation v.tf || exit 1
  if grep -q '# strict' v.tf && grep -q '!=' v.tf; then exit 1; fi
fi`

const (
	survivorText = "m: 1/2 mutants killed, 0 declared equivalent\n  SURVIVED    v.tf:3  == -> !=\n"
	cleanText    = "sub/m: 2/2 mutants killed, 0 declared equivalent\n"
)

// addStrictModule adds <tree>/<rel> with the same files as fakeSetup's module,
// but one that kills every mutant.
func addStrictModule(t *testing.T, tree, rel string) {
	t.Helper()
	dir := filepath.Join(tree, filepath.FromSlash(rel))
	writeAt(t, filepath.Join(dir, "v.tf"),
		"variable \"a\" {\n  validation {\n    condition = var.a == var.b\n    error_message = \"x\"\n  }\n}\n# strict\n")
	writeAt(t, filepath.Join(dir, "tests", "t.tftest.hcl"), "run \"x\" {\n  command = plan\n}\n")
}

func TestRunSeveralModulesReportsEachInOrderWithDistinctHeaders(t *testing.T) {
	_, tree, _ := fakeSetup(t, strictScript)
	addStrictModule(t, tree, "sub/m")
	t.Chdir(tree)
	var out, errOut strings.Builder
	code := run([]string{"-q", "m", "sub/m"}, &out, &errOut)
	if want := survivorText + "\n" + cleanText; code != 1 || out.String() != want {
		t.Errorf("code %d, out %q, want %q, err %q", code, out.String(), want, errOut.String())
	}
}

func TestRunSeveralModulesAllCleanExitsZero(t *testing.T) {
	_, tree, _ := fakeSetup(t, strictScript)
	addStrictModule(t, tree, "sub/m")
	addStrictModule(t, tree, "other")
	t.Chdir(tree)
	var out, errOut strings.Builder
	if code := run([]string{"-q", "other", "sub/m"}, &out, &errOut); code != 0 {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestRunFailingModuleDoesNotStopTheOthers(t *testing.T) {
	_, tree, _ := fakeSetup(t, strictScript)
	writeAt(t, filepath.Join(tree, "bad", "main.tf"), "")
	t.Chdir(tree)
	var out, errOut strings.Builder
	code := run([]string{"-q", "bad", "m"}, &out, &errOut)
	if code != 2 || out.String() != survivorText ||
		!strings.Contains(errOut.String(), "tfmutate: bad: no tests/ directory") {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestRunMissingDirectoryAmongSeveralStillRunsTheRest(t *testing.T) {
	_, tree, _ := fakeSetup(t, strictScript)
	t.Chdir(tree)
	var out, errOut strings.Builder
	code := run([]string{"-q", "nope", "m"}, &out, &errOut)
	if code != 2 || out.String() != survivorText || !strings.Contains(errOut.String(), "nope: not a directory") {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

type jsonDoc struct {
	Passed  bool
	Modules []struct {
		Counts map[string]int
	}
}

func readJSONReport(t *testing.T, path string) jsonDoc {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc jsonDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	return doc
}

func TestRunReportCoversEveryModuleThatCompleted(t *testing.T) {
	_, tree, _ := fakeSetup(t, strictScript)
	addStrictModule(t, tree, "sub/m")
	writeAt(t, filepath.Join(tree, "bad", "main.tf"), "")
	t.Chdir(tree)
	dest := filepath.Join(tree, "r.json")
	var out, errOut strings.Builder
	code := run([]string{"-q", "--report", "json=" + dest, "m", "bad", "sub/m"}, &out, &errOut)
	if code != 2 {
		t.Fatalf("code %d, err %q", code, errOut.String())
	}
	doc := readJSONReport(t, dest)
	if len(doc.Modules) != 2 || doc.Passed ||
		doc.Modules[0].Counts["survived"] != 1 || doc.Modules[1].Counts["survived"] != 0 ||
		doc.Modules[1].Counts["total"] != 2 {
		t.Errorf("report %+v", doc)
	}
}

func TestRunListTagsEveryLineWithItsModule(t *testing.T) {
	_, tree, _ := fakeSetup(t, strictScript)
	addStrictModule(t, tree, "sub/m")
	t.Chdir(tree)
	var out, errOut strings.Builder
	if code := run([]string{"--list", "-q", "m", "sub/m"}, &out, &errOut); code != 0 {
		t.Fatalf("code %d, err %q", code, errOut.String())
	}
	var modules []string
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var rec struct{ Module, File string }
		if err := json.Unmarshal([]byte(line), &rec); err != nil || rec.File != "v.tf" {
			t.Fatalf("line %q: %v", line, err)
		}
		modules = append(modules, rec.Module)
	}
	if want := []string{"m", "m", "sub/m", "sub/m"}; !reflect.DeepEqual(modules, want) {
		t.Errorf("modules %v, want %v", modules, want)
	}
}

func TestRunFilesWithSeveralModulesIsAUsageError(t *testing.T) {
	_, tree, _ := fakeSetup(t, strictScript)
	addStrictModule(t, tree, "sub/m")
	t.Chdir(tree)
	var out, errOut strings.Builder
	code := run([]string{"--files", "v.tf", "m", "sub/m"}, &out, &errOut)
	if code != 2 || out.Len() != 0 || !strings.Contains(errOut.String(), "--files") {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestRunBadOperatorsIsOneUsageErrorForAllModules(t *testing.T) {
	_, tree, _ := fakeSetup(t, strictScript)
	addStrictModule(t, tree, "sub/m")
	t.Chdir(tree)
	var out, errOut strings.Builder
	code := run([]string{"--operators", "bogus", "m", "sub/m"}, &out, &errOut)
	if code != 2 || out.Len() != 0 || strings.Count(errOut.String(), `unknown operator group "bogus"`) != 1 {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestRunBadOperatorsEnvIsAUsageError(t *testing.T) {
	module, _, _ := fakeSetup(t, strictScript)
	t.Setenv("TFMUTATE_OPERATORS", "bogus")
	var out, errOut strings.Builder
	code := run([]string{module}, &out, &errOut)
	if code != 2 || !strings.Contains(errOut.String(), "TFMUTATE_OPERATORS: unknown operator group") {
		t.Errorf("code %d, err %q", code, errOut.String())
	}
}

func TestRunConfigOperatorListWithCommaIsAnErrorWithPosition(t *testing.T) {
	module, tree, _ := fakeSetup(t, strictScript)
	writeAt(t, filepath.Join(tree, ".tfmutate.hcl"), "operators = [\"core,security\"]\n")
	var out, errOut strings.Builder
	code := run([]string{module}, &out, &errOut)
	if code != 2 || !strings.Contains(errOut.String(), ".tfmutate.hcl:1: operators: \"core,security\" must be one group name") {
		t.Errorf("code %d, err %q", code, errOut.String())
	}
}

func TestRunListOperatorsWithSeveralModulesIsAUsageError(t *testing.T) {
	_, tree, _ := fakeSetup(t, strictScript)
	addStrictModule(t, tree, "sub/m")
	t.Chdir(tree)
	var out, errOut strings.Builder
	code := run([]string{"--list-operators", "m", "sub/m"}, &out, &errOut)
	if code != 2 || out.Len() != 0 || !strings.Contains(errOut.String(), "--list-operators") {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestRunSameModuleTwiceRunsOnceAndKeepsTheSingleModuleOutput(t *testing.T) {
	module, tree, _ := fakeSetup(t, strictScript)
	t.Chdir(tree)
	var out, errOut strings.Builder
	code := run([]string{"-q", "m", module, "./m/"}, &out, &errOut)
	if code != 1 || out.String() != survivorText {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestRunRecursiveFindsTheModulesUnderTheRoot(t *testing.T) {
	_, tree, _ := fakeSetup(t, strictScript)
	addStrictModule(t, tree, "sub/m")
	addStrictModule(t, tree, ".hidden/m")
	t.Chdir(tree)
	var out, errOut strings.Builder
	code := run([]string{"-q", "-r", "."}, &out, &errOut)
	if want := survivorText + "\n" + cleanText; code != 1 || out.String() != want {
		t.Errorf("code %d, out %q, want %q, err %q", code, out.String(), want, errOut.String())
	}
}

func TestRunWritesNoReportWhenNoModuleCompleted(t *testing.T) {
	tree := t.TempDir()
	writeAt(t, filepath.Join(tree, "bad", "main.tf"), "")
	dest := filepath.Join(tree, "r.json")
	var out, errOut strings.Builder
	if code := run([]string{"-q", "--report", "json=" + dest, filepath.Join(tree, "bad")}, &out, &errOut); code != 2 {
		t.Fatalf("code %d, err %q", code, errOut.String())
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Errorf("report written without any completed module: %v", err)
	}
}

func TestRunRecursiveWithoutModulesIsAnError(t *testing.T) {
	root := t.TempDir()
	var out, errOut strings.Builder
	code := run([]string{"-r", root}, &out, &errOut)
	if code != 2 || out.Len() != 0 || !strings.Contains(errOut.String(), "no module") {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestRunInterruptStopsTheRemainingModules(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "runs")
	_, tree, tmp := fakeSetup(t, `if [ "$1" = test ]; then
  echo x >> `+counter+`
  i=0; while [ $i -lt 100 ]; do sleep 0.1; i=$((i+1)); done
fi`)
	addStrictModule(t, tree, "sub/m")
	t.Chdir(tree)
	go func() {
		for i := 0; i < 200; i++ {
			if _, err := os.Stat(counter); err == nil {
				_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	var out, errOut strings.Builder
	code := run([]string{"-q", "m", "sub/m"}, &out, &errOut)
	b, _ := os.ReadFile(counter)
	if code != 130 || strings.Count(string(b), "x") != 1 || out.Len() != 0 {
		t.Errorf("code %d, terraform test runs %d, out %q, err %q", code, strings.Count(string(b), "x"), out.String(), errOut.String())
	}
	assertNoScratch(t, tmp)
}

func TestRunSharedConfigIsAnnouncedOnce(t *testing.T) {
	_, tree, _ := fakeSetup(t, strictScript)
	addStrictModule(t, tree, "sub/m")
	writeAt(t, filepath.Join(tree, ".tfmutate.hcl"), "timeout = \"5m\"\n")
	t.Chdir(tree)
	var out, errOut strings.Builder
	run([]string{"--list", "m", "sub/m"}, &out, &errOut)
	if n := strings.Count(errOut.String(), "using config"); n != 1 {
		t.Errorf("announced %d times: %q", n, errOut.String())
	}
}

func TestRunEachModuleUsesItsOwnConfig(t *testing.T) {
	_, tree, _ := fakeSetup(t, strictScript)
	writeAt(t, filepath.Join(tree, "sub", "m", "v.tf"), "variable \"a\" {\n  validation {\n    condition = var.a == var.b\n    error_message = \"x\"\n  }\n}\n")
	writeAt(t, filepath.Join(tree, "sub", "m", "tests", "t.tftest.hcl"), "run \"x\" {\n  command = plan\n}\n")
	writeAt(t, filepath.Join(tree, "sub", ".tfmutate.hcl"), "equivalents = \"eq.txt\"\n")
	writeAt(t, filepath.Join(tree, "sub", "eq.txt"), "m | v.tf | == -> != | condition = var.a == var.b\n")
	t.Chdir(tree)
	var out, errOut strings.Builder
	code := run([]string{"-q", "--no-cache", "m", "sub/m"}, &out, &errOut)
	want := survivorText + "\nsub/m: 1/2 mutants killed, 1 declared equivalent\n"
	if code != 1 || out.String() != want {
		t.Errorf("code %d, out %q, want %q, err %q", code, out.String(), want, errOut.String())
	}
}

func TestParseArgsAcceptsSeveralModulesAndRecursive(t *testing.T) {
	cfg, err := parseArgs([]string{"-r", "a", "--since", "x", "b"})
	if err != nil || !cfg.Recursive || !reflect.DeepEqual(cfg.Modules, []string{"a", "b"}) {
		t.Errorf("%+v, %v", cfg, err)
	}
	cfg, err = parseArgs([]string{"--recursive", "a"})
	if err != nil || !cfg.Recursive {
		t.Errorf("%+v, %v", cfg, err)
	}
}

func TestRecursiveRunWithRealTerraformReportsEveryModule(t *testing.T) {
	if _, err := exec.LookPath("terraform"); err != nil {
		t.Skip("terraform is not installed")
	}
	root := t.TempDir()
	copyTree(t, filepath.Join("..", "..", "examples", "basic"), filepath.Join(root, "basic"))
	copyTree(t, filepath.Join("..", "..", "internal", "adapters", "testdata", "sibling-module"),
		filepath.Join(root, "sibling"))
	t.Chdir(root)
	var out, errOut strings.Builder
	code := run([]string{"-q", "--cache", t.TempDir(), "-r", "."}, &out, &errOut)
	if code != 0 && code != 1 {
		t.Fatalf("code %d, err %q", code, errOut.String())
	}
	for _, header := range []string{"\nbasic: ", "sibling/app: "} {
		if !strings.Contains("\n"+out.String(), header) {
			t.Errorf("no header %q in %q", strings.TrimSpace(header), out.String())
		}
	}
}

func copyTree(t *testing.T, from, to string) {
	t.Helper()
	if out, err := exec.Command("cp", "-r", from, to).CombinedOutput(); err != nil {
		t.Fatalf("cp: %v: %s", err, out)
	}
}
