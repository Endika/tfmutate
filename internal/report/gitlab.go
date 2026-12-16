package report

import (
	"bytes"
	"encoding/json"
)

type gitlabIssue struct {
	Description string         `json:"description"`
	CheckName   string         `json:"check_name"`
	Fingerprint string         `json:"fingerprint"`
	Severity    string         `json:"severity"`
	Location    gitlabLocation `json:"location"`
}

type gitlabLocation struct {
	Path  string      `json:"path"`
	Lines gitlabLines `json:"lines"`
}

type gitlabLines struct {
	Begin int `json:"begin"`
}

// GitLab renders a GitLab Code Quality report across all modules: one issue per surviving mutant
// (major) and per timeout (minor).
func GitLab(mods []Module, _ Options) ([]byte, error) {
	issues := []gitlabIssue{}
	for _, e := range allFindings(mods) {
		check, severity := "tfmutate.surviving-mutant", "major"
		if e.status == statusTimeout {
			check, severity = "tfmutate.timeout", "minor"
		}
		issues = append(issues, gitlabIssue{
			Description: message(e.entry), CheckName: check, Severity: severity,
			Fingerprint: fingerprint(e.mod, e.Mutant),
			Location: gitlabLocation{
				Path: e.mod.path(e.Mutant.File), Lines: gitlabLines{Begin: e.Mutant.Line},
			},
		})
	}
	return marshal(issues)
}

func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
