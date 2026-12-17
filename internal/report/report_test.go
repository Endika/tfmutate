package report

import (
	"encoding/json"
	"encoding/xml"
	"strings"
	"testing"

	"github.com/Endika/tfmutate/internal/domain"
)

const nasty = "a|b, c: 100% <x> \"q\"\nline2"

func mut(file string, line int, desc string) domain.Mutant {
	return domain.Mutant{File: file, Line: line, Description: desc, SourceLine: "src " + desc}
}

// fixture has one outcome of every kind, out of file/line order.
func fixture() ([]Module, Options) {
	eq := mut("b.tf", 9, "eq")
	r := domain.Report{
		Module: "m", Scope: "origin/main",
		Outcomes: []domain.Outcome{
			{Mutant: mut("b.tf", 3, "to"), Killed: true, TimedOut: true},
			{Mutant: mut("b.tf", 1, "killed"), Killed: true, Cached: true, KilledBy: []domain.TestID{"t1"}},
			{Mutant: mut("a.tf", 7, nasty)},
			{Mutant: eq},
			{Mutant: mut("a.tf", 2, "invalid"), Invalid: true},
		},
		Equivalents: domain.Equivalents{domain.EquivalentOf("m", eq): {}},
		Tests:       []domain.TestID{"t1", "t2"},
	}
	return []Module{{Report: r, Dir: "infra/m"}}, Options{Version: "1.2.3", Matrix: true}
}

// second is a module with one survivor and one killed mutant.
func second() Module {
	return Module{Dir: "infra/n", Report: domain.Report{Module: "n", Outcomes: []domain.Outcome{
		{Mutant: mut("c.tf", 4, "alive")},
		{Mutant: mut("c.tf", 5, "dead"), Killed: true},
	}}}
}

func passing() Module {
	return Module{Dir: "infra/p", Report: domain.Report{Module: "p", Outcomes: []domain.Outcome{
		{Mutant: mut("p.tf", 1, "dead"), Killed: true},
	}}}
}

func twoModules() ([]Module, Options) {
	mods, o := fixture()
	return append(mods, second()), o
}

