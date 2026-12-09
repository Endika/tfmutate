// Package adapters implements the domain ports against the real world: the
// file system, the terraform binary, git and the equivalents file.
package adapters

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Endika/tfmutate/internal/operators"
)

const testSuffix = ".tftest.hcl"

var runName = regexp.MustCompile(`^run\s+"([^"]+)"`)

func normalizeNewlines(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")) }

// readNormalized reads a file, turning CRLF into LF so the output is the same on every platform.
func readNormalized(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return normalizeNewlines(b), nil
}

// ReadModuleFiles returns {file name: text} of the module's top-level .tf files.
func ReadModuleFiles(module string) (map[string][]byte, error) {
	paths, err := filepath.Glob(filepath.Join(module, "*.tf"))
	if err != nil {
		return nil, err
	}
	return readAll(paths)
}

// ReadModuleTests returns {file name: text} of the module's tests/*.tftest.hcl files.
func ReadModuleTests(module string) (map[string][]byte, error) {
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
}

func runBlocks(src []byte, filename string) ([]runBlock, error) {
	spans, err := operators.BlockSpans(src, filename, "run")
	if err != nil {
		return nil, err
	}
	var blocks []runBlock
	for _, s := range spans {
		name := ""
		if m := runName.FindSubmatch(bytes.TrimLeft(src[s.Start:s.End], " \t")); m != nil {
			name = string(m[1])
		}
		blocks = append(blocks, runBlock{name, s.Start, s.End})
	}
	return blocks, nil
}

// ListTests returns the test identifiers "<file stem>::<run name>".
func ListTests(module string) ([]string, error) {
	paths, err := testFiles(filepath.Join(module, "tests"))
	if err != nil {
		return nil, err
	}
	var ids []string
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
			ids = append(ids, fmt.Sprintf("%s::%s", stem, b.Name))
		}
	}
	return ids, nil
}
