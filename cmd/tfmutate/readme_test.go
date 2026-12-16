package main

import (
	"os"
	"strings"
	"testing"

	"github.com/Endika/tfmutate/internal/operators"
)

// readmeCatalog returns the rows of the "Operator catalog" table of README.md,
// keyed by operator name; each value holds the cells after the name.
func readmeCatalog(t *testing.T) map[string][]string {
	t.Helper()
	b, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(b), "### Operator catalog\n")
	if !ok {
		t.Fatal("README.md has no \"### Operator catalog\" section")
	}
	if i := strings.Index(section, "\n#"); i >= 0 {
		section = section[:i]
	}
	rows := map[string][]string{}
	for _, line := range strings.Split(section, "\n") {
		if !strings.HasPrefix(line, "| `") {
			continue
		}
		line = strings.ReplaceAll(line, `\|`, "\x00") // an escaped pipe is text, not a cell break
		cells := strings.Split(line, "|")
		cells = cells[1 : len(cells)-1] // the text before the first and after the last "|"
		for i := range cells {
			cells[i] = strings.TrimSpace(strings.ReplaceAll(cells[i], "\x00", "|"))
		}
		name := strings.Trim(cells[0], "`")
		if _, dup := rows[name]; dup {
			t.Errorf("README lists operator %q twice", name)
		}
		rows[name] = cells[1:]
	}
	return rows
}

func TestReadmeListsEveryOperator(t *testing.T) {
	rows := readmeCatalog(t)
	for _, spec := range operators.Catalog() {
		cells, ok := rows[spec.Name]
		if !ok {
			t.Errorf("README catalog does not list operator %q", spec.Name)
			continue
		}
		if len(cells) < 4 {
			t.Errorf("README row of %q has %d cells after the name, want 4", spec.Name, len(cells))
			continue
		}
		if cells[0] != string(spec.Group) {
			t.Errorf("README: %q is in group %q, the code says %q", spec.Name, cells[0], spec.Group)
		}
		wantMark := "O"
		if spec.OnByDefault {
			wantMark = "D"
		}
		if cells[1] != wantMark {
			t.Errorf("README: %q is marked %q, the code says %q", spec.Name, cells[1], wantMark)
		}
		for _, l := range spec.Lists {
			if !strings.Contains(cells[3], "`"+l.Name+"`") {
				t.Errorf("README: row of %q does not mention its list %q", spec.Name, l.Name)
			}
		}
		delete(rows, spec.Name)
	}
	for name := range rows {
		t.Errorf("README catalog lists %q, which is not an operator", name)
	}
}

func TestListOperatorsOutputNamesEveryOperator(t *testing.T) {
	module := operatorModule(t, "")
	var out, errOut strings.Builder
	if code := run([]string{"--list-operators", "-q", module}, &out, &errOut); code != 0 {
		t.Fatalf("code %d, err %q", code, errOut.String())
	}
	for _, spec := range operators.Catalog() {
		if !strings.Contains(out.String(), "\n"+spec.Name+" ") && !strings.HasPrefix(out.String(), spec.Name+" ") {
			t.Errorf("--list-operators does not print %q", spec.Name)
		}
	}
}