func renderTwo(t *testing.T, format string) []byte {
	t.Helper()
	mods, o := twoModules()
	b, err := Render(format, mods, o)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func render(t *testing.T, format string) []byte {
	t.Helper()
	mods, o := fixture()
	b, err := Render(format, mods, o)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRenderRejectsUnknownFormat(t *testing.T) {
	mods, o := fixture()
	if _, err := Render("nope", mods, o); err == nil || Known("nope") {
		t.Error("unknown format accepted")
	}
	for _, f := range []string{"github", "gitlab", "json", "junit", "markdown", "sarif"} {
		if !Known(f) {
			t.Errorf("%s not known", f)
		}
	}
	if got := strings.Join(Formats(), ","); got != "github,gitlab,json,junit,markdown,sarif" {
		t.Errorf("formats %s", got)
	}
}

func TestJSON(t *testing.T) {
	var all struct{ Modules []json.RawMessage }
	if err := json.Unmarshal(render(t, "json"), &all); err != nil || len(all.Modules) != 1 {
		t.Fatalf("%v %s", err, render(t, "json"))
	}
	var doc struct {
		Module, Scope string
		Passed        bool
		Counts        map[string]int
		Mutants       []struct {
			File        string
			Line        int
			Description string
			Status      string
			KilledBy    []string `json:"killed_by"`
			Cached      bool
		}
		Matrix *struct {
			Duplicates   [][]string
			Subsumed     []map[string]string
			WithoutKills []string `json:"without_kills"`
		}
	}
	if err := json.Unmarshal(all.Modules[0], &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Module != "m" || doc.Scope != "origin/main" || doc.Passed {
		t.Errorf("header %+v", doc)
	}
	want := map[string]int{"total": 5, "killed": 1, "survived": 1, "equivalent": 1,
		"invalid": 1, "timed_out": 1, "cached": 1}
	for k, v := range want {
		if doc.Counts[k] != v {
			t.Errorf("count %s = %d, want %d", k, doc.Counts[k], v)
		}
	}
	var got []string
	for _, m := range doc.Mutants {
		got = append(got, m.File+":"+m.Status)
	}
	wantOrder := "infra/m/a.tf:invalid infra/m/a.tf:survived infra/m/b.tf:killed " +
		"infra/m/b.tf:timeout infra/m/b.tf:equivalent"
	if strings.Join(got, " ") != wantOrder {
		t.Errorf("mutants %v", got)
	}
	if m := doc.Mutants[1]; m.Line != 7 || m.Description != nasty || m.KilledBy == nil || m.Cached {
		t.Errorf("survivor %+v", m)
	}
	if m := doc.Mutants[2]; !m.Cached || len(m.KilledBy) != 1 || m.KilledBy[0] != "t1" {
		t.Errorf("killed %+v", m)
	}
	if doc.Matrix == nil || len(doc.Matrix.WithoutKills) != 1 || doc.Matrix.WithoutKills[0] != "t2" ||
		doc.Matrix.Duplicates == nil || doc.Matrix.Subsumed == nil {
		t.Errorf("matrix %+v", doc.Matrix)
	}
}

func TestJSONMatrixOnlyWhenAsked(t *testing.T) {
	mods, o := fixture()
	o.Matrix = false
	b, err := JSON(mods, o)
	if err != nil || strings.Contains(string(b), `"matrix"`) {
		t.Errorf("matrix present without --matrix: %s %v", b, err)
	}
}

func TestJSONPassedAndEmptyArrays(t *testing.T) {
	b, err := JSON([]Module{{Report: domain.Report{Module: "m"}, Dir: "."}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(b), "{\n  \"passed\": true,") || !strings.Contains(string(b), `"mutants": []`) {
		t.Errorf("got %s", b)
	}
}

type junitDoc struct {
	Tests    int `xml:"tests,attr"`
	Failures int `xml:"failures,attr"`
	Skipped  int `xml:"skipped,attr"`
	Suites   []struct {
		Name     string `xml:"name,attr"`
		Tests    int    `xml:"tests,attr"`
		Failures int    `xml:"failures,attr"`
		Skipped  int    `xml:"skipped,attr"`
		Cases    []struct {
			Class   string `xml:"classname,attr"`
			Name    string `xml:"name,attr"`
			Failure *struct {
				Message string `xml:"message,attr"`
				Type    string `xml:"type,attr"`
				Body    string `xml:",chardata"`
			} `xml:"failure"`
			Skipped *struct {
				Message string `xml:"message,attr"`
			} `xml:"skipped"`
		} `xml:"testcase"`
	} `xml:"testsuite"`
}

func parseJUnit(t *testing.T, b []byte) junitDoc {
	t.Helper()
	var doc junitDoc
	if err := xml.Unmarshal(b, &doc); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	return doc
}

func TestJUnit(t *testing.T) {
	doc := parseJUnit(t, render(t, "junit"))
	if doc.Tests != 5 || doc.Failures != 1 || doc.Skipped != 3 || len(doc.Suites) != 1 {
		t.Fatalf("root %+v", doc)
	}
	suite := doc.Suites[0]
	if suite.Name != "infra/m" || suite.Tests != 5 || suite.Failures != 1 || suite.Skipped != 3 ||
		len(suite.Cases) != 5 {
		t.Fatalf("suite %+v", suite)
	}
	c := suite.Cases[1]
	if c.Class != "m" || c.Name != "infra/m/a.tf:7 "+nasty || c.Failure == nil ||
		c.Failure.Type != "SurvivedMutant" || c.Failure.Message != nasty ||
		!strings.Contains(c.Failure.Body, "src "+nasty) {
		t.Errorf("survivor %+v", c)
	}
	skipped, plain := 0, 0
	for _, c := range suite.Cases {
		switch {
		case c.Skipped != nil:
			skipped++
		case c.Failure == nil:
			plain++
		}
	}
	if skipped != 3 || plain != 1 {
		t.Errorf("skipped %d, plain %d", skipped, plain)
	}
}

func TestJUnitTwoModulesSumTheTotals(t *testing.T) {
	doc := parseJUnit(t, renderTwo(t, "junit"))
	if doc.Tests != 7 || doc.Failures != 2 || doc.Skipped != 3 || len(doc.Suites) != 2 {
		t.Fatalf("root %+v", doc)
	}
	if n := doc.Suites[1]; n.Name != "infra/n" || n.Tests != 2 || n.Failures != 1 ||
		n.Cases[0].Name != "infra/n/c.tf:4 alive" {
		t.Errorf("second suite %+v", n)
	}
}

func TestJSONTwoModules(t *testing.T) {
	var doc struct {
		Passed  bool
		Modules []struct {
			Module, Path string
			Passed       bool
		}
	}
	if err := json.Unmarshal(renderTwo(t, "json"), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Passed || len(doc.Modules) != 2 || doc.Modules[1].Module != "n" || doc.Modules[1].Passed ||
		doc.Modules[0].Path == "" || doc.Modules[0].Path == doc.Modules[1].Path {
		t.Errorf("%+v", doc)
	}
}

func TestJSONPassedNeedsEveryModuleToPass(t *testing.T) {
	failing := second()
	for name, mods := range map[string][]Module{
		"fails first": {failing, passing()}, "fails last": {passing(), failing},
	} {
		var doc struct{ Passed bool }
		if err := json.Unmarshal(mustRender(t, JSON, mods...), &doc); err != nil || doc.Passed {
			t.Errorf("%s: passed=%v %v", name, doc.Passed, err)
		}
	}
	var doc struct{ Passed bool }
	if err := json.Unmarshal(mustRender(t, JSON, passing(), passing()), &doc); err != nil || !doc.Passed {
		t.Errorf("all passing: %v %v", doc.Passed, err)
	}
}

func TestFlatFormatsListEveryModule(t *testing.T) {
	for format, want := range map[string][]string{
		"gitlab": {`"path": "infra/m/a.tf"`, `"path": "infra/n/c.tf"`},
		"sarif":  {`"uri": "infra/m/a.tf"`, `"uri": "infra/n/c.tf"`},
		"github": {"file=infra/m/a.tf,", "file=infra/n/c.tf,"},
	} {
		got := string(renderTwo(t, format))
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: missing %s in %s", format, w, got)
			}
		}
	}
	if n := strings.Count(string(renderTwo(t, "sarif")), `"tool"`); n != 1 {
		t.Errorf("sarif has %d runs", n)
	}
}

func TestMarkdownTwoModulesHaveOneSectionEach(t *testing.T) {
	got := string(renderTwo(t, "markdown"))
	if strings.Count(got, "## tfmutate: ") != 2 || !strings.Contains(got, "\n\n## tfmutate: infra/n, 1/2 mutants killed, score 50.0%\n\n") ||
		!strings.Contains(got, "`infra/n/c.tf:4` | alive") {
		t.Errorf("got:\n%s", got)
	}
}

func TestGitLab(t *testing.T) {
	var issues []struct {
		Description, Fingerprint, Severity string
		CheckName                          string `json:"check_name"`
		Location                           struct {
			Path  string
			Lines struct{ Begin int }
		}
	}
	if err := json.Unmarshal(render(t, "gitlab"), &issues); err != nil {
		t.Fatal(err)
	}
	if len(issues) != 2 {
		t.Fatalf("%d issues", len(issues))
	}
	s, to := issues[0], issues[1]
	if s.CheckName != "tfmutate.surviving-mutant" || s.Severity != "major" ||
		s.Location.Path != "infra/m/a.tf" || s.Location.Lines.Begin != 7 ||
		s.Description != "Surviving mutant: "+nasty {
		t.Errorf("survivor %+v", s)
	}
	if to.CheckName != "tfmutate.timeout" || to.Severity != "minor" || to.Location.Lines.Begin != 3 ||
		!strings.HasPrefix(to.Description, "Mutant timed out: ") {
		t.Errorf("timeout %+v", to)
	}
	if len(s.Fingerprint) != 64 || s.Fingerprint == to.Fingerprint {
		t.Errorf("fingerprints %q %q", s.Fingerprint, to.Fingerprint)
	}
	if again := render(t, "gitlab"); !strings.Contains(string(again), s.Fingerprint) {
		t.Error("fingerprint not stable")
	}
}

func TestGitLabNoFindingsIsEmptyArray(t *testing.T) {
	b, err := GitLab([]Module{{Report: domain.Report{Module: "m"}}}, Options{})
	if err != nil || strings.TrimSpace(string(b)) != "[]" {
		t.Errorf("got %q %v", b, err)
	}
}

func TestFingerprintDependsOnTheMutant(t *testing.T) {
	mods, _ := fixture()
	mod := mods[0]
	m := mut("a.tf", 7, "d")
	base := fingerprint(mod, m)
	for name, other := range map[string]string{
		"line": fingerprint(mod, mut("a.tf", 8, "d")),
		"file": fingerprint(mod, mut("c.tf", 7, "d")),
		"desc": fingerprint(mod, mut("a.tf", 7, "e")),
		"dir":  fingerprint(Module{Report: mod.Report, Dir: "x"}, m),
		"mod":  fingerprint(Module{Report: domain.Report{Module: "z"}, Dir: mod.Dir}, m),
	} {
		if other == base {
			t.Errorf("%s does not change the fingerprint", name)
		}
	}
}

func TestSARIF(t *testing.T) {
	var log struct {
		Schema  string `json:"$schema"`
		Version string
		Runs    []struct {
			Tool struct {
				Driver struct {
					Name, Version  string
					InformationURI string `json:"informationUri"`
					Rules          []struct{ ID string }
				}
			}
			Results []struct {
				RuleID, Level string
				Message       struct{ Text string }
				Locations     []struct {
					PhysicalLocation struct {
						ArtifactLocation struct{ URI string }
						Region           struct{ StartLine int }
					}
				}
				PartialFingerprints map[string]string
			}
		}
	}
	if err := json.Unmarshal(render(t, "sarif"), &log); err != nil {
		t.Fatal(err)
	}
	if log.Version != "2.1.0" || !strings.Contains(log.Schema, "sarif") || len(log.Runs) != 1 {
		t.Fatalf("%+v", log)
	}
	run := log.Runs[0]
	d := run.Tool.Driver
	if d.Name != "tfmutate" || d.InformationURI != "https://github.com/Endika/tfmutate" ||
		d.Version != "1.2.3" || len(d.Rules) != 2 || d.Rules[0].ID != "surviving-mutant" ||
		d.Rules[1].ID != "mutant-timeout" {
		t.Errorf("driver %+v", d)
	}
	if len(run.Results) != 2 {
		t.Fatalf("%d results", len(run.Results))
	}
	r0, r1 := run.Results[0], run.Results[1]
	loc := r0.Locations[0].PhysicalLocation
	if r0.RuleID != "surviving-mutant" || r0.Level != "error" || loc.ArtifactLocation.URI != "infra/m/a.tf" ||
		loc.Region.StartLine != 7 || r0.PartialFingerprints["tfmutate/v1"] == "" ||
		!strings.Contains(r0.Message.Text, nasty) {
		t.Errorf("survivor %+v", r0)
	}
	if r1.RuleID != "mutant-timeout" || r1.Level != "warning" {
		t.Errorf("timeout %+v", r1)
	}
}

func TestSARIFNoFindingsHasEmptyResults(t *testing.T) {
	b, err := SARIF([]Module{{Report: domain.Report{Module: "m"}}}, Options{})
	if err != nil || !strings.Contains(string(b), `"results": []`) {
		t.Errorf("got %s %v", b, err)
	}
}

func TestGitHubEscapes(t *testing.T) {
	r := domain.Report{Module: "m", Outcomes: []domain.Outcome{
		{Mutant: mut("a,b:c.tf", 7, "100% a:b,c\r\nx")},
		{Mutant: mut("z.tf", 1, "slow"), Killed: true, TimedOut: true},
	}}
	got := string(mustRender(t, GitHub, Module{Report: r, Dir: "m"}))
	want := "::error file=m/a%2Cb%3Ac.tf,line=7,title=Surviving mutant::100%25 a:b,c%0D%0Ax\n" +
		"::warning file=m/z.tf,line=1,title=Mutant timed out::slow\n"
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func mustRender(t *testing.T, fn func([]Module, Options) ([]byte, error), mods ...Module) []byte {
	t.Helper()
	b, err := fn(mods, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestGitHubFixtureReportsEachFindingOnce(t *testing.T) {
	lines := strings.Split(strings.TrimSpace(string(render(t, "github"))), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "::error ") || !strings.HasPrefix(lines[1], "::warning ") {
		t.Errorf("got %q", lines)
	}
	if strings.Contains(lines[0], "\n") || !strings.HasSuffix(lines[0], "%0Aline2") {
		t.Errorf("newline not escaped: %q", lines[0])
	}
}

func TestMarkdown(t *testing.T) {
	got := string(render(t, "markdown"))
	want := "## tfmutate: infra/m, 2/5 mutants killed, score 66.6%\n\n" +
		"| Status | Location | Description |\n|---|---|---|\n" +
		"| survived | `infra/m/a.tf:7` | a\\|b, c: 100% &lt;x> \"q\" line2 |\n" +
		"| timed out | `infra/m/b.tf:3` | to |\n" +
		"| invalid | `infra/m/a.tf:2` | invalid |\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestMarkdownAllKilled(t *testing.T) {
	r := domain.Report{Module: "m", Outcomes: []domain.Outcome{{Mutant: mut("a.tf", 1, "k"), Killed: true}}}
	got := string(mustRender(t, Markdown, Module{Report: r}))
	if got != "## tfmutate: m, 1/1 mutants killed, score 100.0%\n\nAll mutants killed.\n" {
		t.Errorf("got %q", got)
	}
}

func TestPathsAreRelativeToTheWorkingDirectory(t *testing.T) {
	r := domain.Report{Module: "m", Outcomes: []domain.Outcome{{Mutant: mut("a.tf", 1, "s")}}}
	for dir, want := range map[string]string{".": "a.tf", "x/y": "x/y/a.tf"} {
		b := mustRender(t, GitHub, Module{Report: r, Dir: dir})
		if !strings.Contains(string(b), "file="+want+",") {
			t.Errorf("dir %q: %s", dir, b)
		}
	}
}

func TestJSONScoreAndThreshold(t *testing.T) {
	type doc struct {
		Passed  bool
		Modules []struct {
			Passed    bool
			Score     float64
			FailUnder *float64 `json:"fail_under"`
		}
	}
	parse := func(mods ...Module) (doc, string) {
		b, err := JSON(mods, Options{})
		if err != nil {
			t.Fatal(err)
		}
		var d doc
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatal(err)
		}
		return d, string(b)
	}
	n, p := second(), passing() // n scores 50, p scores 100
	d, raw := parse(n, p)
	if d.Passed || d.Modules[0].Passed || !d.Modules[1].Passed ||
		d.Modules[0].Score != 50 || d.Modules[1].Score != 100 || strings.Contains(raw, "fail_under") {
		t.Errorf("without a threshold: %s", raw)
	}
	low, high := 40.0, 60.0
	n.FailUnder = &low
	d, _ = parse(n, p)
	if !d.Passed || !d.Modules[0].Passed || d.Modules[0].FailUnder == nil || *d.Modules[0].FailUnder != 40 {
		t.Errorf("threshold below the score must pass: %+v", d)
	}
	n.FailUnder = &high
	if d, _ = parse(n, p); d.Passed || d.Modules[0].Passed {
		t.Errorf("threshold above the score must fail: %+v", d)
	}
}

func TestMarkdownNamesAThresholdVerdict(t *testing.T) {
	for _, tc := range []struct {
		failUnder float64
		want      string
	}{
		{50, "## tfmutate: infra/n, 1/2 mutants killed, score 50.0% (fail under 50%: passed)\n\n"},
		{50.5, "## tfmutate: infra/n, 1/2 mutants killed, score 50.0% (fail under 50.5%: failed)\n\n"},
	} {
		m := second()
		m.FailUnder = &tc.failUnder
		if got := string(mustRender(t, Markdown, m)); !strings.HasPrefix(got, tc.want) {
			t.Errorf("fail under %v: got %q", tc.failUnder, got)
		}
	}
}

func TestMarkdownNeverRoundsTheScoreUp(t *testing.T) {
	r := domain.Report{Module: "m", Outcomes: []domain.Outcome{
		{Mutant: mut("a.tf", 1, "x"), Killed: true}, {Mutant: mut("a.tf", 2, "y"), Killed: true},
		{Mutant: mut("a.tf", 3, "z")},
	}}
	failUnder := 66.7
	got := string(mustRender(t, Markdown, Module{Report: r, FailUnder: &failUnder}))
	if !strings.HasPrefix(got, "## tfmutate: m, 2/3 mutants killed, score 66.6% (fail under 66.7%: failed)\n") {
		t.Errorf("got %q", got)
	}
}

func TestModulesWithTheSameBaseNameStayApart(t *testing.T) {
	a := Module{Dir: "aws/network", Report: domain.Report{Module: "network"}}
	b := Module{Dir: "gcp/network", Report: domain.Report{Module: "network"}}
	md := string(mustRender(t, Markdown, a, b))
	if !strings.Contains(md, "## tfmutate: aws/network,") || !strings.Contains(md, "## tfmutate: gcp/network,") {
		t.Errorf("markdown: %s", md)
	}
	doc := parseJUnit(t, mustRender(t, JUnit, a, b))
	if doc.Suites[0].Name != "aws/network" || doc.Suites[1].Name != "gcp/network" {
		t.Errorf("junit suites %+v", doc.Suites)
	}
	here := Module{Dir: ".", Report: domain.Report{Module: "network"}}
	if doc := parseJUnit(t, mustRender(t, JUnit, here)); doc.Suites[0].Name != "network" {
		t.Errorf("a module in the working directory keeps its own name: %+v", doc.Suites)
	}
}

func TestFormatScoreTruncates(t *testing.T) {
	for score, want := range map[float64]string{200.0 / 3: "66.6", 100: "100.0", 50: "50.0", 84.2105: "84.2"} {
		if got := FormatScore(score); got != want {
			t.Errorf("FormatScore(%v) = %s, want %s", score, got, want)
		}
	}
}
