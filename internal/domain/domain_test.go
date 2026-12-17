package domain

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
)

func mutant(n int) Mutant {
	return Mutant{File: "main.tf", Line: n, Description: fmt.Sprintf("m%d", n), SourceLine: fmt.Sprintf("line %d", n)}
}

func killedBy(n int, tests ...TestID) Outcome {
	return Outcome{Mutant: mutant(n), Killed: true, KilledBy: tests}
}

func TestKillMatrix(t *testing.T) {
	cases := []struct {
		name         string
		tests        []TestID
		outcomes     []Outcome
		duplicates   [][]TestID
		subsumed     [][2]TestID
		withoutKills []TestID
	}{
		{
			name:         "duplicates, subsumed and tests without kills",
			tests:        []TestID{"a", "b", "c", "d"},
			outcomes:     []Outcome{killedBy(1, "a", "b", "c"), killedBy(2, "a", "b")},
			duplicates:   [][]TestID{{"a", "b"}},
			subsumed:     [][2]TestID{{"c", "a"}},
			withoutKills: []TestID{"d"},
		},
		{
			name:         "no outcomes: nothing kills",
			tests:        []TestID{"a", "b"},
			withoutKills: []TestID{"a", "b"},
		},
		{
			name:         "disjoint sets of the same size are neither duplicate nor subsumed",
			tests:        []TestID{"a", "b"},
			outcomes:     []Outcome{killedBy(1, "a"), killedBy(2, "b")},
			withoutKills: nil,
		},
		{
			name:         "smaller set not contained in a larger one is not subsumed",
			tests:        []TestID{"a", "b"},
			outcomes:     []Outcome{killedBy(1, "a", "b"), killedBy(2, "b"), killedBy(3, "b"), killedBy(4, "a")},
			subsumed:     nil,
			withoutKills: nil,
		},
		{
			name:         "disjoint smaller set beside a larger one is not subsumed",
			tests:        []TestID{"a", "b"},
			outcomes:     []Outcome{killedBy(1, "a"), killedBy(2, "b"), killedBy(3, "b")},
			withoutKills: nil,
		},
		{
			name:         "a test without kills first does not stop the scan",
			tests:        []TestID{"d", "a", "b", "c"},
			outcomes:     []Outcome{killedBy(1, "a", "b", "c"), killedBy(2, "a", "b")},
			duplicates:   [][]TestID{{"a", "b"}},
			subsumed:     [][2]TestID{{"c", "a"}},
			withoutKills: []TestID{"d"},
		},
		{
			name:         "killer missing from Tests is kept but not reported",
			tests:        []TestID{"a", "d"},
			outcomes:     []Outcome{killedBy(1, "a", "ghost")},
			withoutKills: []TestID{"d"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k := BuildKillMatrix(tc.tests, tc.outcomes)
			if got := k.Duplicates(); !reflect.DeepEqual(got, tc.duplicates) {
				t.Errorf("Duplicates() = %v, want %v", got, tc.duplicates)
			}
			if got := k.Subsumed(); !reflect.DeepEqual(got, tc.subsumed) {
				t.Errorf("Subsumed() = %v, want %v", got, tc.subsumed)
			}
			if got := k.WithoutKills(); !reflect.DeepEqual(got, tc.withoutKills) {
				t.Errorf("WithoutKills() = %v, want %v", got, tc.withoutKills)
			}
		})
	}

	t.Run("killer missing from Tests holds its kills", func(t *testing.T) {
		k := BuildKillMatrix([]TestID{"a"}, []Outcome{killedBy(1, "ghost")})
		if _, ok := k.Kills["ghost"][mutant(1).ID()]; !ok {
			t.Errorf("Kills[ghost] = %v, want mutant 1", k.Kills["ghost"])
		}
	})
}

