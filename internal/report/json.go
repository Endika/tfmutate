package report

import (
	"github.com/Endika/tfmutate/internal/domain"
)

type jsonDoc struct {
	Passed  bool         `json:"passed"`
	Modules []jsonReport `json:"modules"`
}

type jsonReport struct {
	Module    string       `json:"module"`
	Path      string       `json:"path"` // tells apart two modules with the same name
	Scope     string       `json:"scope"`
	Passed    bool         `json:"passed"`
	Score     float64      `json:"score"`
	FailUnder *float64     `json:"fail_under,omitempty"`
	Counts    counts       `json:"counts"`
	Mutants   []jsonMutant `json:"mutants"`
	Matrix    *jsonMatrix  `json:"matrix,omitempty"`
}

type jsonMutant struct {
	File        string   `json:"file"`
	Line        int      `json:"line"`
	Description string   `json:"description"`
	Status      status   `json:"status"`
	KilledBy    []string `json:"killed_by"`
	Cached      bool     `json:"cached"`
}

type jsonMatrix struct {
	Duplicates   [][]string     `json:"duplicates"`
	Subsumed     []jsonSubsumed `json:"subsumed"`
	WithoutKills []string       `json:"without_kills"`
}

type jsonSubsumed struct {
	Test  string `json:"test"`
	Wider string `json:"wider"`
}

// JSON renders the complete result: per module its counts, every mutant with
// its status and, with Options.Matrix, the kill-matrix findings. "killed"
// excludes timeouts, which have their own count and status.
func JSON(mods []Module, o Options) ([]byte, error) {
	doc := jsonDoc{Passed: true, Modules: make([]jsonReport, len(mods))}
	for i, m := range mods {
		doc.Modules[i] = jsonModule(m, o)
		doc.Passed = doc.Passed && m.Report.PassesWith(m.FailUnder)
	}
	return marshal(doc)
}

func jsonModule(m Module, o Options) jsonReport {
	r := m.Report
	es := entries(r)
	doc := jsonReport{
		Module: r.Module, Path: m.Dir, Scope: r.Scope, Passed: m.Report.PassesWith(m.FailUnder),
		Score: r.Score(), FailUnder: m.FailUnder,
		Counts: count(es), Mutants: make([]jsonMutant, len(es)),
	}
	for i, e := range es {
		doc.Mutants[i] = jsonMutant{
			File: m.path(e.Mutant.File), Line: e.Mutant.Line, Description: e.Mutant.Description,
			Status: e.status, KilledBy: testNames(e.KilledBy), Cached: e.Cached,
		}
	}
	if o.Matrix {
		doc.Matrix = matrixDoc(r.Matrix())
	}
	return doc
}

func matrixDoc(km domain.KillMatrix) *jsonMatrix {
	m := &jsonMatrix{
		Duplicates:   [][]string{},
		Subsumed:     []jsonSubsumed{},
		WithoutKills: testNames(km.WithoutKills()),
	}
	for _, g := range km.Duplicates() {
		m.Duplicates = append(m.Duplicates, testNames(g))
	}
	for _, p := range km.Subsumed() {
		m.Subsumed = append(m.Subsumed, jsonSubsumed{Test: string(p[0]), Wider: string(p[1])})
	}
	return m
}

// testNames converts test ids; the result is never nil, so JSON gets [] not null.
func testNames(ids []domain.TestID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = string(id)
	}
	return out
}
