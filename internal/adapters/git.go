package adapters

import (
	"bytes"
	"fmt"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var hunk = regexp.MustCompile(`^@@ -\S+ \+(\d+)(?:,(\d+))? @@`)

// ParseChangedLines returns {file name: added or modified line numbers} from a
// -U0 diff. A file whose hunks only delete lines is present with no lines.
func ParseChangedLines(diff []byte) map[string]map[int]bool {
	lines := map[string]map[int]bool{}
	current := ""
	for _, row := range strings.Split(string(diff), "\n") {
		row = strings.TrimSuffix(row, "\r")
		if strings.HasPrefix(row, "+++ ") {
			current = ""
			if row != "+++ /dev/null" && len(row) > 6 {
				current = path.Base(row[6:])
			}
			continue
		}
		m := hunk.FindStringSubmatch(row)
		if m == nil || current == "" {
			continue
		}
		start, _ := strconv.Atoi(m[1])
		count := 1
		if m[2] != "" {
			count, _ = strconv.Atoi(m[2])
		}
		if lines[current] == nil {
			lines[current] = map[int]bool{}
		}
		for n := start; n < start+count; n++ {
			lines[current][n] = true
		}
	}
	return lines
}

// GitChangeDetector reports the lines changed since a git reference.
type GitChangeDetector struct{}

// ChangedLines returns the changed lines of the module's .tf files; all is
// true when a test file changed, so every mutant must be re-checked.
func (GitChangeDetector) ChangedLines(module, since string) (map[string]map[int]bool, bool, error) {
	if strings.HasPrefix(since, "-") {
		return nil, false, fmt.Errorf("invalid git reference %q", since)
	}
	abs, err := filepath.Abs(module)
	if err != nil {
		return nil, false, err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, false, err
	}
	top, err := runGit(abs, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, false, err
	}
	root := strings.TrimSpace(string(top))
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return nil, false, err
	}
	names, err := runGit(abs, "diff", "--name-only", "--relative", "-z", since, "--", ".")
	if err != nil {
		return nil, false, err
	}
	for _, name := range strings.Split(string(names), "\x00") {
		if strings.HasPrefix(name, "tests/") {
			return nil, true, nil
		}
	}
	diff, err := runGit(root, "diff", "-U0", since, "--", rel+"/*.tf")
	if err != nil {
		return nil, false, err
	}
	return ParseChangedLines(diff), false, nil
}

func runGit(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s",
			strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
