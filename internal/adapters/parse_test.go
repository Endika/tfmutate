package adapters

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Endika/tfmutate/internal/domain"
	"github.com/Endika/tfmutate/internal/operators"
)

const jsonFixture = `{"@level":"info","@message":"Terraform 1.15.9","type":"version","ui":"1.3"}
{"type":"test_run","test_run":{"path":"tests/naming.tftest.hcl","run":"a","progress":"starting","elapsed":0}}
{"type":"test_run","test_run":{"path":"tests/naming.tftest.hcl","run":"a","progress":"complete","status":"error"}}
this line is not JSON
{"type":"test_run","test_run":{"path":"tests/naming.tftest.hcl","run":"b","progress":"complete","status":"skip"}}
{"type":"test_run","test_run":{"path":"tests/naming.tftest.hcl","run":"c","progress":"complete","status":"pass"}}
{"type":"test_run","test_run":{"path":"tests/validations__x.tftest.hcl","run":"x","progress":"complete","status":"fail"}}
{"type":"test_run","test_run":{"path":"tests/validations__x.tftest.hcl","run":"x","progress":"complete","status":"fail"}}
{"type":"test_run","test_run":{"path":"tests/naming.tftest.hcl","run":"d","progress":"starting","status":"fail"}}
{"type":"test_file","test_file":{"path":"tests/zzz.tftest.hcl","progress":"complete","status":"error"}}
{"type":"test_summary","test_summary":{"status":"error","passed":1,"failed":1,"errored":1,"skipped":1}}
`

