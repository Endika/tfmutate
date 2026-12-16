package adapters

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

// TreeFingerprint hashes the relative paths and contents of every file of a
// module directory that can change a verdict: tests, the provider lock file and
// `*.tf.json` files included, `.terraform/`, `.git` and the state files excluded. CRLF
// is normalised so the hash is the same on every platform. Local modules the
// module calls through a `./` or `../` source are covered too, recursively,
// wherever they live, even outside the module's repository; registry and git
// sources are pinned by the source string itself.
//
// The mutation workspace copies those local modules too, with their layout
// relative to the module. The `source` of `run` blocks in tests and paths read
// with `file("../x")` are not followed.
//
// Note: .terraform.lock.hcl is usually gitignored. Without one, providers are
// re-resolved on every init and a new provider release is not part of the
// fingerprint.
type TreeFingerprint struct{}

func skipFile(name string) bool {
	return name == ".git" || name == ".terraform.tfstate.lock.info" ||
		strings.Contains(name, ".tfstate")
}

// skipDir reports whether a directory holds nothing a verdict depends on:
// provider plugins, or git metadata that changes with every commit.
func skipDir(name string) bool { return name == ".terraform" || name == ".git" }

// Fingerprint returns the hex sha256 of the module tree and of the local
// modules it depends on.
func (TreeFingerprint) Fingerprint(module string) (string, error) {
	root, err := filepath.EvalSymlinks(module)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	if err := hashTree(h, root, root, ""); err != nil {
		return "", err
	}
	deps, err := localDependencies(root)
	if err != nil {
		return "", err
	}
	for _, dep := range deps {
		rel, err := filepath.Rel(root, dep)
		if err != nil {
			return "", err
		}
		if err := hashTree(h, dep, dep, "dep:"+filepath.ToSlash(rel)+"/"); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// hashTree feeds h with the label-prefixed relative path and the content hash
// of every relevant file under dir.
func hashTree(h hash.Hash, dir, root, label string) error {
	add := func(s string) { _, _ = h.Write([]byte(strconv.Itoa(len(s)) + ":" + s)) }
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if skipFile(d.Name()) {
			return nil
		}
		isLink := d.Type()&fs.ModeSymlink != 0
		if !isLink && !d.Type().IsRegular() { // FIFOs, sockets: nothing to read
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		content, err := readNormalized(p)
		if err != nil {
			if !isLink {
				return err
			}
			// A dangling link or one to a directory: the target is all there is.
			target, lerr := os.Readlink(p)
			if lerr != nil {
				return lerr
			}
			content = []byte("symlink:" + target)
		}
		add(label + filepath.ToSlash(rel))
		sum := sha256.Sum256(content)
		add(string(sum[:]))
		return nil
	})
}

// localDependencies returns, sorted, every directory reachable from root
// (excluded) through local module sources, following them transitively.
func localDependencies(root string) ([]string, error) {
	seen := map[string]bool{root: true}
	queue := []string{root}
	var found []string
	for len(queue) > 0 {
		dir := queue[0]
		queue = queue[1:]
		sources, err := localSources(dir)
		if err != nil {
			return nil, err
		}
		for _, src := range sources {
			target, err := filepath.EvalSymlinks(filepath.Join(dir, src))
			if err != nil {
				continue // a missing module makes terraform fail, not the cache
			}
			if !seen[target] {
				seen[target] = true
				found = append(found, target)
				queue = append(queue, target)
			}
		}
	}
	slices.Sort(found)
	return found, nil
}

// localSources returns the literal ./ or ../ sources of the module blocks of
// the top-level .tf files of dir. Files that do not parse are still hashed as
// content; terraform will reject them.
func localSources(dir string) ([]string, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.tf"))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range paths {
		src, err := readNormalized(p)
		if err != nil { // a dangling link: hashTree has it covered
			continue
		}
		// Even a file with syntax errors yields the blocks parsed so far.
		f, _ := hclsyntax.ParseConfig(src, p, hcl.InitialPos)
		// hclsyntax.ParseConfig always returns a *hclsyntax.Body.
		for _, b := range f.Body.(*hclsyntax.Body).Blocks {
			attr := b.Body.Attributes["source"]
			if b.Type != "module" || attr == nil {
				continue
			}
			var source string // a variable, null or a non-string fails to decode
			if gohcl.DecodeExpression(attr.Expr, nil, &source).HasErrors() {
				continue
			}
			if strings.HasPrefix(source, "./") || strings.HasPrefix(source, "../") {
				out = append(out, source)
			}
		}
	}
	return out, nil
}

// TerraformVersion reports the terraform version through `terraform version -json`.
type TerraformVersion struct{ Terraform Terraform }

// Version returns the terraform_version field.
func (v TerraformVersion) Version(ctx context.Context) (string, error) {
	code, out, err := v.Terraform.Run(ctx, "", "version", "-json")
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", fmt.Errorf("terraform version exited with status %d: %s",
			code, strings.TrimSpace(string(out)))
	}
	var info struct {
		Version string `json:"terraform_version"`
	}
	if err := json.Unmarshal(out, &info); err != nil || info.Version == "" {
		return "", fmt.Errorf("cannot read terraform_version from %q", strings.TrimSpace(string(out)))
	}
	return info.Version, nil
}
