package report

import (
	"cmp"
	"slices"
	"strings"

	"github.com/myoo-ai/eval/internal/result"
	"github.com/myoo-ai/eval/internal/stats"
)

// Rate is Hits out of N with a 95% Wilson interval.
type Rate struct {
	Hits  int            `json:"hits"`
	N     int            `json:"n"`
	Value float64        `json:"value"`
	CI    stats.Interval `json:"ci95"`
}

func newRate(hits, n int) Rate {
	return Rate{Hits: hits, N: n, Value: ratio(hits, n), CI: stats.Wilson(hits, n, 0.95)}
}

// Recall is the load recall of positive trigger runs for one key, an
// expected skill or a query kind. First counts runs whose first loaded
// skill was one of the expected ones, Any counts runs that loaded every
// expected skill. Per expected skill, First counts runs that loaded that
// skill first and Any counts runs that loaded it at all.
type Recall struct {
	Key   string `json:"key"`
	First Rate   `json:"first"`
	Any   Rate   `json:"any"`
}

// FalseTrigger is the share of negative trigger runs that loaded a skill
// outside the case's acceptable list, for one query kind or "all".
type FalseTrigger struct {
	Key string `json:"key"`
	Rate
}

// Confusion counts runs by expected skills and first loaded skill.
// Expected joins the expected skills with "+". Both are "none" when
// absent.
type Confusion struct {
	Expected string `json:"expected"`
	Loaded   string `json:"loaded"`
	Count    int    `json:"count"`
}

// Trigger holds trigger metrics of one harness and one arm that installs
// skills, over scored runs of cases with kind trigger.
type Trigger struct {
	Harness         string         `json:"harness"`
	Arm             string         `json:"arm"`
	Recall          Recall         `json:"recall"`
	BySkill         []Recall       `json:"recall_by_skill,omitempty"`
	ByQuery         []Recall       `json:"recall_by_query,omitempty"`
	FalseTrigger    FalseTrigger   `json:"false_trigger"`
	FalseByQuery    []FalseTrigger `json:"false_trigger_by_query,omitempty"`
	Confusion       []Confusion    `json:"confusion"`
	ConsistentCases int            `json:"consistent_cases"`
	// RepeatedCases counts trigger cases with at least 2 scored runs, the
	// denominator of Consistency.
	RepeatedCases int     `json:"repeated_cases"`
	Consistency   float64 `json:"consistency"`
}

const none = "none"

type tally struct{ n, first, any int }

type tallies map[string]*tally

func (t tallies) add(key string, first, loaded bool) {
	c := t[key]
	if c == nil {
		c = &tally{}
		t[key] = c
	}
	c.n++
	if first {
		c.first++
	}
	if loaded {
		c.any++
	}
}

func (t tallies) recalls() []Recall {
	out := make([]Recall, 0, len(t))
	for k, c := range t {
		out = append(out, Recall{Key: k, First: newRate(c.first, c.n), Any: newRate(c.any, c.n)})
	}
	slices.SortFunc(out, func(a, b Recall) int { return cmp.Compare(a.Key, b.Key) })
	return out
}

func (t tallies) falseTriggers() []FalseTrigger {
	out := make([]FalseTrigger, 0, len(t))
	for _, r := range t.recalls() {
		out = append(out, FalseTrigger{Key: r.Key, Rate: r.Any})
	}
	return out
}

func buildTriggers(ix *index) []Trigger {
	var out []Trigger
	for _, h := range ix.harnesses {
		for _, a := range ix.arms {
			if len(ix.res.ArmInfo[a].Skills) == 0 {
				continue
			}
			if t, ok := triggerFor(ix, h, a); ok {
				out = append(out, t)
			}
		}
	}
	return out
}

func triggerFor(ix *index, harness, arm string) (Trigger, bool) {
	pos, bySkill, byQuery, neg, negQuery := tallies{}, tallies{}, tallies{}, tallies{}, tallies{}
	confusion := map[Confusion]int{}
	t := Trigger{Harness: harness, Arm: arm}
	for _, c := range ix.cases {
		if isTask(c) {
			continue
		}
		runs := scoredOnly(ix.runs[cellKey{c.Name, harness, arm}])
		positive := expectsSkill(c.Expect)
		expected := none
		if positive {
			expected = strings.Join(c.Expect, "+")
		}
		query := cmp.Or(c.Query, "unset")
		for _, r := range runs {
			first := firstLoaded(r)
			confusion[Confusion{Expected: expected, Loaded: first}]++
			if positive {
				hitFirst, hitAll := slices.Contains(c.Expect, first), loadedAll(r.Skills, c.Expect)
				pos.add("all", hitFirst, hitAll)
				byQuery.add(query, hitFirst, hitAll)
				for _, s := range c.Expect {
					bySkill.add(s, first == s, slices.Contains(r.Skills, s))
				}
				continue
			}
			f := falseTriggered(r.Skills, c.Acceptable)
			neg.add("all", f, f)
			negQuery.add(query, f, f)
		}
		if len(runs) >= 2 {
			t.RepeatedCases++
			if consistent(runs) {
				t.ConsistentCases++
			}
		}
	}
	if len(confusion) == 0 {
		return t, false
	}
	t.Recall = allRecall(pos)
	t.BySkill, t.ByQuery = bySkill.recalls(), byQuery.recalls()
	t.FalseTrigger = FalseTrigger{Key: "all", Rate: allRecall(neg).Any}
	t.FalseByQuery = negQuery.falseTriggers()
	t.Consistency = ratio(t.ConsistentCases, t.RepeatedCases)
	t.Confusion = sortedConfusion(confusion)
	return t, true
}

func allRecall(t tallies) Recall {
	if rs := t.recalls(); len(rs) > 0 {
		return rs[0]
	}
	return Recall{Key: "all", First: newRate(0, 0), Any: newRate(0, 0)}
}

func sortedConfusion(m map[Confusion]int) []Confusion {
	out := make([]Confusion, 0, len(m))
	for k, n := range m {
		k.Count = n
		out = append(out, k)
	}
	slices.SortFunc(out, func(a, b Confusion) int {
		return cmp.Or(cmp.Compare(a.Expected, b.Expected), cmp.Compare(b.Count, a.Count), cmp.Compare(a.Loaded, b.Loaded))
	})
	return out
}

func scoredOnly(runs []*result.Run) []*result.Run {
	var out []*result.Run
	for _, r := range runs {
		if r.Scored() {
			out = append(out, r)
		}
	}
	return out
}

func firstLoaded(r *result.Run) string {
	if len(r.Skills) == 0 {
		return none
	}
	return r.Skills[0]
}

// expectsSkill reports whether a trigger case with this expect list is
// positive. An empty list and ["none"] expect no skill.
func expectsSkill(expect []string) bool {
	return len(expect) > 0 && !(len(expect) == 1 && expect[0] == none)
}

func loadedAll(loaded, expect []string) bool {
	for _, s := range expect {
		if !slices.Contains(loaded, s) {
			return false
		}
	}
	return true
}

func falseTriggered(loaded, acceptable []string) bool {
	for _, s := range loaded {
		if !slices.Contains(acceptable, s) {
			return true
		}
	}
	return false
}

func consistent(runs []*result.Run) bool {
	first := firstLoaded(runs[0])
	for _, r := range runs[1:] {
		if firstLoaded(r) != first {
			return false
		}
	}
	return true
}
