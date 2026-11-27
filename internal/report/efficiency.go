package report

import "github.com/myoo-ai/eval/internal/result"

// Means are per-run averages over scored runs.
type Means struct {
	// TokensIn counts input tokens with cache reads and writes, TokensOut
	// the output tokens.
	TokensIn  float64 `json:"tokens_in"`
	TokensOut float64 `json:"tokens_out"`
	CostUSD   float64 `json:"cost_usd"`
	Seconds   float64 `json:"seconds"`
	// SecondsPerTry is the seconds of all runs over their tries.
	SecondsPerTry float64 `json:"seconds_per_try"`
	Turns         float64 `json:"turns"`
	ToolCalls     float64 `json:"tool_calls"`
	// LinesAdded and LinesRemoved size the final workspace diff.
	LinesAdded   float64 `json:"lines_added"`
	LinesRemoved float64 `json:"lines_removed"`
}

func (m Means) minus(o Means) Means {
	return Means{
		TokensIn:      m.TokensIn - o.TokensIn,
		TokensOut:     m.TokensOut - o.TokensOut,
		CostUSD:       m.CostUSD - o.CostUSD,
		Seconds:       m.Seconds - o.Seconds,
		SecondsPerTry: m.SecondsPerTry - o.SecondsPerTry,
		Turns:         m.Turns - o.Turns,
		ToolCalls:     m.ToolCalls - o.ToolCalls,
		LinesAdded:    m.LinesAdded - o.LinesAdded,
		LinesRemoved:  m.LinesRemoved - o.LinesRemoved,
	}
}

// Efficiency is the resource use of one harness and arm. It never enters
// a verdict.
type Efficiency struct {
	Harness string `json:"harness"`
	Arm     string `json:"arm"`
	Runs    int    `json:"runs"`
	Mean    Means  `json:"mean"`
	// TreatmentExtra is the treatment's mean minus this arm's mean, what
	// the treatment costs on top of this arm. It is zero for the treatment.
	TreatmentExtra Means `json:"treatment_extra"`
}

func buildEfficiency(ix *index, treatment string) []Efficiency {
	var out []Efficiency
	for _, h := range ix.harnesses {
		start := len(out)
		var treat *Means
		for _, a := range ix.arms {
			runs := ix.scored(h, a, nil)
			if len(runs) == 0 {
				continue
			}
			m := meansOf(runs)
			if a == treatment {
				treat = &m
			}
			out = append(out, Efficiency{Harness: h, Arm: a, Runs: len(runs), Mean: m})
		}
		if treat == nil {
			continue
		}
		for i := start; i < len(out); i++ {
			if out[i].Arm != treatment {
				out[i].TreatmentExtra = treat.minus(out[i].Mean)
			}
		}
	}
	return out
}

func meansOf(runs []*result.Run) Means {
	var sum Means
	tries := 0
	for _, r := range runs {
		sum.TokensIn += float64(r.Usage.In())
		sum.TokensOut += float64(r.Usage.Out())
		sum.CostUSD += r.Usage.CostUSD
		sum.Seconds += r.Seconds
		sum.Turns += float64(r.Turns)
		sum.ToolCalls += float64(r.ToolCalls)
		sum.LinesAdded += float64(r.Lines.Added)
		sum.LinesRemoved += float64(r.Lines.Removed)
		tries += tryCount(r)
	}
	n := float64(len(runs))
	return Means{
		TokensIn:      sum.TokensIn / n,
		TokensOut:     sum.TokensOut / n,
		CostUSD:       sum.CostUSD / n,
		Seconds:       sum.Seconds / n,
		SecondsPerTry: sum.Seconds / float64(tries),
		Turns:         sum.Turns / n,
		ToolCalls:     sum.ToolCalls / n,
		LinesAdded:    sum.LinesAdded / n,
		LinesRemoved:  sum.LinesRemoved / n,
	}
}

// DimensionScores holds the mean of each Run.Dimensions key over the
// scored runs of one harness and arm. Counts says how many runs had the
// key.
type DimensionScores struct {
	Harness string             `json:"harness"`
	Arm     string             `json:"arm"`
	Mean    map[string]float64 `json:"mean"`
	Counts  map[string]int     `json:"counts"`
}

func buildDimensions(ix *index) []DimensionScores {
	var out []DimensionScores
	for _, h := range ix.harnesses {
		for _, a := range ix.arms {
			d := DimensionScores{Harness: h, Arm: a, Mean: map[string]float64{}, Counts: map[string]int{}}
			for _, r := range ix.scored(h, a, nil) {
				for k, v := range r.Dimensions {
					d.Mean[k] += v
					d.Counts[k]++
				}
			}
			if len(d.Counts) == 0 {
				continue
			}
			for k, n := range d.Counts {
				d.Mean[k] /= float64(n)
			}
			out = append(out, d)
		}
	}
	return out
}
