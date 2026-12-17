// Package domain holds the pure model of Terraform mutation testing: value
// objects, policies and the ports the application layer depends on. It performs
// no I/O.
package domain

import (
	"cmp"
	"context"
	"slices"
	"strconv"
)

// Mutant is a single, deliberate change to one file of a module.
type Mutant struct {
	File        string
	Line        int
	Description string
	SourceLine  string
	MutatedText string
}

// Location returns "file:line".
func (m Mutant) Location() string { return m.File + ":" + strconv.Itoa(m.Line) }

// MutantID identifies a mutant within a run. Descriptions are unique per line
// (repeats get a " #n" suffix), so the mutated text adds nothing to it.
type MutantID struct {
	File        string
	Line        int
	Description string
}

// ID returns the identity of the mutant.
func (m Mutant) ID() MutantID {
	return MutantID{File: m.File, Line: m.Line, Description: m.Description}
}

// EquivalentMutant is a mutant declared as behaviour-preserving, identified by
// its source text rather than its line number so that unrelated edits above it
// do not invalidate the declaration.
type EquivalentMutant struct {
	Module, File, Description, SourceLine string
}

// EquivalentOf builds the declaration key for a mutant of the given module.
func EquivalentOf(module string, m Mutant) EquivalentMutant {
	return EquivalentMutant{
		Module: module, File: m.File, Description: m.Description, SourceLine: m.SourceLine,
	}
}

// Equivalents is a set of declared equivalent mutants.
type Equivalents map[EquivalentMutant]struct{}

// TestID identifies one run block of a test file: "<file stem>::<run name>".
type TestID string

// NewTestID builds the id of the run named run in the test file whose name,
// without its extension, is stem.
func NewTestID(stem, run string) TestID { return TestID(stem + "::" + run) }

// Replacement substitutes the text of one file of a module.
type Replacement struct{ File, Text string }

// TestRunResult is the outcome of running the whole suite once.
type TestRunResult struct {
	Passed, TimedOut bool
	// Invalid: the suite failed without running any failing test and
	// `terraform validate` rejects the mutated module, so the mutant is broken
	// rather than detected.
	Invalid      bool
	FailingTests []TestID
}

// Outcome records whether the suite detected a mutant, and which tests did.
// KilledBy is complete only when each test runs in isolation; otherwise it may
// hold just the first failing test, or none if the suite failed before running
// any test.
type Outcome struct {
	Mutant           Mutant
	Killed, TimedOut bool
	// Invalid mutants are neither killed nor survivors: Killed is false.
	Invalid  bool
	KilledBy []TestID
	Cached   bool // the verdict came from the cache, nothing was run
}

// OutcomeFrom derives the outcome of a mutant from a suite run. A timeout
// counts as a kill; an invalid mutant is no kill at all.
func OutcomeFrom(m Mutant, r TestRunResult) Outcome {
	if r.Invalid && !r.TimedOut {
		return Outcome{Mutant: m, Invalid: true}
	}
	return Outcome{
		Mutant: m, Killed: !r.Passed || r.TimedOut, TimedOut: r.TimedOut,
		KilledBy: slices.Clone(r.FailingTests),
	}
}

// KillMatrix records which tests detect which mutants. Findings are candidates
// for review, not tests to delete: a test may protect behaviour that the
// available operators never mutate.
type KillMatrix struct {
	Tests []TestID
	Kills map[TestID]map[MutantID]struct{}
}

// BuildKillMatrix builds the matrix for tests from the outcomes' KilledBy.
func BuildKillMatrix(tests []TestID, outcomes []Outcome) KillMatrix {
	kills := make(map[TestID]map[MutantID]struct{}, len(tests))
	for _, t := range tests {
		kills[t] = map[MutantID]struct{}{}
	}
	for _, o := range outcomes {
		if o.Invalid {
			continue // a broken mutant says nothing about any test
		}
		for _, t := range o.KilledBy {
			if kills[t] == nil {
				kills[t] = map[MutantID]struct{}{}
			}
			kills[t][o.Mutant.ID()] = struct{}{}
		}
	}
	return KillMatrix{Tests: slices.Clone(tests), Kills: kills}
}

// Duplicates returns groups of tests that detect exactly the same, non-empty
// set of mutants, in order of first appearance in Tests.
func (k KillMatrix) Duplicates() [][]TestID {
	var groups [][]TestID
	var keys []map[MutantID]struct{}
	for _, t := range k.Tests {
		own := k.Kills[t]
		if len(own) == 0 {
			continue
		}
		i := slices.IndexFunc(keys, func(key map[MutantID]struct{}) bool { return sameSet(key, own) })
		if i < 0 {
			keys = append(keys, own)
			groups = append(groups, []TestID{t})
			continue
		}
		groups[i] = append(groups[i], t)
	}
	var out [][]TestID
	for _, g := range groups {
		if len(g) > 1 {
			out = append(out, g)
		}
	}
	return out
}

// Subsumed returns (test, wider) pairs where the kills of test are a strict
// subset of those of wider, the first such test in Tests order.
func (k KillMatrix) Subsumed() [][2]TestID {
	var pairs [][2]TestID
	for _, t := range k.Tests {
		own := k.Kills[t]
		if len(own) == 0 {
			continue
		}
		for _, other := range k.Tests {
			if other != t && len(own) < len(k.Kills[other]) && subset(own, k.Kills[other]) {
				pairs = append(pairs, [2]TestID{t, other})
				break
			}
		}
	}
	return pairs
}

