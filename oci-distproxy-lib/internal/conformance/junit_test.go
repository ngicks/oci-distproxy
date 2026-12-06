//go:build conformance

package conformance_test

import (
	"encoding/xml"
	"errors"
	"fmt"
	"os"
)

type junitReport struct {
	Suites []junitSuite `xml:"testsuite"`
}

type junitSuite struct {
	Cases []junitCase `xml:"testcase"`
}

type junitCase struct {
	Name    string        `xml:"name,attr"`
	Status  string        `xml:"status,attr"`
	Failure *junitFailure `xml:"failure"`
	Skipped *junitSkipped `xml:"skipped"`
}

type junitSkipped struct {
	Message string `xml:"message,attr"`
}

type junitFailure struct {
	Message string `xml:"message,attr"`
	Text    string `xml:",chardata"`
}

func (r junitReport) cases() []junitCase {
	var out []junitCase

	for _, s := range r.Suites {
		out = append(out, s.Cases...)
	}

	return out
}

func (r junitReport) failed() int {
	n := 0

	for _, tc := range r.cases() {
		if tc.Failure != nil {
			n++
		}
	}

	return n
}

func readJunit(path string) (junitReport, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return junitReport{}, err
	}

	var report junitReport
	if err := xml.Unmarshal(b, &report); err != nil {
		return junitReport{}, fmt.Errorf("decode %s: %w", path, err)
	}

	if len(report.Suites) == 0 {
		return junitReport{}, errors.New("decode " + path + ": no test suites")
	}

	return report, nil
}
