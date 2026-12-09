package adapters

import (
	"os"
	"path/filepath"
	"strings"
)

const isolatedSeparator = "__"

// IsolateRuns rewrites each test file as one file per run (shared header plus
// one run). terraform test skips the remaining runs of a file after one fails,
// which would hide which tests detect a mutant. Only for a scratch copy.
func IsolateRuns(testsDir string) error {
	paths, err := testFiles(testsDir)
	if err != nil {
		return err
	}
	for _, p := range paths {
		src, err := readNormalized(p)
		if err != nil {
			return err
		}
		blocks, err := runBlocks(src, filepath.Base(p))
		if err != nil {
			return err
		}
		// Every run span leaves the header, labelled or not. An unlabelled
		// run stays in it; Terraform rejects such files anyway.
		var header []byte
		last := 0
		for _, b := range blocks {
			header = append(header, src[last:b.Start]...)
			last = b.End
		}
		header = append(header, src[last:]...)
		stem := strings.TrimSuffix(filepath.Base(p), testSuffix)
		for _, b := range blocks {
			if b.Name == "" {
				continue
			}
			content := string(header) + "\n" + string(src[b.Start:b.End]) + "\n"
			target := filepath.Join(testsDir, stem+isolatedSeparator+b.Name+testSuffix)
			if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
				return err
			}
		}
		if err := os.Remove(p); err != nil {
			return err
		}
	}
	return nil
}
