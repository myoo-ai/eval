package report

import (
	"bytes"
	"encoding/xml"
	"strings"
	"testing"

	"github.com/myoo-ai/eval/internal/result"
)

func TestText(t *testing.T) {
	var buf bytes.Buffer
	if err := Text(&buf, Build(fixture())); err != nil {
		t.Fatalf("Text: %v", err)
	}
	out := buf.String()
	if !strings.HasPrefix(out, "Verdicts\n") {
		t.Errorf("text report does not start with the verdicts:\n%s", out)
	}
	lines := strings.Split(out, "\n")
	if got := strings.Join(strings.Fields(lines[2]), " "); got != "inconclusive claude with without all 4 +0.500 [+0.167, +0.750] [+0.208, +0.750] 0.504" {
		t.Errorf("first verdict line = %q, want inconclusive over all 4 cases", got)
	}
	squashed := make([]string, len(lines))
	for i, l := range lines {
		squashed[i] = strings.Join(strings.Fields(l), " ")
	}
	flat := strings.Join(squashed, "\n")
	for _, want := range []string{
		"verdict harness treatment baseline scope n delta 95% CI 90% CI mde",
		"warning claude with vs without (all): mde 0.504 > margin 0.100",
		"runs 39 ok, 1 error, 1 skipped, cost $1.50\nscored runs ended by a limit 1 timeout, 1 tokens",
		"case harness arm ok/runs score outcome pass first pass^k pass@k flaky err tmo tok skip",
		"c1 claude without 3/3 0.17 0.17 0/3 0/3 no no 0 1 0 0",
		"c2 claude with 3/3 0.67 0.67 2/3 1/3 no yes flaky 0 0 0 0",
		"c2 claude without 3/3 0.00 0.00 0/3 0/3 no no 0 0 1 0",
		"harness arm runs first final tries pass try tmo tok d.first d.final d.tries d.pass try",
		"claude with 10 6/10 60% 7/10 70% 1.10 1.14 0 0 - - - -",
		"claude without 10 2/10 20% 2/10 20% 1.00 1.00 1 1 +40% +50% +0.10 +0.14",
		"claude with all 8 5/8 62% [31-86] 6/8 75% [41-93]",
		"claude with skill sql 5 3/5 60% [23-88] 5/5 100% [57-100]",
		"claude with query multi 3 2/3 67% [21-94] 2/3 67% [21-94]",
		"claude with pdf+sql router 1",
		"claude with all 3 1/3 33% [6-79]",
		"claude with consistency 1/4",
		"harness arm runs tok.in tok.out cost secs s/try turns tools added removed d.tok.in d.tok.out d.cost d.secs d.s/try d.turns d.tools d.added d.removed",
		"claude with 21 1300 200 $0.0100 10.0 9.5 5.0 3.0 12.0 2.0 - - - - - - - - -",
		"claude without 18 900 100 $0.0080 8.0 8.0 4.0 2.0 6.0 4.0 +400 +100 +0.0020 +2.0 +1.5 +1.0 +1.0 +6.0 -2.0",
		"harness arm outcome safety\nclaude with 0.80 1.00\nclaude without 0.25 1.00",
		"failed grades (17 of 17 shown)", "failures by grader: tests 11, lint 6",
		"c3 claude builds 4 passes in every arm, not discriminating",
		"c1 claude lint 6 fails in every arm, probably broken",
		"t1 claude without 2 pdf", "evil.example 2", "claude without 1 1 3",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("text report lacks %q:\n%s", want, out)
		}
	}
	for i, b := range buf.Bytes() {
		if b > 0x7e || (b < 0x20 && b != '\n') {
			t.Fatalf("text report has non-ASCII byte %#x at %d", b, i)
		}
	}
}

func TestMarkdown(t *testing.T) {
	var buf bytes.Buffer
	if err := Markdown(&buf, Build(fixture())); err != nil {
		t.Fatalf("Markdown: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"# demo report\n", "## Verdicts\n", "| verdict | harness |", "|---|---|", "---:|",
		"## Cases\n", "### failed grades", "tests did not hold second line",
		"## Tries\n", "| claude | without | 10 | 2/10 20% | 2/10 20% | 1.00 | 1.00 | 1 | 1 | +40% | +50% | +0.10 | +0.14 |",
		"| tok.in | tok.out |", "| claude | with | pdf+sql | router | 1 |",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("markdown report lacks %q:\n%s", want, out)
		}
	}
}

