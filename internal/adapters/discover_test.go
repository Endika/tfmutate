package adapters

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func touch(t *testing.T, root string, rel ...string) {
	t.Helper()
	for _, r := range rel {
		p := filepath.Join(root, filepath.FromSlash(r))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFindModulesWalksNestedModulesSorted(t *testing.T) {
	root := t.TempDir()
	touch(t, root,
		"z/tests/a.tftest.hcl",
		"a/tests/a.tftest.hcl",
		"a/inner/deep/tests/b.tftest.hcl",
		"a/tests/sub/c.tftest.hcl",
		"plain/main.tf")
	got, err := FindModules(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(root, "a"),
		filepath.Join(root, "a", "inner", "deep"),
		filepath.Join(root, "z"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestFindModulesIncludesTheRootItself(t *testing.T) {
	root := t.TempDir()
	touch(t, root, "tests/a.tftest.hcl", "child/tests/b.tftest.hcl")
	got, err := FindModules(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{root, filepath.Join(root, "child")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestFindModulesSkipsHiddenDirectories(t *testing.T) {
	root := t.TempDir()
	touch(t, root,
		".terraform/modules/x/tests/a.tftest.hcl",
		".git/x/tests/a.tftest.hcl",
		".hidden/tests/a.tftest.hcl",
		"ok/tests/a.tftest.hcl")
	got, err := FindModules(root)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{filepath.Join(root, "ok")}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestFindModulesNeedsATestFile(t *testing.T) {
	root := t.TempDir()
	touch(t, root, "a/tests/readme.md", "b/tests/x.tftest.hcl.bak", "c/main.tf")
	if err := os.MkdirAll(filepath.Join(root, "d", "tests", "dir.tftest.hcl"), 0o750); err != nil {
		t.Fatal(err)
	}
	got, err := FindModules(root)
	if err != nil || len(got) != 0 {
		t.Errorf("got %v, %v; want no module", got, err)
	}
}

func TestFindModulesMissingRootIsAnError(t *testing.T) {
	if _, err := FindModules(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Error("want an error")
	}
}

func TestFindModulesDoesNotLookInsideAModulesTests(t *testing.T) {
	root := t.TempDir()
	touch(t, root, "m/tests/a.tftest.hcl", "m/tests/fixture/tests/b.tftest.hcl")
	got, err := FindModules(root)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{filepath.Join(root, "m")}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