func TestOutcomeFrom(t *testing.T) {
	cases := []struct {
		name     string
		result   TestRunResult
		killed   bool
		timedOut bool
		killedBy []TestID
	}{
		{"failed suite without identified tests", TestRunResult{Passed: false}, true, false, nil},
		{"timeout counts as kill", TestRunResult{Passed: true, TimedOut: true}, true, true, nil},
		{"passing suite survives", TestRunResult{Passed: true}, false, false, nil},
		{"failing tests are recorded", TestRunResult{FailingTests: []TestID{"t1"}}, true, false, []TestID{"t1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := mutant(3)
			o := OutcomeFrom(m, tc.result)
			if o.Mutant != m {
				t.Errorf("Mutant = %v, want %v", o.Mutant, m)
			}
			if o.Killed != tc.killed || o.TimedOut != tc.timedOut {
				t.Errorf("Killed=%v TimedOut=%v, want %v %v", o.Killed, o.TimedOut, tc.killed, tc.timedOut)
			}
			if !slices.Equal(o.KilledBy, tc.killedBy) {
				t.Errorf("KilledBy = %v, want %v", o.KilledBy, tc.killedBy)
			}
		})
	}
}

func TestReport(t *testing.T) {
	survivor := Outcome{Mutant: mutant(1)}
	second := Outcome{Mutant: mutant(2)}
	timeout := OutcomeFrom(mutant(2), TestRunResult{Passed: true, TimedOut: true})
	otherSource := Outcome{Mutant: Mutant{File: "main.tf", Line: 1, Description: "m1", SourceLine: "another line"}}
	otherDescription := Outcome{Mutant: Mutant{File: "main.tf", Line: 1, Description: "other", SourceLine: "line 1"}}
	otherFile := Outcome{Mutant: Mutant{File: "other.tf", Line: 1, Description: "m1", SourceLine: "line 1"}}
	declared := Equivalents{EquivalentOf("mod", survivor.Mutant): {}}

	cases := []struct {
		name      string
		report    Report
		passed    bool
		killed    int
		timedOut  int
		accepted  int
		survivors int
	}{
		{"declared equivalent does not fail", Report{Module: "mod", Outcomes: []Outcome{survivor}, Equivalents: declared}, true, 0, 0, 1, 0},
		{"undeclared survivor fails", Report{Module: "mod", Outcomes: []Outcome{survivor}}, false, 0, 0, 0, 1},
		{"equivalent of another module does not apply", Report{Module: "other", Outcomes: []Outcome{survivor}, Equivalents: declared}, false, 0, 0, 0, 1},
		{"timeout is killed and timed out", Report{Module: "mod", Outcomes: []Outcome{timeout}}, true, 1, 1, 0, 0},
		{"only the declared mutant is accepted", Report{Module: "mod", Outcomes: []Outcome{survivor, second}, Equivalents: declared}, false, 0, 0, 1, 1},
		{"different source line is not the declared mutant", Report{Module: "mod", Outcomes: []Outcome{otherSource}, Equivalents: declared}, false, 0, 0, 0, 1},
		{"different description is not the declared mutant", Report{Module: "mod", Outcomes: []Outcome{otherDescription}, Equivalents: declared}, false, 0, 0, 0, 1},
		{"different file is not the declared mutant", Report{Module: "mod", Outcomes: []Outcome{otherFile}, Equivalents: declared}, false, 0, 0, 0, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.report
			if r.Passed() != tc.passed {
				t.Errorf("Passed() = %v, want %v", r.Passed(), tc.passed)
			}
			if got := len(r.Killed()); got != tc.killed {
				t.Errorf("Killed() = %d, want %d", got, tc.killed)
			}
			if got := len(r.TimedOut()); got != tc.timedOut {
				t.Errorf("TimedOut() = %d, want %d", got, tc.timedOut)
			}
			if got := len(r.AcceptedEquivalents()); got != tc.accepted {
				t.Errorf("AcceptedEquivalents() = %d, want %d", got, tc.accepted)
			}
			if got := len(r.Survivors()); got != tc.survivors {
				t.Errorf("Survivors() = %d, want %d", got, tc.survivors)
			}
		})
	}
}

