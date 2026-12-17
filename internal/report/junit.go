package report

import (
	"encoding/xml"
)

type junitSuites struct {
	XMLName  xml.Name     `xml:"testsuites"`
	Tests    int          `xml:"tests,attr"`
	Failures int          `xml:"failures,attr"`
	Errors   int          `xml:"errors,attr"`
	Skipped  int          `xml:"skipped,attr"`
	Suites   []junitSuite `xml:"testsuite"`
}

type junitSuite struct {
	Name     string      `xml:"name,attr"`
	Tests    int         `xml:"tests,attr"`
	Failures int         `xml:"failures,attr"`
	Errors   int         `xml:"errors,attr"`
	Skipped  int         `xml:"skipped,attr"`
	Cases    []junitCase `xml:"testcase"`
}

type junitCase struct {
	ClassName string        `xml:"classname,attr"`
	Name      string        `xml:"name,attr"`
	Failure   *junitProblem `xml:"failure,omitempty"`
	Skipped   *junitProblem `xml:"skipped,omitempty"`
}

type junitProblem struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr,omitempty"`
	Body    string `xml:",chardata"`
}

// JUnit renders one test suite per module and one test case per mutant:
// survivors fail, the mutants that prove nothing (equivalent, invalid, timed
// out) are skipped, killed pass.
func JUnit(mods []Module, _ Options) ([]byte, error) {
	all := junitSuites{Suites: make([]junitSuite, len(mods))}
	for i, m := range mods {
		s := junitModule(m)
		all.Suites[i] = s
		all.Tests += s.Tests
		all.Failures += s.Failures
		all.Skipped += s.Skipped
	}
	body, err := xml.MarshalIndent(all, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), append(body, '\n')...), nil
}

func junitModule(m Module) junitSuite {
	r := m.Report
	es := entries(r)
	c := count(es)
	suite := junitSuite{
		Name: m.name(), Tests: c.Total, Failures: c.Survived,
		Skipped: c.Equivalent + c.Invalid + c.TimedOut,
	}
	for _, e := range es {
		name := m.path(e.Mutant.Location()) + " " + e.Mutant.Description
		tc := junitCase{ClassName: r.Module, Name: name}
		switch e.status {
		case statusSurvived:
			tc.Failure = &junitProblem{
				Message: e.Mutant.Description, Type: "SurvivedMutant",
				Body: e.Mutant.SourceLine + "\n-> " + e.Mutant.Description,
			}
		case statusEquivalent:
			tc.Skipped = &junitProblem{Message: "declared equivalent"}
		case statusInvalid:
			tc.Skipped = &junitProblem{Message: "mutated module fails terraform validate"}
		case statusTimeout:
			tc.Skipped = &junitProblem{Message: "timed out"}
		}
		suite.Cases = append(suite.Cases, tc)
	}
	return suite
}
