package adapters

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func fingerprint(t *testing.T, dir string) string {
	t.Helper()
	h, err := TreeFingerprint{}.Fingerprint(dir)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestFingerprintChangesWithRelevantFiles(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"main.tf":             "a",
		"tests/x.tftest.hcl":  "run \"x\" {}",
		".terraform.lock.hcl": "lock",
		"modules/sub/main.tf": "sub",
	})
	base := fingerprint(t, dir)
	if fingerprint(t, dir) != base {
		t.Fatal("not stable")
	}
	for name, edit := range map[string]func(){
		"test edited":   func() { writeTree(t, dir, map[string]string{"tests/x.tftest.hcl": "run \"y\" {}"}) },
		"lock edited":   func() { writeTree(t, dir, map[string]string{".terraform.lock.hcl": "lock2"}) },
		"tf edited":     func() { writeTree(t, dir, map[string]string{"main.tf": "b"}) },
		"file added":    func() { writeTree(t, dir, map[string]string{"new.tf": ""}) },
		"nested edited": func() { writeTree(t, dir, map[string]string{"modules/sub/main.tf": "sub2"}) },
	} {
		before := fingerprint(t, dir)
		edit()
		if fingerprint(t, dir) == before {
			t.Errorf("%s: fingerprint unchanged", name)
		}
	}
	if fingerprint(t, dir) == base {
		t.Error("unexpected equality with the original tree")
	}
}

func TestFingerprintChangesOnRename(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"a.tf": "same"})
	before := fingerprint(t, dir)
	if err := os.Rename(filepath.Join(dir, "a.tf"), filepath.Join(dir, "b.tf")); err != nil {
		t.Fatal(err)
	}
	if fingerprint(t, dir) == before {
		t.Error("a rename must change the fingerprint")
	}
}

func TestFingerprintSeparatesPathFromContent(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	writeTree(t, a, map[string]string{"ab.tf": "c"})
	writeTree(t, b, map[string]string{"a.tf": "bc"})
	if fingerprint(t, a) == fingerprint(t, b) {
		t.Error("path/content boundary is ambiguous")
	}
}

func TestFingerprintIgnoresTerraformDirAndState(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"main.tf": "a"})
	before := fingerprint(t, dir)
	writeTree(t, dir, map[string]string{
		".terraform/providers/x":              "binary",
		".terraform/terraform.tfstate":        "{}",
		"modules/sub/.terraform/modules.json": "{}",
		"terraform.tfstate":                   "{}",
		"terraform.tfstate.backup":            "{}",
		".terraform.tfstate.lock.info":        "{}",
	})
	if fingerprint(t, dir) != before {
		t.Error("ignored files changed the fingerprint")
	}
	writeTree(t, dir, map[string]string{".terraform/providers/x": "other"})
	if fingerprint(t, dir) != before {
		t.Error("editing .terraform/ changed the fingerprint")
	}
}

func TestFingerprintNormalisesCRLF(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	writeTree(t, a, map[string]string{"main.tf": "x\ny\n"})
	writeTree(t, b, map[string]string{"main.tf": "x\r\ny\r\n"})
	if fingerprint(t, a) != fingerprint(t, b) {
		t.Error("CRLF changed the fingerprint")
	}
}

func TestFingerprintFollowsSymlinkedModuleRoot(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"real/main.tf": "a"})
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "real"), link); err != nil {
		t.Fatal(err)
	}
	if fingerprint(t, link) != fingerprint(t, filepath.Join(dir, "real")) {
		t.Error("a symlinked module root hashes differently")
	}
}

func TestFingerprintSymlinkedFileCountsByContent(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	writeTree(t, outside, map[string]string{"shared.tf": "one"})
	writeTree(t, dir, map[string]string{"main.tf": "a"})
	if err := os.Symlink(filepath.Join(outside, "shared.tf"), filepath.Join(dir, "alias.tf")); err != nil {
		t.Fatal(err)
	}
	before := fingerprint(t, dir)
	writeTree(t, outside, map[string]string{"shared.tf": "two"})
	if fingerprint(t, dir) == before {
		t.Error("editing the file a symlink points at must change the fingerprint")
	}
}

func TestFingerprintDanglingSymlinkCountsByTarget(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"main.tf": "a"})
	link := filepath.Join(dir, "alias.tf")
	if err := os.Symlink("one.tf", link); err != nil {
		t.Fatal(err)
	}
	before := fingerprint(t, dir)
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("two.tf", link); err != nil {
		t.Fatal(err)
	}
	if fingerprint(t, dir) == before {
		t.Error("retargeted dangling symlink not noticed")
	}
}

func TestFingerprintSkipsFIFOs(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"main.tf": "a"})
	before := fingerprint(t, dir)
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if fingerprint(t, dir) != before { // would block forever if it were read
		t.Error("a FIFO changed the fingerprint")
	}
}

func TestFingerprintCoversLocalModulesOutsideTheDirectory(t *testing.T) {
	tree := t.TempDir()
	writeTree(t, tree, map[string]string{
		"app/main.tf":         "module \"s\" {\n  source = \"../sib\"\n}\nmodule \"in\" {\n  source = \"./modules/in\"\n}\nmodule \"reg\" {\n  source = \"hashicorp/x/aws\"\n}\n",
		"app/modules/in/m.tf": "module \"far\" {\n  source = \"../../../deep\"\n}\n",
		"sib/main.tf":         "module \"n\" {\n  source = \"./nested\"\n}\n",
		"sib/nested/n.tf":     "x",
		"deep/d.tf":           "d",
		"unrelated/u.tf":      "u",
	})
	app := filepath.Join(tree, "app")
	for _, file := range []string{"sib/main.tf", "sib/nested/n.tf", "deep/d.tf"} {
		before := fingerprint(t, app)
		writeTree(t, tree, map[string]string{file: "changed " + file})
		if fingerprint(t, app) == before {
			t.Errorf("editing %s did not change the fingerprint", file)
		}
	}
	before := fingerprint(t, app)
	writeTree(t, tree, map[string]string{"unrelated/u.tf": "changed"})
	if fingerprint(t, app) != before {
		t.Error("an unreferenced sibling changed the fingerprint")
	}
}