func TestSingleArm(t *testing.T) {
	res := fixture()
	res.Arms = res.Arms[:1]
	var runs []result.Run
	for _, r := range res.Runs {
		if r.Arm == "with" {
			runs = append(runs, r)
		}
	}
	res.Runs = runs
	var buf bytes.Buffer
	if err := Text(&buf, Build(res)); err != nil {
		t.Fatalf("Text: %v", err)
	}
	if !strings.Contains(buf.String(), "no verdict, the results have 1 arm(s)") {
		t.Errorf("single-arm report lacks the no verdict line:\n%s", buf.String())
	}
}

func TestJUnit(t *testing.T) {
	var buf bytes.Buffer
	if err := JUnit(&buf, Build(fixture())); err != nil {
		t.Fatalf("JUnit: %v", err)
	}
	var got junitSuites
	if err := xml.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("parse junit output: %v\n%s", err, buf.String())
	}
	if got.Tests != 16 || got.Failures != 6 || len(got.Suites) != 1 {
		t.Fatalf("junit tests=%d failures=%d suites=%d, want 16, 6, 1", got.Tests, got.Failures, len(got.Suites))
	}
	failures := map[string]string{}
	for _, c := range got.Suites[0].Cases {
		if c.Failure != nil {
			failures[c.Name] = c.Failure.Message + "\n" + c.Failure.Body
		}
	}
	tests := []struct{ name, want string }{
		{"c1 [without]", "3 of 3 scored runs failed, 1 run(s) hit the timeout"},
		{"c1 [without]", "run 1 hit the timeout limit on try 1"},
		{"c2 [without]", "1 run(s) hit the token limit"},
		{"c2 [with]", "1 of 3 scored runs failed"},
		{"c3 [with]", "1 run(s) errored"},
		{"c4 [without]", "run 1 tests fail"},
	}
	for _, tt := range tests {
		if !strings.Contains(failures[tt.name], tt.want) {
			t.Errorf("failure of %s = %q, want it to contain %q", tt.name, failures[tt.name], tt.want)
		}
	}
	if _, ok := failures["c1 [with]"]; ok {
		t.Error("c1 [with] failed, every run passed")
	}
}

func setOutcome(res *result.Results, caseName, arm string, outcome float64) {
	for i := range res.Runs {
		r := &res.Runs[i]
		if r.Case == caseName && r.Arm == arm && r.Scored() {
			r.Dimensions["outcome"], r.Score, r.Pass = outcome, outcome, outcome == 1
		}
	}
}

func TestCompare(t *testing.T) {
	older, newer := fixture(), fixture()
	setOutcome(newer, "c1", "with", 0)
	setOutcome(newer, "c2", "without", 1)
	d, err := Compare(newer, older, false)
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if len(d.Rows) != 16 {
		t.Errorf("diff rows = %d, want 16", len(d.Rows))
	}
	first, last := d.Rows[0], d.Rows[len(d.Rows)-1]
	if first.Case != "c1" || first.Arm != "with" || !near(first.Outcome, -1) || !near(first.Pass, -1) {
		t.Errorf("first row = %+v, want c1/with at -1", first)
	}
	if last.Case != "c2" || last.Arm != "without" || !near(last.Outcome, 1) {
		t.Errorf("last row = %+v, want c2/without at +1", last)
	}
	var buf bytes.Buffer
	if err := DiffText(&buf, d); err != nil {
		t.Fatalf("DiffText: %v", err)
	}
	if !strings.Contains(buf.String(), "d.outcome") || !strings.Contains(buf.String(), "-1.00") {
		t.Errorf("diff text lacks the regression:\n%s", buf.String())
	}
	buf.Reset()
	if err := DiffMarkdown(&buf, d); err != nil {
		t.Fatalf("DiffMarkdown: %v", err)
	}
	if !strings.Contains(buf.String(), "| c1 | claude | with |") {
		t.Errorf("diff markdown lacks the c1 row:\n%s", buf.String())
	}
}

func TestCompareDrift(t *testing.T) {
	tests := []struct {
		name  string
		edit  func(p *result.Provenance)
		field string
	}{
		{"model", func(p *result.Provenance) { p.Model = "sonnet" }, "model"},
		{"version", func(p *result.Provenance) { p.Version = "2.2.0" }, "version"},
		{"binary", func(p *result.Provenance) { p.BinarySHA = "def" }, "binary_sha"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			older, newer := fixture(), fixture()
			p := newer.Provenance["claude"]
			tt.edit(&p)
			newer.Provenance["claude"] = p
			if _, err := Compare(newer, older, false); err == nil || !strings.Contains(err.Error(), "claude "+tt.field) {
				t.Errorf("Compare error = %v, want it to name %s", err, tt.field)
			}
			d, err := Compare(newer, older, true)
			if err != nil || len(d.Drift) != 1 {
				t.Errorf("Compare with allowDrift = %v drift %v, want 1 drift entry", err, d)
			}
		})
	}
}
