package harness

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/myoo-ai/eval/internal/trace"
)

// claudeParser reads `claude -p --output-format stream-json --verbose`.
type claudeParser struct {
	t       trace.Trace
	pending map[string]int
}

func newClaudeParser() *claudeParser {
	return &claudeParser{t: trace.Trace{Harness: Claude}, pending: map[string]int{}}
}

type claudeEvent struct {
	Type      string          `json:"type"`
	Subtype   string          `json:"subtype"`
	SessionID string          `json:"session_id"`
	Model     string          `json:"model"`
	Skills    []string        `json:"skills"`
	Message   claudeMessage   `json:"message"`
	Parent    string          `json:"parent_tool_use_id"`
	Result    string          `json:"result"`
	IsError   bool            `json:"is_error"`
	NumTurns  int             `json:"num_turns"`
	CostUSD   float64         `json:"total_cost_usd"`
	Usage     claudeUsage     `json:"usage"`
	Errors    json.RawMessage `json:"errors"`
}

type claudeMessage struct {
	Model   string          `json:"model"`
	Content json.RawMessage `json:"content"`
}

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

type claudeUsage struct {
	Input      int64 `json:"input_tokens"`
	Output     int64 `json:"output_tokens"`
	CacheRead  int64 `json:"cache_read_input_tokens"`
	CacheWrite int64 `json:"cache_creation_input_tokens"`
}

func (p *claudeParser) Trace() *trace.Trace { return &p.t }

func (p *claudeParser) Feed(line []byte, at time.Time) {
	var ev claudeEvent
	if err := json.Unmarshal(line, &ev); err != nil {
		// Claude prints the occasional non-JSON warning line, which
		// carries nothing the trace needs.
		return
	}
	switch ev.Type {
	case "system":
		if ev.Subtype == "init" {
			p.t.Session = ev.SessionID
			p.t.Model = ev.Model
			p.t.Visible = ev.Skills
		}
	case "assistant":
		p.assistant(ev, at)
	case "user":
		p.toolResults(ev.Message.Content)
	case "result":
		p.result(ev)
	}
}

func (p *claudeParser) assistant(ev claudeEvent, at time.Time) {
	if ev.Message.Model != "" && p.t.Model == "" {
		p.t.Model = ev.Message.Model
	}
	var blocks []claudeBlock
	if err := json.Unmarshal(ev.Message.Content, &blocks); err != nil {
		return
	}
	var text []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			text = append(text, b.Text)
		case "tool_use":
			p.pending[b.ID] = len(p.t.Tools)
			p.t.Tools = append(p.t.Tools, trace.ToolCall{ID: b.ID, Name: b.Name, Input: b.Input, Time: at, Agent: ev.Parent})
		}
	}
	if len(text) > 0 && ev.Parent == "" {
		msg := strings.Join(text, "\n")
		p.t.Messages = append(p.t.Messages, trace.Message{Role: "assistant", Text: msg, Time: at})
		p.t.Final = msg
	}
}

func (p *claudeParser) toolResults(content json.RawMessage) {
	var blocks []claudeBlock
	if err := json.Unmarshal(content, &blocks); err != nil {
		return
	}
	for _, b := range blocks {
		if b.Type != "tool_result" {
			continue
		}
		i, ok := p.pending[b.ToolUseID]
		if !ok {
			continue
		}
		p.t.Tools[i].Output = blockText(b.Content)
		p.t.Tools[i].IsError = b.IsError
		delete(p.pending, b.ToolUseID)
	}
}

func (p *claudeParser) result(ev claudeEvent) {
	if ev.Result != "" {
		p.t.Final = ev.Result
	}
	p.t.Turns = ev.NumTurns
	p.t.StopCause = ev.Subtype
	p.t.Usage = trace.Usage{
		Input:      ev.Usage.Input,
		Output:     ev.Usage.Output,
		CacheRead:  ev.Usage.CacheRead,
		CacheWrite: ev.Usage.CacheWrite,
		CostUSD:    ev.CostUSD,
	}
	if ev.IsError {
		p.t.Error = ev.Subtype
		if len(ev.Errors) > 0 && string(ev.Errors) != "null" {
			p.t.Error += ": " + string(ev.Errors)
		}
	}
}

// blockText reads tool_result content, which is a string or a list of
// text blocks.
func blockText(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var blocks []claudeBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return string(raw)
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}
