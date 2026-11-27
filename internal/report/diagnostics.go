package report

import (
	"cmp"
	"maps"
	"slices"

	"github.com/myoo-ai/eval/internal/result"
)

// FailedGrade is one failed or errored grade of a scored run.
type FailedGrade struct {
	Case    string `json:"case"`
	Harness string `json:"harness"`
	Arm     string `json:"arm"`
	Index   int    `json:"index"`
	Grader  string `json:"grader"`
	Status  string `json:"status"`
	Detail  string `json:"detail,omitempty"`
}

// NameCount counts occurrences of a name.
type NameCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// GraderCase flags a grader of one case on one harness that gave the same
// result in all Runs graded runs of every arm.
type GraderCase struct {
	Case    string `json:"case"`
	Harness string `json:"harness"`
	Grader  string `json:"grader"`
	Runs    int    `json:"runs"`
}

// RunRef names one run.
type RunRef struct {
	Case    string `json:"case"`
	Harness string `json:"harness"`
	Arm     string `json:"arm"`
	Index   int    `json:"index"`
}

// AwareRun is a run whose trace showed signs the agent noticed the test.
type AwareRun struct {
	RunRef
	Signals []string `json:"signals"`
}

// Leak is a skill a run loaded although its arm does not install it.
type Leak struct {
	RunRef
	Skill string `json:"skill"`
}

// Unmatched totals stub commands of one harness and arm over all runs.
type Unmatched struct {
	Harness string `json:"harness"`
	Arm     string `json:"arm"`
	// Runs counts runs with at least 1 unmatched command.
	Runs      int `json:"runs"`
	Commands  int `json:"commands"`
	Unmatched int `json:"unmatched"`
}

// Diagnostics lists what may make scores untrustworthy.
type Diagnostics struct {
	// FailedGrades holds at most MaxFailedGrades entries. The total and
	// the per-grader counts include the ones left out.
	FailedGrades     []FailedGrade `json:"failed_grades,omitempty"`
	FailedGradeTotal int           `json:"failed_grade_total"`
	FailedByGrader   []NameCount   `json:"failed_by_grader,omitempty"`
	// NonDiscriminating graders passed in every scored run of at least 2
	// arms, they cannot tell the arms apart.
	NonDiscriminating []GraderCase `json:"non_discriminating,omitempty"`
	// AlwaysFailing graders failed in every scored run of every arm and
	// are probably broken.
	AlwaysFailing []GraderCase `json:"always_failing,omitempty"`
	Awareness     []AwareRun   `json:"awareness,omitempty"`
	DeniedHosts   []NameCount  `json:"denied_hosts,omitempty"`
	Unmatched     []Unmatched  `json:"unmatched,omitempty"`
	Leaks         []Leak       `json:"leaks,omitempty"`
}

func buildDiagnostics(ix *index) Diagnostics {
	var d Diagnostics
	failed := map[string]int{}
	denied := map[string]int{}
	for k, runs := range ix.cells() {
		for _, r := range runs {
			ref := RunRef{Case: k.caseName, Harness: k.harness, Arm: k.arm, Index: r.Index}
			if r.Scored() {
				d.addFailedGrades(ref, r.Grades, failed)
			}
			if len(r.Awareness) > 0 {
				d.Awareness = append(d.Awareness, AwareRun{RunRef: ref, Signals: r.Awareness})
			}
			for _, h := range r.Denied {
				denied[h]++
			}
			installed := ix.res.ArmInfo[r.Arm].Skills
			for _, s := range r.Skills {
				if !slices.Contains(installed, s) {
					d.Leaks = append(d.Leaks, Leak{RunRef: ref, Skill: s})
				}
			}
		}
	}
	d.FailedByGrader = sortedCounts(failed)
	d.DeniedHosts = sortedCounts(denied)
	d.Unmatched = unmatchedTotals(ix)
	d.NonDiscriminating, d.AlwaysFailing = constantGraders(ix)
	return d
}

func (d *Diagnostics) addFailedGrades(ref RunRef, grades []result.Grade, byGrader map[string]int) {
	for _, g := range grades {
		if g.Status != result.GradeFail && g.Status != result.GradeError {
			continue
		}
		d.FailedGradeTotal++
		byGrader[g.Name]++
		if len(d.FailedGrades) < MaxFailedGrades {
			d.FailedGrades = append(d.FailedGrades, FailedGrade{
				Case: ref.Case, Harness: ref.Harness, Arm: ref.Arm, Index: ref.Index,
				Grader: g.Name, Status: g.Status, Detail: g.Detail,
			})
		}
	}
}

func sortedCounts(m map[string]int) []NameCount {
	out := make([]NameCount, 0, len(m))
	for k, n := range m {
		out = append(out, NameCount{Name: k, Count: n})
	}
	slices.SortFunc(out, func(a, b NameCount) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Name, b.Name))
	})
	return out
}

func unmatchedTotals(ix *index) []Unmatched {
	totals := map[cellKey]*Unmatched{}
	for k, runs := range ix.cells() {
		key := cellKey{harness: k.harness, arm: k.arm}
		u := totals[key]
		if u == nil {
			u = &Unmatched{Harness: k.harness, Arm: k.arm}
			totals[key] = u
		}
		for _, r := range runs {
			u.Commands += r.Commands
			u.Unmatched += r.Unmatched
			if r.Unmatched > 0 {
				u.Runs++
			}
		}
	}
	var out []Unmatched
	for _, h := range ix.harnesses {
		for _, a := range ix.arms {
			if u := totals[cellKey{harness: h, arm: a}]; u != nil && u.Unmatched > 0 {
				out = append(out, *u)
			}
		}
	}
	return out
}

type graderTally struct {
	pass, fail int
	arms       map[string]bool
}

// constantGraders returns the graders of each case and harness whose pass
// or fail grades never vary across the scored runs of all arms.
func constantGraders(ix *index) (alwaysPass, alwaysFail []GraderCase) {
	for _, c := range ix.cases {
		for _, h := range ix.harnesses {
			tallies, armsScored := graderTallies(ix, c.Name, h)
			for _, name := range slices.Sorted(maps.Keys(tallies)) {
				t := tallies[name]
				if len(t.arms) != armsScored {
					continue
				}
				gc := GraderCase{Case: c.Name, Harness: h, Grader: name, Runs: t.pass + t.fail}
				switch {
				case t.fail == 0 && armsScored >= 2:
					alwaysPass = append(alwaysPass, gc)
				case t.pass == 0:
					alwaysFail = append(alwaysFail, gc)
				}
			}
		}
	}
	return alwaysPass, alwaysFail
}

func graderTallies(ix *index, caseName, harness string) (map[string]*graderTally, int) {
	tallies := map[string]*graderTally{}
	armsScored := 0
	for _, a := range ix.arms {
		runs := scoredOnly(ix.runs[cellKey{caseName, harness, a}])
		if len(runs) > 0 {
			armsScored++
		}
		for _, r := range runs {
			for _, g := range r.Grades {
				if g.Status != result.GradePass && g.Status != result.GradeFail {
					continue
				}
				t := tallies[g.Name]
				if t == nil {
					t = &graderTally{arms: map[string]bool{}}
					tallies[g.Name] = t
				}
				t.arms[a] = true
				if g.Status == result.GradePass {
					t.pass++
				} else {
					t.fail++
				}
			}
		}
	}
	return tallies, armsScored
}
