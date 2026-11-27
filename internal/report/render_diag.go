package report

import (
	"fmt"
	"strings"
)

const detailWidth = 120

func diagnosticSection(r *Report) section {
	d := r.Diagnostics
	s := section{title: "Diagnostics"}

	failed := &table{
		caption: fmt.Sprintf("failed grades (%d of %d shown)", len(d.FailedGrades), d.FailedGradeTotal),
		head:    []string{"case", "harness", "arm", "run", "grader", "status", "detail"},
		align:   "lllrlll",
	}
	for _, f := range d.FailedGrades {
		failed.add(f.Case, f.Harness, f.Arm, fmt.Sprint(f.Index+1), f.Grader, f.Status, oneLine(f.Detail, detailWidth))
	}
	s.addTable(failed)
	if len(d.FailedByGrader) > 0 {
		parts := make([]string, len(d.FailedByGrader))
		for i, c := range d.FailedByGrader {
			parts[i] = fmt.Sprintf("%s %d", c.Name, c.Count)
		}
		s.addLines("failures by grader: " + strings.Join(parts, ", "))
	}

	constant := &table{caption: "graders that never vary", head: []string{"case", "harness", "grader", "runs", "result"}, align: "lllrl"}
	for _, g := range d.NonDiscriminating {
		constant.add(g.Case, g.Harness, g.Grader, fmt.Sprint(g.Runs), "passes in every arm, not discriminating")
	}
	for _, g := range d.AlwaysFailing {
		constant.add(g.Case, g.Harness, g.Grader, fmt.Sprint(g.Runs), "fails in every arm, probably broken")
	}
	s.addTable(constant)

	aware := &table{caption: "eval awareness", head: []string{"case", "harness", "arm", "run", "signals"}, align: "lllrl"}
	for _, a := range d.Awareness {
		aware.add(a.Case, a.Harness, a.Arm, fmt.Sprint(a.Index+1), oneLine(strings.Join(a.Signals, ", "), detailWidth))
	}
	s.addTable(aware)

	leaks := &table{caption: "skills loaded outside their arm", head: []string{"case", "harness", "arm", "run", "skill"}, align: "lllrl"}
	for _, l := range d.Leaks {
		leaks.add(l.Case, l.Harness, l.Arm, fmt.Sprint(l.Index+1), l.Skill)
	}
	s.addTable(leaks)

	denied := &table{caption: "denied network hosts", head: []string{"host", "requests"}, align: "lr"}
	for _, h := range d.DeniedHosts {
		denied.add(h.Name, fmt.Sprint(h.Count))
	}
	s.addTable(denied)

	unmatched := &table{caption: "unmatched stub commands", head: []string{"harness", "arm", "runs", "unmatched", "commands"}, align: "llrrr"}
	for _, u := range d.Unmatched {
		unmatched.add(u.Harness, u.Arm, fmt.Sprint(u.Runs), fmt.Sprint(u.Unmatched), fmt.Sprint(u.Commands))
	}
	s.addTable(unmatched)
	return s
}
