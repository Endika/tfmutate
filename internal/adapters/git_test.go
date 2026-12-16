package adapters

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.email=a@b", "-c", "user.name=n", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func gitRepo(t *testing.T) (repo, module string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	repo = t.TempDir()
	module = filepath.Join(repo, "modules", "m")
	git(t, repo, "init", "-q")
	writeFile(t, filepath.Join(module, "main.tf"), "a\nb\nc\n")
	writeFile(t, filepath.Join(module, "tests", "t.tftest.hcl"), "x\n")
	writeFile(t, filepath.Join(repo, "modules", "other", "main.tf"), "o\n")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "init")
	return repo, module
}

func TestGitChangeDetectorReportsChangedLines(t *testing.T) {
	repo, module := gitRepo(t)
	writeFile(t, filepath.Join(module, "main.tf"), "a\nB\nc\nd\n")
	writeFile(t, filepath.Join(repo, "modules", "other", "main.tf"), "changed\n")

	lines, all, err := GitChangeDetector{}.ChangedLines(module, "HEAD")
	if err != nil || all {
		t.Fatalf("all=%v err=%v", all, err)
	}
	want := map[string]map[int]bool{"main.tf": {2: true, 4: true}}
	if !reflect.DeepEqual(lines, want) {
		t.Fatalf("got %v, want %v", lines, want)
	}
}

func TestGitChangeDetectorAllWhenTestsChange(t *testing.T) {
	_, module := gitRepo(t)
	writeFile(t, filepath.Join(module, "tests", "t.tftest.hcl"), "y\n")
	_, all, err := GitChangeDetector{}.ChangedLines(module, "HEAD")
	if err != nil || !all {
		t.Fatalf("all=%v err=%v", all, err)
	}
}

func TestGitChangeDetectorResolvesSymlinkedModule(t *testing.T) {
	repo, module := gitRepo(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(module, link); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(module, "main.tf"), "A\nb\nc\n")
	lines, _, err := GitChangeDetector{}.ChangedLines(link, "HEAD")
	if err != nil || !reflect.DeepEqual(lines, map[string]map[int]bool{"main.tf": {1: true}}) {
		t.Fatalf("%v %v (repo %s)", lines, err, repo)
	}
}

func TestGitChangeDetectorErrors(t *testing.T) {
	_, module := gitRepo(t)
	if _, _, err := (GitChangeDetector{}).ChangedLines(module, "no-such-ref"); err == nil {
		t.Fatal("unknown ref must fail")
	}
	if _, _, err := (GitChangeDetector{}).ChangedLines(module, "--output=/tmp/x"); err == nil {
		t.Fatal("option-like ref must fail")
	}
	if _, _, err := (GitChangeDetector{}).ChangedLines(t.TempDir(), "HEAD"); err == nil {
		t.Fatal("not a repo must fail")
	}
}

func rootModuleRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	repo := t.TempDir()
	git(t, repo, "init", "-q")
	writeFile(t, filepath.Join(repo, "main.tf"), "a\nb\nc\n")
	writeFile(t, filepath.Join(repo, "tests", "t.tftest.hcl"), "x\n")
	writeFile(t, filepath.Join(repo, "modules", "child", "main.tf"), "x\n")
	writeFile(t, filepath.Join(repo, "modules", "child", "tests", "c.tftest.hcl"), "x\n")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "init")
	return repo
}

func TestGitChangeDetectorAllWhenTestsOfARootModuleChange(t *testing.T) {
	repo := rootModuleRepo(t)
	writeFile(t, filepath.Join(repo, "tests", "t.tftest.hcl"), "y\n")
	_, all, err := GitChangeDetector{}.ChangedLines(repo, "HEAD")
	if err != nil || !all {
		t.Fatalf("all=%v err=%v", all, err)
	}
}

func TestGitChangeDetectorIgnoresTestsOfNestedModules(t *testing.T) {
	repo := rootModuleRepo(t)
	writeFile(t, filepath.Join(repo, "modules", "child", "tests", "c.tftest.hcl"), "y\n")
	_, all, err := GitChangeDetector{}.ChangedLines(repo, "HEAD")
	if err != nil || all {
		t.Fatalf("all=%v err=%v", all, err)
	}
}

func TestGitChangeDetectorIgnoresSameNamedFilesOfNestedModules(t *testing.T) {
	repo := rootModuleRepo(t)
	writeFile(t, filepath.Join(repo, "modules", "child", "main.tf"), "x\ny\n")
	lines, all, err := GitChangeDetector{}.ChangedLines(repo, "HEAD")
	if err != nil || all || len(lines) != 0 {
		t.Fatalf("lines=%v all=%v err=%v", lines, all, err)
	}
}
