package adapters

import (
	"fmt"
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
	owner := map[string]string{}
	for _, p := range paths {
		owner[p] = p
	}
	for _, p := range paths {
		if err := isolateFile(testsDir, p, owner); err != nil {
			return err
		}
	}
	return nil
}

// isolateFile splits one test file. owner maps every path in the directory to
// the source that produced or holds it, so a name clash is an error and not a
// silent overwrite.
func isolateFile(testsDir, p string, owner map[string]string) error {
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
		target := filepath.Join(testsDir, stem+isolatedSeparator+b.Name+testSuffix)
		if prev, taken := owner[target]; taken && target != p {
			return fmt.Errorf("%s: run %q would be written to %s, which %s already provides",
				filepath.Base(p), b.Name, filepath.Base(target), filepath.Base(prev))
		}
		owner[target] = p
		content := string(header) + "\n" + runWithDependencies(src, blocks, b) + "\n"
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return os.Remove(p)
}

// runWithDependencies returns the text of run b preceded, in file order, by
// every run it reads through run.<name>, directly or transitively: terraform
// only resolves such references to runs of the same file.
func runWithDependencies(src []byte, blocks []runBlock, b runBlock) string {
	needed := map[string]bool{b.Name: true}
	for grew := true; grew; {
		grew = false
		for _, o := range blocks {
			if !needed[o.Name] {
				continue
			}
			for _, r := range o.Refs {
				if !needed[r] {
					needed[r] = true
					grew = true
				}
			}
		}
	}
	var parts []string
	for _, o := range blocks {
		if o.Name != "" && needed[o.Name] {
			parts = append(parts, string(src[o.Start:o.End]))
		}
	}
	return strings.Join(parts, "\n\n")
}
