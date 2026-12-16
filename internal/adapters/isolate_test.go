package adapters

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

func TestIsolateRunsOneFilePerRunWithSharedHeader(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "x.tftest.hcl"), "variables {\n  a = 1\n}\n\nrun \"one\" {\n}\n\nrun \"two\" {\n}\n")
	writeFile(t, filepath.Join(dir, "other.txt"), "untouched")

	if err := IsolateRuns(dir); err != nil {
		t.Fatal(err)
	}
	want := []string{"other.txt", "x__one.tftest.hcl", "x__two.tftest.hcl"}
	if got := dirNames(t, dir); !reflect.DeepEqual(got, want) {
		t.Fatalf("files: got %v, want %v", got, want)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "x__two.tftest.hcl"))
	header := "variables {\n  a = 1\n}\n\n" + "\n\n" + "\n"
	if exp := header + "\n" + "run \"two\" {\n}" + "\n"; string(got) != exp {
		t.Fatalf("got %q, want %q", got, exp)
	}
	one, _ := os.ReadFile(filepath.Join(dir, "x__one.tftest.hcl"))
	if exp := header + "\n" + "run \"one\" {\n}" + "\n"; string(one) != exp {
		t.Fatalf("got %q, want %q", one, exp)
	}
}

func TestIsolateRunsKeepsIndentedBlockAndIgnoresMissingDir(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "y.tftest.hcl"), "run \"only\" {\n  assert {\n    condition = true\n  }\n}\n")
	if err := IsolateRuns(dir); err != nil {
		t.Fatal(err)
	}
	if got := dirNames(t, dir); !reflect.DeepEqual(got, []string{"y__only.tftest.hcl"}) {
		t.Fatal(got)
	}
	if err := IsolateRuns(filepath.Join(dir, "missing")); err != nil {
		t.Fatal(err)
	}
}

func TestIsolateRunsFileWithoutRunsIsRemoved(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "z.tftest.hcl"), "variables {\n}\n")
	if err := IsolateRuns(dir); err != nil {
		t.Fatal(err)
	}
	// The original is deleted regardless; there is nothing to run in it.
	if got := dirNames(t, dir); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestIsolateRunsNormalizesCRLF(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "w.tftest.hcl"), "run \"a\" {\r\n}\r\n")
	if err := IsolateRuns(dir); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "w__a.tftest.hcl"))
	if string(got) != "\n\nrun \"a\" {\n}\n" {
		t.Fatalf("%q", got)
	}
}

func TestIsolateRunsStripsUnlabelledRunFromHeader(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.tftest.hcl"), "run {\n}\nrun \"x\" {\n}\n")
	if err := IsolateRuns(dir); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "a__x.tftest.hcl"))
	if want := "\n\n\nrun \"x\" {\n}\n"; string(got) != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func isolatedText(t *testing.T, src, name string) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "c.tftest.hcl"), src)
	if err := IsolateRuns(dir); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestIsolateRunsKeepsRunsReferencedDirectlyAndTransitively(t *testing.T) {
	src := "run \"a\" {\n  variables { n = 1 }\n}\n\n" +
		"run \"b\" {\n  variables { n = run.a.out }\n}\n\n" +
		"run \"c\" {\n  assert {\n    condition = run.b.out == 1\n    error_message = \"x\"\n  }\n}\n\n" +
		"run \"d\" {\n}\n"
	got := isolatedText(t, src, "c__c.tftest.hcl")
	ia, ib, ic := strings.Index(got, `run "a"`), strings.Index(got, `run "b"`), strings.Index(got, `run "c"`)
	if ia < 0 || ib < ia || ic < ib || strings.Contains(got, `run "d"`) {
		t.Fatalf("want a, b, c in order and no d, got %q", got)
	}
}

func TestIsolateRunsOrdersDependenciesByFileNotByReference(t *testing.T) {
	src := "run \"a\" {\n}\n\nrun \"b\" {\n}\n\nrun \"c\" {\n  variables { x = run.b.o + run.a.o }\n}\n"
	got := isolatedText(t, src, "c__c.tftest.hcl")
	if ia, ib := strings.Index(got, `run "a"`), strings.Index(got, `run "b"`); ia < 0 || ib < ia {
		t.Fatalf("got %q", got)
	}
}

func TestIsolateRunsWithoutReferencesIsUnchanged(t *testing.T) {
	got := isolatedText(t, "run \"a\" {\n}\n\nrun \"b\" {\n  variables { x = var.run }\n}\n", "c__b.tftest.hcl")
	if exp := "\n\n\n\n" + "run \"b\" {\n  variables { x = var.run }\n}" + "\n"; got != exp {
		t.Fatalf("got %q, want %q", got, exp)
	}
}

func TestIsolateRunsRejectsNameCollisions(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.tftest.hcl"), "run \"b\" {\n}\n")
	writeFile(t, filepath.Join(dir, "a__b.tftest.hcl"), "run \"x\" {\n}\n")
	err := IsolateRuns(dir)
	if err == nil || !strings.Contains(err.Error(), "a.tftest.hcl") || !strings.Contains(err.Error(), "a__b.tftest.hcl") {
		t.Fatalf("got %v", err)
	}
}
