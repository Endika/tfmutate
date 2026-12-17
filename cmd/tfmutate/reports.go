package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Endika/tfmutate/internal/domain"
	"github.com/Endika/tfmutate/internal/report"
)

// stdoutPath as a --report path writes the report to stdout.
const stdoutPath = "-"

// reportSpec is one --report FORMAT=PATH.
type reportSpec struct{ Format, Path string }

// reportFlag collects the repeatable --report flag.
type reportFlag struct{ specs *[]reportSpec }

func (f reportFlag) String() string { return "" }

func (f reportFlag) Set(v string) error {
	format, path, ok := strings.Cut(v, "=")
	switch {
	case !ok:
		return fmt.Errorf("--report %q: want FORMAT=PATH", v)
	case !report.Known(format):
		return fmt.Errorf("--report: unknown format %q (want one of %s)",
			format, strings.Join(report.Formats(), ", "))
	case path == "":
		return fmt.Errorf("--report %s: empty path", format)
	}
	for _, s := range *f.specs {
		if path != stdoutPath && filepath.Clean(s.Path) == filepath.Clean(path) {
			return fmt.Errorf("--report: path %q is used twice", path)
		}
	}
	*f.specs = append(*f.specs, reportSpec{format, path})
	return nil
}

// reportModule places a module report as CI sees it: relative to the working
// directory when the module lies inside it, otherwise as given.
func reportModule(moduleArg string, r domain.Report) report.Module {
	dir := filepath.Clean(moduleArg)
	if filepath.IsAbs(dir) {
		if cwd, err := os.Getwd(); err == nil {
			if rel, err := filepath.Rel(cwd, dir); err == nil && rel != ".." &&
				!strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				dir = rel
			}
		}
	}
	return report.Module{Report: r, Dir: filepath.ToSlash(dir)}
}

// writeReports renders every requested report; the ones for stdout come after
// the text report already printed there.
func writeReports(
	specs []reportSpec, mods []report.Module, opts report.Options, stdout io.Writer,
) error {
	for _, s := range specs {
		data, err := report.Render(s.Format, mods, opts)
		if err != nil {
			return err
		}
		if s.Path == stdoutPath {
			if _, err := stdout.Write(data); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(s.Path), 0o750); err != nil {
			return err
		}
		if err := os.WriteFile(s.Path, data, 0o644); err != nil { //nolint:gosec // read by other CI tools
			return err
		}
	}
	return nil
}
