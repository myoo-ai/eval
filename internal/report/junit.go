package report

import (
	"cmp"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
)

type junitSuites struct {
	XMLName  xml.Name     `xml:"testsuites"`
	Name     string       `xml:"name,attr"`
	Tests    int          `xml:"tests,attr"`
	Failures int          `xml:"failures,attr"`
	Skipped  int          `xml:"skipped,attr"`
	Suites   []junitSuite `xml:"testsuite"`
}

type junitSuite struct {
	Name     string      `xml:"name,attr"`
	Tests    int         `xml:"tests,attr"`
	Failures int         `xml:"failures,attr"`
	Skipped  int         `xml:"skipped,attr"`
	Cases    []junitCase `xml:"testcase"`
}

type junitCase struct {
	Name      string        `xml:"name,attr"`
	Classname string        `xml:"classname,attr"`
	Failure   *junitFailure `xml:"failure,omitempty"`
	Skipped   *struct{}     `xml:"skipped,omitempty"`
}

type junitFailure struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Body    string `xml:",cdata"`
}

// JUnit writes one testcase per case, harness and arm, grouped in one
// testsuite per harness. A testcase fails when a scored run failed, which
// includes runs ended by a limit, or a run ended in error. It is skipped
// when no run was scored.
func JUnit(w io.Writer, r *Report) error {
	out := junitSuites{Name: cmp.Or(r.Suite, "eval")}
	for _, h := range r.Harnesses {
		s := junitSuite{Name: out.Name + "." + h}
		for _, c := range r.Cells {
			if c.Harness != h {
				continue
			}
			jc := junitCase{Name: c.Case + " [" + c.Arm + "]", Classname: s.Name + "." + c.Arm}
			switch {
			case c.Passed < c.Scored || c.Errored():
				jc.Failure = &junitFailure{Message: failureMessage(c), Type: "eval", Body: failureBody(r, c)}
				s.Failures++
			case c.Scored == 0:
				jc.Skipped = &struct{}{}
				s.Skipped++
			}
			s.Cases = append(s.Cases, jc)
		}
		s.Tests = len(s.Cases)
		out.Tests += s.Tests
		out.Failures += s.Failures
		out.Skipped += s.Skipped
		out.Suites = append(out.Suites, s)
	}
	data, err := xml.MarshalIndent(out, "", "  ")
	if err != nil {
		return fmt.Errorf("encode junit report of suite %s: %w", out.Name, err)
	}
	if _, err := io.WriteString(w, xml.Header+string(data)+"\n"); err != nil {
		return fmt.Errorf("write junit report: %w", err)
	}
	return nil
}

func failureMessage(c Cell) string {
	var parts []string
	if failed := c.Scored - c.Passed; failed > 0 {
		parts = append(parts, fmt.Sprintf("%d of %d scored runs failed", failed, c.Scored))
	}
	if c.Errors > 0 {
		parts = append(parts, fmt.Sprintf("%d run(s) errored", c.Errors))
	}
	if c.Timeouts > 0 {
		parts = append(parts, fmt.Sprintf("%d run(s) hit the timeout", c.Timeouts))
	}
	if c.TokenLimits > 0 {
		parts = append(parts, fmt.Sprintf("%d run(s) hit the token limit", c.TokenLimits))
	}
	return strings.Join(parts, ", ")
}

func failureBody(r *Report, c Cell) string {
	var b strings.Builder
	for _, e := range c.RunErrors {
		b.WriteString(e + "\n")
	}
	for _, f := range r.Diagnostics.FailedGrades {
		if f.Case == c.Case && f.Harness == c.Harness && f.Arm == c.Arm {
			fmt.Fprintf(&b, "run %d %s %s: %s\n", f.Index+1, f.Grader, f.Status, oneLine(f.Detail, 500))
		}
	}
	return b.String()
}
