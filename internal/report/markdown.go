package report

import (
	"fmt"
	"slices"
	"strings"
)

var cellEscaper = strings.NewReplacer("|", `\|`, "<", "&lt;", "\r\n", " ", "\n", " ", "\r", " ")

// Markdown renders a short summary for a job summary or a merge request
// comment, one section per module: a heading with the killed count as the
// text report gives it (timeouts included) and the score, then a table of what needs
// attention.
func Markdown(mods []Module, _ Options) ([]byte, error) {
	sections := make([]string, len(mods))
	for i, m := range mods {
		sections[i] = markdownModule(m)
	}
	return []byte(strings.Join(sections, "\n")), nil
}

func markdownModule(m Module) string {
	r := m.Report
	es := entries(r)
	var b strings.Builder
	fmt.Fprintf(&b, "## tfmutate: %s, %d/%d mutants killed, score %s%%%s\n\n",
		cellEscaper.Replace(m.name()), len(r.Killed()), len(es), FormatScore(r.Score()), verdict(m))
	attention := slices.Concat(findings(es), only(es, statusInvalid))
	if len(attention) == 0 {
		b.WriteString("All mutants killed.\n")
		return b.String()
	}
	b.WriteString("| Status | Location | Description |\n|---|---|---|\n")
	for _, e := range attention {
		fmt.Fprintf(&b, "| %s | `%s:%d` | %s |\n", label(e.status),
			m.path(e.Mutant.File), e.Mutant.Line, cellEscaper.Replace(e.Mutant.Description))
	}
	return b.String()
}

// verdict is the threshold and whether the module meets it; empty without one.
func verdict(m Module) string {
	if m.FailUnder == nil {
		return ""
	}
	result := "failed"
	if m.Report.PassesWith(m.FailUnder) {
		result = "passed"
	}
	return fmt.Sprintf(" (fail under %s%%: %s)", FormatThreshold(*m.FailUnder), result)
}

func label(s status) string {
	switch s {
	case statusSurvived:
		return "survived"
	case statusTimeout:
		return "timed out"
	}
	return "invalid"
}
