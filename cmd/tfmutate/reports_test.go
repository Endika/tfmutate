package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Endika/tfmutate/internal/domain"
	"github.com/Endika/tfmutate/internal/report"
)

func TestParseArgsReports(t *testing.T) {
	cfg, err := parseArgs([]string{"--report", "json=a.json", "mod", "--report", "github=-"})
	if err != nil {
		t.Fatal(err)
	}
	want := []reportSpec{{"json", "a.json"}, {"github", "-"}}
	if !reflect.DeepEqual(cfg.Reports, want) {
		t.Errorf("got %+v, want %+v", cfg.Reports, want)
	}
	cfg, err = parseArgs([]string{"--report=junit=d/x=y.xml", "mod"})
	if err != nil || cfg.Reports[0] != (reportSpec{"junit", "d/x=y.xml"}) {
		t.Errorf("got %+v, %v", cfg.Reports, err)
	}
}

func TestParseArgsReportErrors(t *testing.T) {
	for argv, want := range map[string]string{
		"yaml=a.yaml": "unknown format",
		"json":        "FORMAT=PATH",
		"json=":       "empty path",
		"=a.json":     "unknown format",
	} {
		_, err := parseArgs([]string{"--report", argv, "mod"})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", argv, err, want)
		}
	}
	_, err := parseArgs([]string{"--report", "json=a", "--report", "sarif=a", "mod"})
	if err == nil || !strings.Contains(err.Error(), "used twice") {
		t.Errorf("duplicate path: got %v", err)
	}
	_, err = parseArgs([]string{"--report", "json=r/a.json", "--report", "sarif=./r/a.json", "mod"})
	if err == nil || !strings.Contains(err.Error(), "used twice") {
		t.Errorf("paths that differ only in spelling: got %v", err)
	}
}

func TestParseArgsReportsMayShareStdout(t *testing.T) {
	cfg, err := parseArgs([]string{"--report", "json=-", "--report", "github=-", "mod"})
	if err != nil || len(cfg.Reports) != 2 {
		t.Errorf("got %+v, %v", cfg.Reports, err)
	}
}

func TestRunUsageErrorInReportFlagRunsNothing(t *testing.T) {
	module, _, tmp := fakeSetup(t, survivorScript)
	var out, errOut strings.Builder
	code := run([]string{"-q", "--report", "pdf=x", module}, &out, &errOut)
	if code != 2 || out.String() != "" || !strings.Contains(errOut.String(), "unknown format") {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
	assertNoScratch(t, tmp)
}

func TestRunWritesReportsAndKeepsTextAndExitCode(t *testing.T) {
	_, tree, _ := fakeSetup(t, survivorScript)
	t.Chdir(tree)
	dest := filepath.Join("out", "r.json")
	var out, errOut strings.Builder
	code := run([]string{"-q", "--report", "json=" + dest, "--report", "github=-", "m"}, &out, &errOut)
	text := "m: 1/2 mutants killed, 0 declared equivalent\n  SURVIVED    v.tf:3  == -> !=\n"
	annotation := "::error file=m/v.tf,line=3,title=Surviving mutant::== -> !=\n"
	if code != 1 || out.String() != text+annotation {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
	}
	b, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Passed  bool
		Modules []struct {
			Counts map[string]int
		}
	}
	if err := json.Unmarshal(b, &doc); err != nil || len(doc.Modules) != 1 {
		t.Fatalf("%v %s", err, b)
	}
	if c := doc.Modules[0].Counts; doc.Passed || c["survived"] != 1 || c["total"] != 2 {
		t.Errorf("report %s", b)
	}
}

func TestRunReportWriteErrorExitsTwo(t *testing.T) {
	module, tree, _ := fakeSetup(t, survivorScript)
	blocker := filepath.Join(tree, "file")
	writeAt(t, blocker, "x")
	var out, errOut strings.Builder
	code := run([]string{"-q", "--report", "json=" + filepath.Join(blocker, "r.json"), module}, &out, &errOut)
	if code != 2 || !strings.Contains(errOut.String(), "tfmutate: report:") {
		t.Errorf("code %d, err %q", code, errOut.String())
	}
}

func TestReportModuleMakesTheModuleRelativeToTheWorkingDirectory(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"./examples/basic/":                     "examples/basic",
		filepath.Join(cwd, "examples", "basic"): "examples/basic",
		cwd:                                     ".",
		filepath.Dir(cwd):                       filepath.Dir(cwd),
	}
	for arg, want := range cases {
		if got := reportModule(arg, domain.Report{Module: "x"}); got.Dir != filepath.ToSlash(want) ||
			got.Report.Module != "x" {
			t.Errorf("%q: got %+v, want dir %q", arg, got, want)
		}
	}
}

func TestWriteReportsWritesEveryStdoutReportAndTheFilesAfterThem(t *testing.T) {
	file := filepath.Join(t.TempDir(), "r.json")
	specs := []reportSpec{{"github", stdoutPath}, {"markdown", stdoutPath}, {"json", file}}
	var out strings.Builder
	if err := writeReports(specs, sampleModules(), report.Options{}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "::error ") || !strings.Contains(out.String(), "## tfmutate: m") {
		t.Errorf("stdout %q", out.String())
	}
	if _, err := os.Stat(file); err != nil {
		t.Error(err)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestWriteReportsFailsWhenStdoutFails(t *testing.T) {
	specs := []reportSpec{{"github", stdoutPath}}
	if err := writeReports(specs, sampleModules(), report.Options{}, failingWriter{}); err == nil {
		t.Fatal("expected the stdout error")
	}
}

func sampleModules() []report.Module {
	survivor := domain.Outcome{Mutant: domain.Mutant{File: "main.tf", Line: 3, Description: "remove validation"}}
	return []report.Module{{Report: domain.Report{Module: "m", Outcomes: []domain.Outcome{survivor}}, Dir: "m"}}
}
