package report

import (
	"fmt"
	"slices"

	"github.com/myoo-ai/eval/internal/stats"
)

// CaseDelta is the paired outcome difference of one case.
type CaseDelta struct {
	Case      string  `json:"case"`
	Treatment float64 `json:"treatment"`
	Baseline  float64 `json:"baseline"`
	// Delta is Treatment minus Baseline.
	Delta float64 `json:"delta"`
}

// Comparison is the paired treatment-minus-baseline delta of mean outcome
// over cases, on one harness. Skill is empty for the comparison over all
// cases and names the skill otherwise.
type Comparison struct {
	Harness   string      `json:"harness"`
	Treatment string      `json:"treatment"`
	Baseline  string      `json:"baseline"`
	Skill     string      `json:"skill,omitempty"`
	Cases     []CaseDelta `json:"cases"`
	N         int         `json:"n"`
	Mean      float64     `json:"mean"`
	// SD is the sample standard deviation of the per-case deltas.
	SD   float64        `json:"sd"`
	CI95 stats.Interval `json:"ci95"`
	CI90 stats.Interval `json:"ci90"`
	// MDE is the smallest delta this design detects with 80% power. It
	// stays 0 below 2 cases.
	MDE      float64  `json:"mde"`
	Verdict  string   `json:"verdict"`
	Warnings []string `json:"warnings,omitempty"`
}

// Scope names what the comparison covers, "all" or the skill.
func (c *Comparison) Scope() string {
	if c.Skill == "" {
		return "all"
	}
	return c.Skill
}

func buildComparisons(ix *index, cells []Cell, treatment string, margin float64) (overall, bySkill []Comparison) {
	if len(ix.arms) < 2 {
		return nil, nil
	}
	byKey := make(map[cellKey]*Cell, len(cells))
	for i := range cells {
		c := &cells[i]
		byKey[cellKey{c.Case, c.Harness, c.Arm}] = c
	}
	caseSkills := map[string][]string{}
	var skills []string
	for _, c := range ix.cases {
		caseSkills[c.Name] = c.Skills
		for _, s := range c.Skills {
			if !slices.Contains(skills, s) {
				skills = append(skills, s)
			}
		}
	}
	slices.Sort(skills)
	for _, h := range ix.harnesses {
		for _, base := range ix.arms[1:] {
			deltas := pairedDeltas(ix, byKey, h, treatment, base)
			overall = append(overall, compare(h, treatment, base, "", deltas, margin))
			for _, s := range skills {
				sub := slices.DeleteFunc(slices.Clone(deltas), func(d CaseDelta) bool {
					return !slices.Contains(caseSkills[d.Case], s)
				})
				if len(sub) > 0 {
					bySkill = append(bySkill, compare(h, treatment, base, s, sub, margin))
				}
			}
		}
	}
	return overall, bySkill
}

func pairedDeltas(ix *index, cells map[cellKey]*Cell, harness, treatment, baseline string) []CaseDelta {
	var out []CaseDelta
	for _, c := range ix.cases {
		t := cells[cellKey{c.Name, harness, treatment}]
		b := cells[cellKey{c.Name, harness, baseline}]
		if t == nil || b == nil || t.OutcomeRuns == 0 || b.OutcomeRuns == 0 {
			continue
		}
		out = append(out, CaseDelta{Case: c.Name, Treatment: t.Outcome, Baseline: b.Outcome, Delta: t.Outcome - b.Outcome})
	}
	return out
}

func compare(harness, treatment, baseline, skill string, deltas []CaseDelta, margin float64) Comparison {
	xs := make([]float64, len(deltas))
	for i, d := range deltas {
		xs[i] = d.Delta
	}
	c := Comparison{
		Harness:   harness,
		Treatment: treatment,
		Baseline:  baseline,
		Skill:     skill,
		Cases:     deltas,
		N:         len(xs),
		Mean:      stats.Mean(xs),
		SD:        stats.SD(xs),
		Verdict:   stats.Inconclusive,
	}
	if c.N < MinCases {
		c.Warnings = append(c.Warnings, fmt.Sprintf("%d paired cases with outcome grades, a verdict needs at least %d", c.N, MinCases))
	}
	if c.N < 2 {
		return c
	}
	boot := stats.Resample(xs, stats.DefaultResamples, Seed)
	c.CI95, c.CI90 = boot.CI(0.95), boot.CI(0.90)
	c.MDE = stats.MDE(c.SD, c.N)
	if c.N >= MinCases {
		c.Verdict = stats.Verdict(c.CI95.Lo, c.CI95.Hi, c.CI90.Lo, c.CI90.Hi, margin)
	}
	if c.MDE > margin {
		c.Warnings = append(c.Warnings, fmt.Sprintf("mde %.3f > margin %.3f, %d cases are too few to show the skill is not needed", c.MDE, margin, c.N))
	}
	return c
}
