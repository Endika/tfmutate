package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/Endika/tfmutate/internal/domain"
	"github.com/Endika/tfmutate/internal/report"
)

// render formats the report: a header per module, then SURVIVED, INVALID
// and TIMEOUT lines.
// Header suffixes, only when non-zero and always in this order: invalid,
// timed out, cached, then the score when a threshold applies.
// Detail lines: SURVIVED, INVALID, TIMEOUT.
func render(r domain.Report, matrix bool) string { return renderAs(r, r.Module, matrix, nil) }

// renderAs is render with another module name in the header. The report keeps
// its own name: declared equivalents are matched against it.
func renderAs(r domain.Report, name string, matrix bool, failUnder *float64) string {
	total := len(r.Outcomes)
	scope := ""
	if r.Scope != "" {
		scope = " (changes since " + r.Scope + ")"
	}
	if total == 0 {
		return name + ": nothing to mutate" + scope
	}
	timedOut := r.TimedOut()
	header := fmt.Sprintf("%s: %d/%d mutants killed%s, %d declared equivalent",
		name, len(r.Killed()), total, scope, len(r.AcceptedEquivalents()))
	invalid := r.Invalid()
	if len(invalid) > 0 {
		header += fmt.Sprintf(", %d invalid", len(invalid))
	}
	if len(timedOut) > 0 {
		header += fmt.Sprintf(", %d timed out", len(timedOut))
	}
	if cached := len(r.Cached()); cached > 0 {
		header += fmt.Sprintf(", %d cached", cached)
	}
	if failUnder != nil {
		header += fmt.Sprintf(", score %s%% (fail under %s%%)",
			report.FormatScore(r.Score()), report.FormatThreshold(*failUnder))
	}
	lines := []string{header}
	for _, o := range r.Survivors() {
		lines = append(lines, "  SURVIVED    "+o.Mutant.Location()+"  "+o.Mutant.Description)
	}
	for _, o := range invalid {
		lines = append(lines, "  INVALID     "+o.Mutant.Location()+"  "+o.Mutant.Description)
	}
	for _, o := range timedOut {
		lines = append(lines, "  TIMEOUT     "+o.Mutant.Location()+"  "+o.Mutant.Description)
	}
	if matrix {
		km := r.Matrix()
		lines = append(lines, "\nTest x mutant matrix (candidates for review):")
		var findings []string
		for _, group := range km.Duplicates() {
			ids := make([]string, len(group))
			for i, id := range group {
				ids[i] = string(id)
			}
			findings = append(findings, "  DUPLICATE   "+strings.Join(ids, " = "))
		}
		for _, p := range km.Subsumed() {
			findings = append(findings, "  SUBSUMED    "+string(p[0])+"  <  "+string(p[1]))
		}
		for _, t := range km.WithoutKills() {
			findings = append(findings, "  NO KILLS    "+string(t))
		}
		if len(findings) == 0 {
			findings = []string{"  none"}
		}
		lines = append(lines, findings...)
	}
	return strings.Join(lines, "\n")
}

// progressLine formats the per-mutant progress line printed to stderr.
func progressLine(o domain.Outcome, done, total int) string {
	status := "killed  "
	switch {
	case o.TimedOut:
		status = "TIMEOUT "
	case o.Invalid:
		status = "INVALID "
	case !o.Killed:
		status = "SURVIVED"
	}
	line := fmt.Sprintf("  [%d/%d] %s %s  %s",
		done, total, status, o.Mutant.Location(), o.Mutant.Description)
	if o.Cached {
		line += "  (cached)"
	}
	return line
}

// listedMutant is one --list record; field order is the output order.
type listedMutant struct {
	File          string `json:"file"`
	Line          int    `json:"line"`
	Description   string `json:"description"`
	SourceLine    string `json:"source_line"`
	MutatedSHA256 string `json:"mutated_sha256"`
	Module        string `json:"module,omitempty"`
}

// writeMutants writes one JSON object per mutant, compact and unescaped:
// no spaces and no escaping of non-ASCII characters.
func writeMutants(w io.Writer, module string, mutants []domain.Mutant) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, m := range mutants {
		sum := sha256.Sum256([]byte(m.MutatedText))
		rec := listedMutant{
			m.File, m.Line, m.Description, m.SourceLine, hex.EncodeToString(sum[:]), module,
		}
		if err := enc.Encode(rec); err != nil {
			return err
		}
	}
	return nil
}
