package report

type sarifLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool    sarifTool     `json:"tool"`
	Results []sarifResult `json:"results"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name           string      `json:"name"`
	Version        string      `json:"version"`
	InformationURI string      `json:"informationUri"`
	Rules          []sarifRule `json:"rules"`
}

type sarifRule struct {
	ID               string    `json:"id"`
	ShortDescription sarifText `json:"shortDescription"`
}

type sarifText struct {
	Text string `json:"text"`
}

type sarifResult struct {
	RuleID              string            `json:"ruleId"`
	Level               string            `json:"level"`
	Message             sarifText         `json:"message"`
	Locations           []sarifLocation   `json:"locations"`
	PartialFingerprints map[string]string `json:"partialFingerprints"`
}

type sarifLocation struct {
	PhysicalLocation struct {
		ArtifactLocation struct {
			URI string `json:"uri"`
		} `json:"artifactLocation"`
		Region struct {
			StartLine int `json:"startLine"`
		} `json:"region"`
	} `json:"physicalLocation"`
}

// SARIF renders a SARIF 2.1.0 log, the format of GitHub code scanning: an
// error per surviving mutant and a warning per timeout.
func SARIF(mods []Module, o Options) ([]byte, error) {
	results := []sarifResult{}
	for _, e := range allFindings(mods) {
		rule, level := "surviving-mutant", "error"
		if e.status == statusTimeout {
			rule, level = "mutant-timeout", "warning"
		}
		var loc sarifLocation
		loc.PhysicalLocation.ArtifactLocation.URI = e.mod.path(e.Mutant.File)
		loc.PhysicalLocation.Region.StartLine = e.Mutant.Line
		results = append(results, sarifResult{
			RuleID: rule, Level: level, Message: sarifText{message(e.entry)},
			Locations:           []sarifLocation{loc},
			PartialFingerprints: map[string]string{"tfmutate/v1": fingerprint(e.mod, e.Mutant)},
		})
	}
	return marshal(sarifLog{
		Schema:  "https://json.schemastore.org/sarif-2.1.0.json",
		Version: "2.1.0",
		Runs: []sarifRun{{
			Tool: sarifTool{Driver: sarifDriver{
				Name: "tfmutate", Version: o.Version,
				InformationURI: "https://github.com/Endika/tfmutate",
				Rules: []sarifRule{
					{ID: "surviving-mutant", ShortDescription: sarifText{"A mutant survived the tests"}},
					{ID: "mutant-timeout", ShortDescription: sarifText{"The tests timed out on a mutant"}},
				},
			}},
			Results: results,
		}},
	})
}
