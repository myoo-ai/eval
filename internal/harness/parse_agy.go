package harness

import (
	"encoding/json"
	"strconv"
	"time"

	"github.com/myoo-ai/eval/internal/trace"
)

// agyParser reads `agy -p --output-format stream-json`. A step can show up
// more than once as its state changes, so steps are keyed by index.
type agyParser struct {
	t         trace.Trace
	tools     map[int]int
	texts     map[int]int
	stepUsage trace.Usage
}

func newAgyParser() *agyParser {
	return &agyParser{t: trace.Trace{Harness: Antigravity}, tools: map[int]int{}, texts: map[int]int{}}
}

type agyEvent struct {
	Event  string    `json:"event"`
	Init   agyInit   `json:"init"`
	Step   agyStep   `json:"step_update"`
	Result agyResult `json:"result"`
}

type agyInit struct {
	ConversationID string `json:"conversation_id"`
	Model          string `json:"model"`
}

type agyStep struct {
	Index     int         `json:"step_index"`
	State     string      `json:"state"`
	Type      string      `json:"step_type"`
	ToolName  string      `json:"tool_name"`
	Tool      agyToolInfo `json:"tool_info"`
	TextDelta string      `json:"text_delta"`
	Usage     agyUsage    `json:"usage"`
}

type agyToolInfo struct {
	Name       string          `json:"name"`
	Parameters json.RawMessage `json:"parameters"`
	Output     string          `json:"output"`
	Error      *agyError       `json:"error"`
}

type agyError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type agyResult struct {
	ConversationID string          `json:"conversation_id"`
	Status         string          `json:"status"`
	Response       string          `json:"response"`
	NumTurns       int             `json:"num_turns"`
	Usage          agyUsage        `json:"usage"`
	Error          json.RawMessage `json:"error"`
}

// errorText reads the error of a result, a message or an object holding one.
func (r agyResult) errorText() string {
	var s string
	if err := json.Unmarshal(r.Error, &s); err == nil {
		return s
	}
	var e agyError
	if err := json.Unmarshal(r.Error, &e); err == nil {
		return e.Message
	}
	return ""
}

// agyUsage counts cached input inside input_tokens, the trace keeps them
// apart.
type agyUsage struct {
	Input     int64 `json:"input_tokens"`
	Output    int64 `json:"output_tokens"`
	CacheRead int64 `json:"cache_read_tokens"`
}

func (u agyUsage) trace() trace.Usage {
	return trace.Usage{Input: max(u.Input-u.CacheRead, 0), Output: u.Output, CacheRead: u.CacheRead}
}

func (p *agyParser) Trace() *trace.Trace { return &p.t }

func (p *agyParser) Feed(line []byte, at time.Time) {
	var ev agyEvent
	if err := json.Unmarshal(line, &ev); err != nil {
		// Diagnostics go to stderr, a stdout line that is not JSON holds
		// no event.
		return
	}
	switch ev.Event {
	case "init":
		p.t.Session = ev.Init.ConversationID
		p.t.Model = ev.Init.Model
	case "step_update":
		p.step(ev.Step, at)
	case "result":
		p.result(ev.Result)
	}
}

func (p *agyParser) step(s agyStep, at time.Time) {
	p.stepUsage.Add(s.Usage.trace())
	p.t.Usage = p.stepUsage
	switch s.Type {
	case "tool":
		p.tool(s, at)
	case "agent_response":
		if s.TextDelta == "" {
			return
		}
		i, ok := p.texts[s.Index]
		if !ok {
			i = len(p.t.Messages)
			p.texts[s.Index] = i
			p.t.Messages = append(p.t.Messages, trace.Message{Role: "assistant", Time: at})
		}
		p.t.Messages[i].Text += s.TextDelta
		p.t.Final = p.t.Messages[i].Text
	}
}

func (p *agyParser) tool(s agyStep, at time.Time) {
	i, ok := p.tools[s.Index]
	if !ok {
		name := s.Tool.Name
		if name == "" {
			name = s.ToolName
		}
		i = len(p.t.Tools)
		p.tools[s.Index] = i
		p.t.Tools = append(p.t.Tools, trace.ToolCall{ID: "step-" + strconv.Itoa(s.Index), Name: name, Input: s.Tool.Parameters, Time: at})
	}
	c := &p.t.Tools[i]
	if len(c.Input) == 0 {
		c.Input = s.Tool.Parameters
	}
	if s.Tool.Output != "" {
		c.Output = s.Tool.Output
	}
	if s.Tool.Error != nil {
		c.Output, c.IsError = s.Tool.Error.Message, true
	}
}

func (p *agyParser) result(r agyResult) {
	if r.Response != "" {
		p.t.Final = r.Response
	}
	if r.ConversationID != "" {
		p.t.Session = r.ConversationID
	}
	p.t.Turns = r.NumTurns
	p.t.StopCause = r.Status
	// Usage on the result covers the whole run. The sum over steps stands
	// in for a result without it.
	if r.Usage != (agyUsage{}) {
		p.t.Usage = r.Usage.trace()
	}
	if r.Status != "" && r.Status != "SUCCESS" {
		p.t.Error = r.errorText()
		if p.t.Error == "" {
			p.t.Error = r.Status
		}
	}
}