func TestReportMatrix(t *testing.T) {
	r := Report{
		Module:   "mod",
		Tests:    []TestID{"d", "a", "b", "c"},
		Outcomes: []Outcome{killedBy(1, "a", "b", "c"), killedBy(2, "a", "b")},
	}
	m := r.Matrix()
	if !reflect.DeepEqual(m.Tests, r.Tests) {
		t.Errorf("Tests = %v, want %v", m.Tests, r.Tests)
	}
	if got, want := m.Duplicates(), [][]TestID{{"a", "b"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("Duplicates() = %v, want %v", got, want)
	}
	if got, want := m.Subsumed(), [][2]TestID{{"c", "a"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("Subsumed() = %v, want %v", got, want)
	}
	if got, want := m.WithoutKills(), []TestID{"d"}; !slices.Equal(got, want) {
		t.Errorf("WithoutKills() = %v, want %v", got, want)
	}
}

func TestMutantLocation(t *testing.T) {
	if got := mutant(7).Location(); got != "main.tf:7" {
		t.Errorf("Location() = %q", got)
	}
}

func TestOutcomeFromInvalidIsNeitherKilledNorSurvivor(t *testing.T) {
	o := OutcomeFrom(mutant(1), TestRunResult{Invalid: true})
	if !o.Invalid || o.Killed || o.TimedOut || len(o.KilledBy) != 0 {
		t.Fatalf("%+v", o)
	}
	// A timeout wins over Invalid.
	if o := OutcomeFrom(mutant(1), TestRunResult{Invalid: true, TimedOut: true}); o.Invalid || !o.Killed {
		t.Fatalf("%+v", o)
	}
}

func TestReportInvalid(t *testing.T) {
	bad := OutcomeFrom(mutant(1), TestRunResult{Invalid: true})
	killed := OutcomeFrom(mutant(2), TestRunResult{FailingTests: []TestID{"t"}})
	survivor := Outcome{Mutant: mutant(3)}
	// An invalid mutant declared equivalent is still reported as invalid.
	r := Report{Module: "mod", Outcomes: []Outcome{bad, killed, survivor},
		Equivalents: Equivalents{EquivalentOf("mod", bad.Mutant): {}}}
	if got := r.Invalid(); len(got) != 1 || got[0].Mutant != bad.Mutant {
		t.Errorf("Invalid() = %+v", got)
	}
	if got := r.Killed(); len(got) != 1 || got[0].Mutant != killed.Mutant {
		t.Errorf("Killed() = %+v", got)
	}
	if got := r.Survivors(); len(got) != 1 || got[0].Mutant != survivor.Mutant {
		t.Errorf("Survivors() = %+v", got)
	}
	if got := r.AcceptedEquivalents(); len(got) != 0 {
		t.Errorf("AcceptedEquivalents() = %+v", got)
	}
	r.Outcomes = r.Outcomes[:2]
	if !r.Passed() {
		t.Error("invalid mutants must not fail the report")
	}
}

func TestKillMatrixIgnoresInvalidMutants(t *testing.T) {
	// Even a (hypothetical) invalid outcome carrying KilledBy counts for no test.
	bad := Outcome{Mutant: mutant(1), Invalid: true, KilledBy: []TestID{"t1"}}
	good := Outcome{Mutant: mutant(2), Killed: true, KilledBy: []TestID{"t2"}}
	km := BuildKillMatrix([]TestID{"t1", "t2"}, []Outcome{bad, good})
	if len(km.Kills["t1"]) != 0 || len(km.Kills["t2"]) != 1 {
		t.Fatalf("%+v", km.Kills)
	}
	if got := km.WithoutKills(); !slices.Equal(got, []TestID{"t1"}) {
		t.Errorf("WithoutKills = %v", got)
	}
}

func descriptions(os []Outcome) []string {
	var out []string
	for _, o := range os {
		out = append(out, o.Mutant.Description)
	}
	return out
}

func TestSurvivorsInvalidAndTimedOutAreOrderedByFileThenLine(t *testing.T) {
	at := func(file string, line int, desc string) Outcome {
		return Outcome{Mutant: Mutant{File: file, Line: line, Description: desc}}
	}
	invalid := func(o Outcome) Outcome { o.Invalid = true; return o }
	timedOut := func(o Outcome) Outcome { o.Killed, o.TimedOut = true, true; return o }
	r := Report{Outcomes: []Outcome{
		at("b.tf", 2, "b2"), at("a.tf", 10, "a10"), at("a.tf", 9, "a9"), at("b.tf", 1, "b1"),
		invalid(at("z.tf", 5, "z5")), invalid(at("a.tf", 20, "a20")), invalid(at("a.tf", 3, "a3")),
		timedOut(at("c.tf", 4, "c4")), timedOut(at("a.tf", 100, "a100")), timedOut(at("a.tf", 7, "a7")),
	}}
	for name, c := range map[string]struct {
		got  []Outcome
		want []string
	}{
		"survivors": {r.Survivors(), []string{"a9", "a10", "b1", "b2"}},
		"invalid":   {r.Invalid(), []string{"a3", "a20", "z5"}},
		"timed out": {r.TimedOut(), []string{"a7", "a100", "c4"}},
	} {
		if got := descriptions(c.got); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", name, got, c.want)
		}
	}
	// The report keeps the generation order; only the views are sorted.
	if r.Outcomes[0].Mutant.Description != "b2" {
		t.Errorf("Outcomes were reordered: %v", descriptions(r.Outcomes))
	}
}

// Mutants on the same line keep their generation order. Twenty items, enough
// that an unstable sort would reshuffle them, with equal keys in descending
// description order so that sorting them by anything else shows.
func TestOrderingByLocationIsStable(t *testing.T) {
	var outcomes []Outcome
	var want []string
	for i := 19; i >= 0; i-- {
		desc := fmt.Sprintf("m%02d", i)
		outcomes = append(outcomes, Outcome{Mutant: Mutant{File: "a.tf", Line: 1 + i%2, Description: desc}})
	}
	for _, line := range []int{1, 2} {
		for _, o := range outcomes {
			if o.Mutant.Line == line {
				want = append(want, o.Mutant.Description)
			}
		}
	}
	if got := descriptions(Report{Outcomes: outcomes}.Survivors()); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestNewTestIDJoinsFileStemAndRunName(t *testing.T) {
	if got := NewTestID("naming", "rejects_empty"); got != "naming::rejects_empty" {
		t.Fatalf("got %q", got)
	}
}

func scoreReport(killed, survived int, others ...Outcome) Report {
	var r Report
	n := 0
	add := func(o Outcome) { n++; o.Mutant = mutant(n); r.Outcomes = append(r.Outcomes, o) }
	for range killed {
		add(Outcome{Killed: true})
	}
	for range survived {
		add(Outcome{})
	}
	for _, o := range others {
		add(o)
	}
	return r
}

func TestScore(t *testing.T) {
	equivalent := Outcome{}
	r := scoreReport(3, 1, Outcome{Invalid: true}, Outcome{Killed: true, TimedOut: true}, equivalent)
	r.Equivalents = Equivalents{EquivalentOf(r.Module, r.Outcomes[len(r.Outcomes)-1].Mutant): {}}
	// killed 4 (timeout included), survivors 1; the invalid and the declared equivalent are out.
	if got := r.Score(); got != 80 {
		t.Errorf("score %v, want 80", got)
	}
	if got := scoreReport(0, 0).Score(); got != 100 {
		t.Errorf("empty module scores %v, want 100", got)
	}
	if got := scoreReport(0, 0, Outcome{Invalid: true}).Score(); got != 100 {
		t.Errorf("only invalid mutants score %v, want 100", got)
	}
	if got := scoreReport(1, 1).Score(); got != 50 {
		t.Errorf("as many killed as survivors scores %v, want 50", got)
	}
	if got := scoreReport(0, 2).Score(); got != 0 {
		t.Errorf("only survivors score %v, want 0", got)
	}
}

func TestPassesWith(t *testing.T) {
	survivor := scoreReport(4, 1) // score 80, one survivor
	at80, at81 := 80.0, 81.0
	if survivor.PassesWith(nil) {
		t.Error("without a threshold any survivor fails")
	}
	if !scoreReport(2, 0).PassesWith(nil) {
		t.Error("without a threshold and without survivors it passes")
	}
	if !survivor.PassesWith(&at80) || survivor.PassesWith(&at81) {
		t.Error("with a threshold the score decides")
	}
}

func TestPassesAtThresholdBoundary(t *testing.T) {
	r := scoreReport(4, 1) // exactly 80
	tests := []struct {
		threshold float64
		want      bool
	}{{80, true}, {80.1, false}, {79.9, true}, {0, true}, {100, false}}
	for _, tc := range tests {
		if got := r.PassesAt(tc.threshold); got != tc.want {
			t.Errorf("PassesAt(%v) = %v, want %v", tc.threshold, got, tc.want)
		}
	}
	if !scoreReport(0, 0).PassesAt(100) {
		t.Error("an empty module must pass even 100")
	}
}
