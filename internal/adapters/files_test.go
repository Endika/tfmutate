package adapters

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Endika/tfmutate/internal/domain"
)

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestModuleDirFilesNormalizesCRLF(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "main.tf"), "a = 1\r\nb = 2\r\n")
	writeFile(t, filepath.Join(dir, "vars.tf"), "x\n")
	writeFile(t, filepath.Join(dir, "notes.md"), "no")
	writeFile(t, filepath.Join(dir, "sub", "deep.tf"), "no")

	got, err := ModuleDir{}.Files(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]byte{"main.tf": []byte("a = 1\nb = 2\n"), "vars.tf": []byte("x\n")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestModuleDirTestIDs(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "tests", "b.tftest.hcl"), "run \"two\" {\n}\n")
	writeFile(t, filepath.Join(dir, "tests", "c.tftest.hcl"), "run {\n}\n\nrun \"x\" {\n}\n")
	writeFile(t, filepath.Join(dir, "tests", "a.tftest.hcl"),
		"variables {\n  x = 1\n}\n\nrun \"one\" {\n  command = plan\n}\n\n# run \"commented\" {\n# }\n\nrun \"three\" {\n}\r\n")
	writeFile(t, filepath.Join(dir, "tests", "ignored.txt"), "run \"no\" {\n}\n")

	got, err := ModuleDir{}.TestIDs(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.TestID{"a::one", "a::three", "b::two", "c::x"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestModuleDirTestIDsWithoutTestsDir(t *testing.T) {
	got, err := ModuleDir{}.TestIDs(t.TempDir())
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestModuleDirTestIDsReportsParseErrors(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "tests", "a.tftest.hcl"), "run \"x\" {\n")
	if _, err := (ModuleDir{}).TestIDs(dir); err == nil {
		t.Fatal("expected an error")
	}
}

func TestModuleDirTests(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "tests", "a.tftest.hcl"), "run \"x\" {\r\n}\r\n")
	writeFile(t, filepath.Join(dir, "tests", "notes.md"), "no")
	writeFile(t, filepath.Join(dir, "tests", "sub", "deep.tftest.hcl"), "no")
	writeFile(t, filepath.Join(dir, "top.tftest.hcl"), "no")
	got, err := ModuleDir{}.Tests(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string][]byte{"a.tftest.hcl": []byte("run \"x\" {\n}\n")}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if none, err := (ModuleDir{}).Tests(t.TempDir()); err != nil || len(none) != 0 {
		t.Errorf("no tests dir: %v, %v", none, err)
	}
}
