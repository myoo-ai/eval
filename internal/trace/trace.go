// Package trace holds the harness-neutral record of one agent run.
package trace

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// Trace is what an adapter parses out of a harness's output stream.
type Trace struct {
	Harness   string     `json:"harness"`
	Model     string     `json:"model,omitempty"`
	Session   string     `json:"session,omitempty"`
	Messages  []Message  `json:"messages"`
	Tools     []ToolCall `json:"tools"`
	Skills    []Load     `json:"skills"`
	Visible   []string   `json:"visible_skills,omitempty"`
	Final     string     `json:"final"`
	Usage     Usage      `json:"usage"`
	Turns     int        `json:"turns"`
	Error     string     `json:"error,omitempty"`
	StopCause string     `json:"stop,omitempty"`
}

// Message is the text of one user or assistant message.
type Message struct {
	Role string    `json:"role"`
	Text string    `json:"text"`
	Time time.Time `json:"time"`
}

// ToolCall is one tool use with its result. Time is when the call showed
// up in the stream, so it orders against stub commands and network logs.
type ToolCall struct {
	ID      string          `json:"id,omitempty"`
	Name    string          `json:"name"`
	Input   json.RawMessage `json:"input,omitempty"`
	Output  string          `json:"output,omitempty"`
	IsError bool            `json:"is_error,omitempty"`
	Time    time.Time       `json:"time"`
	// Agent names the sub-agent that made the call, empty for the main
	// agent.
	Agent string `json:"agent,omitempty"`
}

// Load records a skill the agent read. Tool is the index of the tool call
// that loaded it.
type Load struct {
	Name string    `json:"name"`
	Tool int       `json:"tool"`
	Time time.Time `json:"time"`
}

// Usage sums tokens and cost over the run. CostUSD is what the harness
// reports, it stays 0 when the harness reports none.
type Usage struct {
	Input      int64   `json:"input"`
	Output     int64   `json:"output"`
	CacheRead  int64   `json:"cache_read"`
	CacheWrite int64   `json:"cache_write"`
	CostUSD    float64 `json:"cost_usd"`
}

// Add accumulates u2 into u.
func (u *Usage) Add(u2 Usage) {
	u.Input += u2.Input
	u.Output += u2.Output
	u.CacheRead += u2.CacheRead
	u.CacheWrite += u2.CacheWrite
	u.CostUSD += u2.CostUSD
}

// Total is the number of tokens the model processed or produced.
func (u Usage) Total() int64 {
	return u.Input + u.Output + u.CacheRead + u.CacheWrite
}

// InputText renders a tool input as compact text for matching.
func (c ToolCall) InputText() string {
	if len(c.Input) == 0 {
		return ""
	}
	var v any
	if err := json.Unmarshal(c.Input, &v); err != nil {
		return string(c.Input)
	}
	if m, ok := v.(map[string]any); ok && len(m) == 1 {
		for _, val := range m {
			if s, ok := val.(string); ok {
				return s
			}
		}
	}
	out, err := json.Marshal(v)
	if err != nil {
		return string(c.Input)
	}
	return string(out)
}

// Transcript joins assistant text and tool calls in stream order.
func (t *Trace) Transcript() string {
	type step struct {
		at   time.Time
		text string
	}
	var steps []step
	for _, m := range t.Messages {
		if m.Role == "assistant" && m.Text != "" {
			steps = append(steps, step{m.Time, m.Text})
		}
	}
	for _, c := range t.Tools {
		steps = append(steps, step{c.Time, "[" + c.Name + "] " + c.InputText()})
	}
	slices.SortStableFunc(steps, func(a, b step) int { return a.at.Compare(b.at) })
	var b strings.Builder
	for _, s := range steps {
		b.WriteString(s.text)
		b.WriteByte('\n')
	}
	return b.String()
}

// LoadedSkills lists the distinct skills in load order.
func (t *Trace) LoadedSkills() []string {
	var out []string
	seen := map[string]bool{}
	for _, l := range t.Skills {
		if !seen[l.Name] {
			seen[l.Name] = true
			out = append(out, l.Name)
		}
	}
	return out
}

// In counts the tokens the model read, cached or not.
func (u Usage) In() int64 { return u.Input + u.CacheRead + u.CacheWrite }

// Out counts the tokens the model wrote.
func (u Usage) Out() int64 { return u.Output }

// Append adds the trace of the next try of the same session. Tool indices
// of the next trace's skill loads shift past this trace's tool calls.
func (t *Trace) Append(next *Trace) {
	offset := len(t.Tools)
	t.Messages = append(t.Messages, next.Messages...)
	t.Tools = append(t.Tools, next.Tools...)
	for _, l := range next.Skills {
		l.Tool += offset
		t.Skills = append(t.Skills, l)
	}
	for _, v := range next.Visible {
		if !slices.Contains(t.Visible, v) {
			t.Visible = append(t.Visible, v)
		}
	}
	if next.Final != "" {
		t.Final = next.Final
	}
	t.Model = cmp.Or(next.Model, t.Model)
	t.Session = cmp.Or(next.Session, t.Session)
	t.Usage.Add(next.Usage)
	t.Turns += next.Turns
	t.Error, t.StopCause = next.Error, next.StopCause
}
