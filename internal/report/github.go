package report

import (
	"strconv"
	"strings"
)

var (
	dataEscaper     = strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A")
	propertyEscaper = strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A", ":", "%3A", ",", "%2C")
)

// GitHub renders GitHub Actions workflow commands that annotate the changed
// files: an error per surviving mutant and a warning per timeout.
func GitHub(mods []Module, _ Options) ([]byte, error) {
	var b strings.Builder
	for _, e := range allFindings(mods) {
		level, title := "error", "Surviving mutant"
		if e.status == statusTimeout {
			level, title = "warning", "Mutant timed out"
		}
		b.WriteString("::" + level +
			" file=" + propertyEscaper.Replace(e.mod.path(e.Mutant.File)) +
			",line=" + strconv.Itoa(e.Mutant.Line) +
			",title=" + propertyEscaper.Replace(title) +
			"::" + dataEscaper.Replace(e.Mutant.Description) + "\n")
	}
	return []byte(b.String()), nil
}
