// Package report renders a domain.Report in machine-readable formats for CI
// systems. Every format is a pure function from the report to bytes.
package report

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"math"
	"path"
	"slices"
	"strconv"

	"github.com/Endika/tfmutate/internal/domain"
)

// Module is the report of one module and where it lives.
type Module struct {
	Report domain.Report
	// Dir is the module directory as seen from where CI runs, with forward
	// slashes: Mutant.File is relative to it.
	Dir string
	// FailUnder is the score threshold in percent the module is held to;
	// nil means any surviving mutant fails it.
	FailUnder *float64
}

// name is how the module is told apart from others: its directory when known,
// else the module's own name.
func (m Module) name() string {
	if m.Dir != "" && m.Dir != "." {
		return m.Dir
	}
	return m.Report.Module
}

func (m Module) path(file string) string { return path.Join(m.Dir, file) }

// Options carries what a report needs besides the modules.
type Options struct {
	// Version is the tfmutate version, for formats that name their tool.
	Version string
	// Matrix includes the kill-matrix findings where a format has them.
	Matrix bool
}

// Render writes the report of mods in the named format.
func Render(format string, mods []Module, o Options) ([]byte, error) {
	fn, ok := formats[format]
	if !ok {
		return nil, fmt.Errorf("unknown report format %q", format)
	}
	return fn(mods, o)
}

// Known reports whether format is one Render supports.
func Known(format string) bool { _, ok := formats[format]; return ok }

// Formats returns the supported format names, sorted.
func Formats() []string {
	return slices.Sorted(maps.Keys(formats))
}

// FormatScore renders a score in percent truncated down to one decimal, so a
// score never looks like it reaches a threshold it misses.
func FormatScore(score float64) string {
	return strconv.FormatFloat(math.Floor(score*10)/10, 'f', 1, 64)
}

// FormatThreshold renders a --fail-under percentage as given.
func FormatThreshold(failUnder float64) string {
	return strconv.FormatFloat(failUnder, 'f', -1, 64)
}

var formats = map[string]func([]Module, Options) ([]byte, error){
	"json":     JSON,
	"junit":    JUnit,
	"gitlab":   GitLab,
	"sarif":    SARIF,
	"github":   GitHub,
	"markdown": Markdown,
}

type status string

const (
	statusKilled     status = "killed"
	statusSurvived   status = "survived"
	statusEquivalent status = "equivalent"
	statusInvalid    status = "invalid"
	statusTimeout    status = "timeout"
)

// entry is an outcome with its one status. A timed-out mutant counts as
// killed in the domain; here it has its own status so nothing is counted twice.
type entry struct {
	domain.Outcome
	status status
}

// entries classifies every outcome, ordered by file and then line; mutants on
// the same line keep their generation order.
func entries(r domain.Report) []entry {
	equivalent := map[domain.MutantID]bool{}
	for _, o := range r.AcceptedEquivalents() {
		equivalent[o.Mutant.ID()] = true
	}
	out := make([]entry, len(r.Outcomes))
	for i, o := range r.Outcomes {
		out[i] = entry{o, classify(o, equivalent)}
	}
	slices.SortStableFunc(out, func(a, b entry) int {
		return domain.CompareLocation(a.Outcome, b.Outcome)
	})
	return out
}

func classify(o domain.Outcome, equivalent map[domain.MutantID]bool) status {
	switch {
	case o.TimedOut:
		return statusTimeout
	case o.Invalid:
		return statusInvalid
	case o.Killed:
		return statusKilled
	case equivalent[o.Mutant.ID()]:
		return statusEquivalent
	}
	return statusSurvived
}

func only(es []entry, wanted ...status) []entry {
	return slices.DeleteFunc(slices.Clone(es), func(e entry) bool {
		return !slices.Contains(wanted, e.status)
	})
}

// findings are the entries CI should flag: survivors, then timeouts.
func findings(es []entry) []entry {
	return slices.Concat(only(es, statusSurvived), only(es, statusTimeout))
}

type counts struct {
	Total      int `json:"total"`
	Killed     int `json:"killed"`
	Survived   int `json:"survived"`
	Equivalent int `json:"equivalent"`
	Invalid    int `json:"invalid"`
	TimedOut   int `json:"timed_out"`
	Cached     int `json:"cached"`
}

func count(es []entry) counts {
	c := counts{Total: len(es)}
	for _, e := range es {
		switch e.status {
		case statusKilled:
			c.Killed++
		case statusSurvived:
			c.Survived++
		case statusEquivalent:
			c.Equivalent++
		case statusInvalid:
			c.Invalid++
		case statusTimeout:
			c.TimedOut++
		}
		if e.Cached {
			c.Cached++
		}
	}
	return c
}

// fingerprint identifies a finding across runs: it depends on where the
// mutant is and what it does, not on the order of the run.
func fingerprint(mod Module, m domain.Mutant) string {
	sum := sha256.Sum256([]byte(mod.Report.Module + "\x00" + mod.path(m.File) + "\x00" +
		strconv.Itoa(m.Line) + "\x00" + m.Description))
	return hex.EncodeToString(sum[:])
}

// located is a finding together with the module it belongs to.
type located struct {
	mod Module
	entry
}

// allFindings lists the findings of every module, module after module.
func allFindings(mods []Module) []located {
	var out []located
	for _, m := range mods {
		for _, e := range findings(entries(m.Report)) {
			out = append(out, located{m, e})
		}
	}
	return out
}

func message(e entry) string {
	if e.status == statusTimeout {
		return "Mutant timed out: " + e.Mutant.Description
	}
	return "Surviving mutant: " + e.Mutant.Description
}