func TestFingerprintLocalModuleCyclesTerminate(t *testing.T) {
	tree := t.TempDir()
	writeTree(t, tree, map[string]string{
		"a/main.tf": "module \"b\" {\n  source = \"../b\"\n}\n",
		"b/main.tf": "module \"a\" {\n  source = \"../a\"\n}\nmodule \"self\" {\n  source = \"../b\"\n}\n",
	})
	before := fingerprint(t, filepath.Join(tree, "a"))
	writeTree(t, tree, map[string]string{"b/main.tf": "changed"})
	if fingerprint(t, filepath.Join(tree, "a")) == before {
		t.Error("dependency edit not noticed")
	}
}

func TestFingerprintSkipsUselessModuleBlocksAndStillFindsRealOnes(t *testing.T) {
	tree := t.TempDir()
	writeTree(t, tree, map[string]string{
		"a/b_bad.tf": "module {{{",
		"a/c_other.tf": "variable \"v\" {}\nmodule \"nosrc\" {}\nmodule \"var\" {\n  source = var.p\n}\n" +
			"module \"null\" {\n  source = null\n}\nmodule \"num\" {\n  source = 5\n}\nmodule \"reg\" {\n  source = \"hashicorp/x/aws\"\n}\n" +
			"module \"git\" {\n  source = \"git::https://example.com/x.git\"\n}\nmodule \"real2\" {\n  source = \"../real2\"\n}\n",
		"a/z.tf":      "module \"gone\" {\n  source = \"../gone\"\n}\nmodule \"real\" {\n  source = \"../real\"\n}\n",
		"real/r.tf":   "r",
		"real2/r.tf":  "r",
		"hashicorp/x": "unreferenced",
	})
	if err := os.Symlink("missing.tf", filepath.Join(tree, "a", "a_dangling.tf")); err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(tree, "a")
	before := fingerprint(t, app)
	for _, dep := range []string{"real", "real2"} {
		writeTree(t, tree, map[string]string{dep + "/r.tf": "changed"})
		if fingerprint(t, app) == before {
			t.Errorf("local module %s was not tracked", dep)
		}
		before = fingerprint(t, app)
	}
}

func TestFingerprintInsideAndOutsideLocalSources(t *testing.T) {
	tree := t.TempDir()
	writeTree(t, tree, map[string]string{
		"a/main.tf": "module \"up\" {\n  source = \"../up\"\n}\n",
		"up/u.tf":   "u",
	})
	app := filepath.Join(tree, "a")
	before := fingerprint(t, app)
	writeTree(t, tree, map[string]string{"up/u.tf": "u2"})
	if fingerprint(t, app) == before {
		t.Error("../ source not tracked")
	}
	// ./ sources are inside the module and tracked by the walk itself.
	writeTree(t, tree, map[string]string{"a/main.tf": "module \"in\" {\n  source = \"./in\"\n}\n", "a/in/i.tf": "i"})
	before = fingerprint(t, app)
	writeTree(t, tree, map[string]string{"a/in/i.tf": "i2"})
	if fingerprint(t, app) == before {
		t.Error("./ source not tracked")
	}
}

func TestFingerprintMissingModuleIsAnError(t *testing.T) {
	if _, err := (TreeFingerprint{}).Fingerprint(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Error("expected an error")
	}
}

func TestTerraformVersion(t *testing.T) {
	good := fakeTerraform(t, `[ "$1 $2" = "version -json" ] && echo '{"terraform_version":"1.9.8","platform":"linux_amd64"}'`)
	if v, err := (TerraformVersion{Terraform{Bin: good}}).Version(context.Background()); err != nil || v != "1.9.8" {
		t.Errorf("got %q, %v", v, err)
	}
	for name, body := range map[string]string{
		"non-zero exit": `echo boom; exit 3`,
		"not json":      `echo Terraform v1.9.8`,
		"no field":      `echo '{"platform":"x"}'`,
	} {
		if _, err := (TerraformVersion{Terraform{Bin: fakeTerraform(t, body)}}).Version(context.Background()); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if _, err := (TerraformVersion{Terraform{Bin: filepath.Join(t.TempDir(), "nope")}}).Version(context.Background()); err == nil {
		t.Error("missing binary: expected an error")
	}
}

// *.tf.json files are not mutated, but they are Terraform configuration: they
// are part of the fingerprint.
func TestFingerprintCoversTfJSONFiles(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"main.tf": "a", "extra.tf.json": `{"variable":{"a":{}}}`})
	before := fingerprint(t, dir)
	writeTree(t, dir, map[string]string{"extra.tf.json": `{"variable":{"b":{}}}`})
	if fingerprint(t, dir) == before {
		t.Error("editing a .tf.json file left the fingerprint unchanged")
	}
}

func TestFingerprintIgnoresGitMetadata(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"main.tf": "a"})
	before := fingerprint(t, dir)
	writeTree(t, dir, map[string]string{
		".git/HEAD":        "ref: refs/heads/main",
		".git/index":       "one",
		"modules/sub/.git": "gitdir: ../../.git/modules/sub",
	})
	if fingerprint(t, dir) != before {
		t.Error("git metadata changed the fingerprint")
	}
	writeTree(t, dir, map[string]string{".git/index": "two"})
	if fingerprint(t, dir) != before {
		t.Error("a new commit changed the fingerprint")
	}
}
