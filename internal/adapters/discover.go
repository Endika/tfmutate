package adapters

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// FindModules returns, sorted, every directory under root (root included)
// that holds a tests/ directory with at least one *.tftest.hcl file. Hidden
// directories (.git, .terraform, ...) are not searched.
func FindModules(root string) ([]string, error) {
	var modules []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		if path != root && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		if d.Name() == "tests" && path != root && isModule(filepath.Dir(path)) {
			return filepath.SkipDir
		}
		if isModule(path) {
			modules = append(modules, path)
		}
		return nil
	})
	return modules, err
}

func isModule(dir string) bool {
	entries, err := os.ReadDir(filepath.Join(dir, "tests"))
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".tftest.hcl") {
			return true
		}
	}
	return false
}
