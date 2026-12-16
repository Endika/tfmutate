// Package adapters implements the domain ports against the real world: the
// file system, the terraform binary, git and the equivalents file.
package adapters

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/Endika/tfmutate/internal/domain"
)

const testSuffix = ".tftest.hcl"

func normalizeNewlines(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")) }

// readNormalized reads a file, turning CRLF into LF so the output is the same on every platform.
func readNormalized(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return normalizeNewlines(b), nil
}

// ModuleDir reads a module from its directory on disk.
type ModuleDir struct{}

// Files returns {file name: text} of the module's top-level .tf files.
func (ModuleDir) Files(module string) (map[string][]byte, error) {
	paths, err := filepath.Glob(filepath.Join(module, "*.tf"))
	if err != nil {
		return nil, err
	}
	return readAll(paths)
}

// Tests returns {file name: text} of the module's tests/*.tftest.hcl files.
func (ModuleDir) Tests(module string) (map[string][]byte, error) {
	paths, err := testFiles(filepath.Join(module, "tests"))
	if err != nil {
		return nil, err
	}
	return readAll(paths)
}

// readAll reads the files and returns them by base name.
func readAll(paths []string) (map[string][]byte, error) {
	files := make(map[string][]byte, len(paths))
	for _, p := range paths {
		b, err := readNormalized(p)
		if err != nil {
			return nil, err
		}
		files[filepath.Base(p)] = b
	}
	return files, nil
}

// testFiles lists the module's test files in name order.
func testFiles(dir string) ([]string, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*"+testSuffix))
	if err != nil {
		return nil, err
	}
	slices.Sort(paths)
	return paths, nil
}

// runBlock is a run block of a test file; Name is empty when it has no label.
type runBlock struct {
	Name       string
	Start, End int
	// Refs are the names of the runs this one reads through run.<name>.
	Refs []string
}

// runBlocks returns the top-level run blocks of a test file, ordered by offset.
func runBlocks(src []byte, filename string) ([]runBlock, error) {
	file, diags := hclsyntax.ParseConfig(src, filename, hcl.InitialPos)
	if diags.HasErrors() || file == nil {
		return nil, fmt.Errorf("%s: cannot parse: %w", filename, diags)
	}
	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		return nil, fmt.Errorf("%s: unexpected body type %T", filename, file.Body)
	}
	var blocks []runBlock
	for _, b := range body.Blocks {
		if b.Type != "run" {
			continue
		}
		name := ""
		if len(b.Labels) > 0 {
			name = b.Labels[0]
		}
		blocks = append(blocks, runBlock{name, b.Range().Start.Byte, b.Range().End.Byte, runRefs(b.Body)})
	}
	return blocks, nil
}

// runRefs returns the names of the runs a run body references as run.<name>.
func runRefs(body *hclsyntax.Body) []string {
	var refs []string
	_ = hclsyntax.VisitAll(body, func(n hclsyntax.Node) hcl.Diagnostics {
		t, ok := n.(*hclsyntax.ScopeTraversalExpr)
		if !ok || t.Traversal.RootName() != "run" || len(t.Traversal) < 2 {
			return nil
		}
		if step, ok := t.Traversal[1].(hcl.TraverseAttr); ok && !slices.Contains(refs, step.Name) {
			refs = append(refs, step.Name)
		}
		return nil
	})
	return refs
}

// TestIDs returns the test identifiers "<file stem>::<run name>".
func (ModuleDir) TestIDs(module string) ([]domain.TestID, error) {
	paths, err := testFiles(filepath.Join(module, "tests"))
	if err != nil {
		return nil, err
	}
	var ids []domain.TestID
	for _, p := range paths {
		src, err := readNormalized(p)
		if err != nil {
			return nil, err
		}
		blocks, err := runBlocks(src, filepath.Base(p))
		if err != nil {
			return nil, err
		}
		stem := strings.TrimSuffix(filepath.Base(p), testSuffix)
		for _, b := range blocks {
			if b.Name == "" {
				continue
			}
			ids = append(ids, domain.NewTestID(stem, b.Name))
		}
	}
	return ids, nil
}