// WithoutKills returns the tests that detect no mutant.
func (k KillMatrix) WithoutKills() []TestID {
	var out []TestID
	for _, t := range k.Tests {
		if len(k.Kills[t]) == 0 {
			out = append(out, t)
		}
	}
	return out
}

func subset(a, b map[MutantID]struct{}) bool {
	for m := range a {
		if _, ok := b[m]; !ok {
			return false
		}
	}
	return true
}

func sameSet(a, b map[MutantID]struct{}) bool { return len(a) == len(b) && subset(a, b) }

// Report is the result of mutation testing one module.
type Report struct {
	Module      string
	Outcomes    []Outcome
	Equivalents Equivalents
	Tests       []TestID
	Scope       string
}

// Killed returns the detected mutants, including those that timed out.
func (r Report) Killed() []Outcome {
	return r.filter(func(o Outcome) bool { return o.Killed && !o.Invalid })
}

// Invalid returns the mutants that do not pass `terraform validate`: broken,
// not detected. They are ordered by file and line.
func (r Report) Invalid() []Outcome {
	return byLocation(r.filter(func(o Outcome) bool { return o.Invalid }))
}

// TimedOut returns the mutants whose run timed out, ordered by file and line.
func (r Report) TimedOut() []Outcome {
	return byLocation(r.filter(func(o Outcome) bool { return o.TimedOut }))
}

// Cached returns the mutants whose verdict came from the cache.
func (r Report) Cached() []Outcome { return r.filter(func(o Outcome) bool { return o.Cached }) }

// AcceptedEquivalents returns the undetected mutants declared as equivalent.
func (r Report) AcceptedEquivalents() []Outcome {
	return r.filter(func(o Outcome) bool { return !o.Killed && !o.Invalid && r.isEquivalent(o) })
}

// Survivors returns the undetected mutants not declared as equivalent, ordered
// by file and line.
func (r Report) Survivors() []Outcome {
	return byLocation(r.filter(func(o Outcome) bool {
		return !o.Killed && !o.Invalid && !r.isEquivalent(o)
	}))
}

// byLocation orders outcomes by file and then line; mutants on the same line
// keep the order in which they were generated.
func byLocation(outcomes []Outcome) []Outcome {
	slices.SortStableFunc(outcomes, CompareLocation)
	return outcomes
}

// CompareLocation orders outcomes by file and then line.
func CompareLocation(a, b Outcome) int {
	return cmp.Or(
		cmp.Compare(a.Mutant.File, b.Mutant.File),
		cmp.Compare(a.Mutant.Line, b.Mutant.Line),
	)
}

// Passed reports whether no undeclared mutant survived.
func (r Report) Passed() bool { return len(r.Survivors()) == 0 }

// Score is the mutation score in percent: killed over killed plus survivors.
// Equivalent and invalid mutants count for neither; with none left it is 100.
func (r Report) Score() float64 {
	killed, survived := len(r.Killed()), len(r.Survivors())
	if killed+survived == 0 {
		return 100
	}
	return float64(100*killed) / float64(killed+survived)
}

// PassesAt reports whether the score reaches threshold, a percentage.
func (r Report) PassesAt(threshold float64) bool { return r.Score() >= threshold }

// PassesWith applies the pass rule: with no threshold any surviving mutant
// fails; with one, the score must reach it.
func (r Report) PassesWith(failUnder *float64) bool {
	if failUnder == nil {
		return r.Passed()
	}
	return r.PassesAt(*failUnder)
}

// Matrix builds the kill matrix of the report.
func (r Report) Matrix() KillMatrix { return BuildKillMatrix(r.Tests, r.Outcomes) }

func (r Report) isEquivalent(o Outcome) bool {
	_, ok := r.Equivalents[EquivalentOf(r.Module, o.Mutant)]
	return ok
}

func (r Report) filter(keep func(Outcome) bool) []Outcome {
	var out []Outcome
	for _, o := range r.Outcomes {
		if keep(o) {
			out = append(out, o)
		}
	}
	return out
}

// Operator produces mutants for one file's text.
type Operator interface {
	Mutate(file string, src []byte) ([]Mutant, error)
}

// TestRunner runs a module's test suite; a nil Replacement is the baseline.
type TestRunner interface {
	Run(ctx context.Context, r *Replacement) (TestRunResult, error)
}

// RunnerFactory creates independent runners so mutants can run in parallel.
type RunnerFactory interface {
	Create(ctx context.Context, module string, worker int) (TestRunner, error)
	// Isolated reports whether every test runs in its own file; verdicts
	// cached under one mode must not be reused under the other.
	Isolated() bool
}

// ChangeDetector reports the lines changed since a reference; all is true when
// the whole module must run.
type ChangeDetector interface {
	ChangedLines(module, since string) (lines map[string]map[int]bool, all bool, err error)
}

// ModuleSource reads the parts of a module that mutation testing works on.
type ModuleSource interface {
	// Files returns {file name: text} of the module's top-level .tf files.
	Files(module string) (map[string][]byte, error)
	// Tests returns {file name: text} of the module's test files.
	Tests(module string) (map[string][]byte, error)
	// TestIDs returns the identifiers of the module's test runs.
	TestIDs(module string) ([]TestID, error)
}

// EquivalentsRepository loads the declared equivalent mutants.
type EquivalentsRepository interface {
	Load() (Equivalents, error)
}
