package grade

import (
	"github.com/myoo-ai/eval/internal/result"
	"github.com/myoo-ai/eval/internal/suite"
)

// Score sums graded results into a run score. Grades with error or na
// status are left out. The run score and pass flag cover every dimension
// except trigger, unless trigger grades are all the run has.
func Score(grades []result.Grade) (score float64, pass bool, dims map[string]float64) {
	type acc struct{ won, total float64 }
	byDim := map[string]*acc{}
	for _, g := range grades {
		if g.Status != result.GradePass && g.Status != result.GradeFail {
			continue
		}
		a := byDim[g.Dimension]
		if a == nil {
			a = &acc{}
			byDim[g.Dimension] = a
		}
		a.total += g.Weight
		if g.Status == result.GradePass {
			a.won += g.Weight
		}
	}
	dims = map[string]float64{}
	var won, total float64
	for dim, a := range byDim {
		dims[dim] = a.won / a.total
		if dim != suite.DimTrigger {
			won += a.won
			total += a.total
		}
	}
	if total == 0 {
		if a := byDim[suite.DimTrigger]; a != nil {
			won, total = a.won, a.total
		}
	}
	if total == 0 {
		return 0, false, dims
	}
	return won / total, won == total, dims
}