func TestParseTestJSON(t *testing.T) {
	got := ParseTestJSON([]byte(jsonFixture))
	want := []domain.TestID{"naming::a", "validations::x"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestParseTestJSONSortsAndHandlesEmpty(t *testing.T) {
	out := `{"type":"test_run","test_run":{"path":"tests/z.tftest.hcl","run":"b","progress":"complete","status":"fail"}}` + "\n" +
		`{"type":"test_run","test_run":{"path":"tests/a.tftest.hcl","run":"b","progress":"complete","status":"error"}}` + "\n" +
		`{"type":"test_run","test_run":{"path":"tests/a.tftest.hcl","run":"a","progress":"complete","status":"error"}}` // no trailing newline
	if got, want := ParseTestJSON([]byte(out)), []domain.TestID{"a::a", "a::b", "z::b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := ParseTestJSON(nil); len(got) != 0 {
		t.Fatal(got)
	}
	// Runs of other types or without a test_run payload are not failures.
	if got := ParseTestJSON([]byte(`{"type":"test_run"}` + "\n" + `{"type":"diagnostic","test_run":{"path":"a","run":"b","progress":"complete","status":"fail"}}`)); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestParseChangedLines(t *testing.T) {
	diff := "+++ b/mod/main.tf\n@@ -10,0 +11,3 @@\n@@ -20 +24 @@\n+++ /dev/null\n@@ -1,2 +0,0 @@\n"
	got := ParseChangedLines([]byte(diff))
	want := map[string]map[int]bool{"main.tf": {11: true, 12: true, 13: true, 24: true}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestParseChangedLinesPureDeletionKeepsFileWithNoLines(t *testing.T) {
	diff := "diff --git a/m/a.tf b/m/a.tf\n--- a/m/a.tf\n+++ b/m/a.tf\n@@ -5,2 +4,0 @@\n+++ b/m/b.tf\n@@ -1 +7,2 @@ ctx\n"
	got := ParseChangedLines([]byte(diff))
	want := map[string]map[int]bool{"a.tf": {}, "b.tf": {7: true, 8: true}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := ParseChangedLines([]byte("@@ -1 +1 @@\n")); len(got) != 0 {
		t.Fatalf("hunk before any file: %v", got)
	}
}

func TestParseEquivalents(t *testing.T) {
	text := "# header\n\n   # indented comment\nmod | main.tf | == -> != | condition = a == b  # reason | with pipe\r\n" +
		"m2 | v.tf | x | a = b # not a reason\n"
	got, err := ParseEquivalents(text)
	if err != nil {
		t.Fatal(err)
	}
	want := domain.Equivalents{
		{Module: "mod", File: "main.tf", Description: "== -> !=", SourceLine: "condition = a == b"}: {},
		{Module: "m2", File: "v.tf", Description: "x", SourceLine: "a = b # not a reason"}:          {},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestParseEquivalentsKeepsPipesInSourceLine(t *testing.T) {
	got, err := ParseEquivalents("m | f.tf | d | a || b  # why\n")
	if err != nil {
		t.Fatal(err)
	}
	want := domain.Equivalents{{Module: "m", File: "f.tf", Description: "d", SourceLine: "a || b"}: {}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestParseEquivalentsRejectsMalformed(t *testing.T) {
	for _, entry := range []string{"mod | main.tf\n", "mod | main.tf | mutant\n", "mod|main.tf|mutant|line\n"} {
		if _, err := ParseEquivalents(entry); err == nil {
			t.Fatalf("%q: expected an error", entry)
		}
	}
}

func TestEquivalentsFile(t *testing.T) {
	dir := t.TempDir()
	missing, err := EquivalentsFile{Path: dir + "/none.txt"}.Load()
	if err != nil || missing == nil || len(missing) != 0 {
		t.Fatalf("got %v, %v", missing, err)
	}
	writeFile(t, dir+"/eq.txt", "m | f | d | s  # r\n")
	got, err := EquivalentsFile{Path: dir + "/eq.txt"}.Load()
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v", got, err)
	}
	writeFile(t, dir+"/bad.txt", "oops\n")
	if _, err := (EquivalentsFile{Path: dir + "/bad.txt"}).Load(); err == nil {
		t.Fatal("expected an error")
	}
	if _, err := (EquivalentsFile{Path: dir}).Load(); err == nil {
		t.Fatal("reading a directory must fail")
	}
}

func TestParseChangedLinesIgnoresEmptyFileName(t *testing.T) {
	if got := ParseChangedLines([]byte("+++ b/\n@@ -1 +1 @@\n")); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestEquivalentsRoundTripOfEveryCoreDescription(t *testing.T) {
	src := "x {\n  condition = a || b && c && d == 5\n}\nz {\n  condition = contains([\"a|b\", \"a||b\", \"a|||b\", \"|\"], v)\n}\ny {\n  condition = contains([\n    join(\"\", [\"y\"]),\n    \"b | c\",\n  ], v) && can(regex(\"^a+b+$\", v))\n}\n"
	ops, err := operators.Resolve([]operators.Group{operators.GroupCore}, nil, operators.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ms, err := operators.GenerateMutants(map[string][]byte{"main.tf": []byte(src)}, ops)
	if err != nil || len(ms) == 0 {
		t.Fatalf("mutants %d err %v", len(ms), err)
	}
	var text strings.Builder
	want := domain.Equivalents{}
	for _, m := range ms {
		e := domain.EquivalentOf("mod", m)
		want[e] = struct{}{}
		text.WriteString("mod | main.tf | " + m.Description + " | " + m.SourceLine + "  # reason\n")
	}
	for _, m := range ms {
		if strings.Contains(strings.ReplaceAll(m.Description, "||", ""), "|") {
			t.Errorf("description %q holds a lone |", m.Description)
		}
	}
	for _, want := range []string{`contains remove "a/b"`, `contains remove "a||b"`, `contains remove "a/b" #2`, `contains remove "/"`} {
		found := false
		for _, m := range ms {
			found = found || m.Description == want
		}
		if !found && !strings.HasSuffix(want, "#2") {
			t.Errorf("no mutant described %q", want)
		}
	}
	got, err := ParseEquivalents(text.String())
	if err != nil {
		t.Fatalf("%v\n%s", err, text.String())
	}
	if !reflect.DeepEqual(got, want) || len(got) != len(ms) {
		t.Fatalf("got %d entries, want %d (%d mutants)\n%s", len(got), len(want), len(ms), text.String())
	}
}

func TestParseEquivalentsKeepsPipesInTheMutant(t *testing.T) {
	got, err := ParseEquivalents("m | f.tf | || -> && | a || b  # why\n")
	if err != nil {
		t.Fatal(err)
	}
	want := domain.Equivalents{{Module: "m", File: "f.tf", Description: "|| -> &&", SourceLine: "a || b"}: {}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestParseEquivalentsCutsAtSpacedPipes(t *testing.T) {
	cases := []struct{ entry, desc, source string }{
		{`m | main.tf | == -> != | x = "a | b"  # why`, "== -> !=", `x = "a | b"`},
		{`m | main.tf | && -> || | a && b`, "&& -> ||", "a && b"},
		{`m | main.tf | && -> || #2 | a && b && c  # why`, "&& -> || #2", "a && b && c"},
		{`m | main.tf | regex ^a+$ / b -> ^a*$ / b | can(regex("^a+$", v))`, "regex ^a+$ / b -> ^a*$ / b", `can(regex("^a+$", v))`},
	}
	for _, c := range cases {
		got, err := ParseEquivalents(c.entry + "\n")
		if err != nil || len(got) != 1 {
			t.Fatalf("%q: %v %v", c.entry, got, err)
		}
		for e := range got {
			if e.Description != c.desc || e.SourceLine != c.source {
				t.Errorf("%q: got desc %q source %q", c.entry, e.Description, e.SourceLine)
			}
		}
	}
}

func TestParseTestJSONKeepsDoubleUnderscoreOfTheFileName(t *testing.T) {
	out := `{"type":"test_run","test_run":{"path":"tests/s3__bucket__rejects_zero.tftest.hcl","run":"rejects_zero","progress":"complete","status":"fail"}}` + "\n" +
		`{"type":"test_run","test_run":{"path":"tests/s3__bucket.tftest.hcl","run":"plain","progress":"complete","status":"fail"}}`
	want := []domain.TestID{"s3__bucket::plain", "s3__bucket::rejects_zero"}
	if got := ParseTestJSON([]byte(out)); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
