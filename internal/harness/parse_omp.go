package harness

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/myoo-ai/eval/internal/trace"
)

// ompParser reads `omp -p --mode json`. Only message_end, turn_end and
// session events matter, the update events repeat their content.
type ompParser struct {
	t       trace.Trace
	pending map[string]int
}

func newOmpParser() *ompParser {
	return &ompParser{t: trace.Trace{Harness: Omp}, pending: map[string]int{}}
}

type ompEvent struct {
	Type    string     `json:"type"`
	ID      string     `json:"id"`
	Message ompMessage `json:"message"`
}

type ompMessage struct {
	Role         string     `json:"role"`
	Content      []ompBlock `json:"content"`
	Model        string     `json:"model"`
	Usage        ompUsage   `json:"usage"`
	StopReason   string     `json:"stopReason"`
	ErrorMessage string     `json:"errorMessage"`
	ToolCallID   string     `json:"toolCallId"`
	ToolName     string     `json:"toolName"`
	IsError      bool       `json:"isError"`
}

type ompBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type ompUsage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cacheRead"`
	CacheWrite int64 `json:"cacheWrite"`
	Cost       struct {
		Total float64 `json:"total"`
	} `json:"cost"`
}

func (p *ompParser) Trace() *trace.Trace { return &p.t }

func (p *ompParser) Feed(line []byte, at time.Time) {
	var ev ompEvent
	if err := json.Unmarshal(line, &ev); err != nil {
		// omp prints only JSON in this mode, a broken line is a partial
		// write at exit and holds no event.
		return
	}
	switch ev.Type {
	case "session":
		p.t.Session = ev.ID
	case "turn_end":
		p.t.Turns++
	case "message_end":
		p.message(ev.Message, at)
	}
}

func (p *ompParser) message(m ompMessage, at time.Time) {
	switch m.Role {
	case "assistant":
		p.assistant(m, at)
	case "toolResult":
		i, ok := p.pending[m.ToolCallID]
		if !ok {
			return
		}
		var parts []string
		for _, b := range m.Content {
			if b.Type == "text" {
				parts = append(parts, b.Text)
			}
		}
		p.t.Tools[i].Output = strings.Join(parts, "\n")
		p.t.Tools[i].IsError = m.IsError
		delete(p.pending, m.ToolCallID)
	case "user":
		p.t.Messages = append(p.t.Messages, trace.Message{Role: "user", Text: textOf(m.Content), Time: at})
	}
}

func (p *ompParser) assistant(m ompMessage, at time.Time) {
	if m.Model != "" {
		p.t.Model = m.Model
	}
	p.t.Usage.Add(trace.Usage{
		Input:      m.Usage.Input,
		Output:     m.Usage.Output,
		CacheRead:  m.Usage.CacheRead,
		CacheWrite: m.Usage.CacheWrite,
		CostUSD:    m.Usage.Cost.Total,
	})
	for _, b := range m.Content {
		if b.Type == "toolCall" {
			p.pending[b.ID] = len(p.t.Tools)
			p.t.Tools = append(p.t.Tools, trace.ToolCall{ID: b.ID, Name: b.Name, Input: b.Arguments, Time: at})
		}
	}
	if text := textOf(m.Content); text != "" {
		p.t.Messages = append(p.t.Messages, trace.Message{Role: "assistant", Text: text, Time: at})
		p.t.Final = text
	}
	p.t.StopCause = m.StopReason
	if m.StopReason == "error" || m.ErrorMessage != "" {
		p.t.Error = m.ErrorMessage
		if p.t.Error == "" {
			p.t.Error = "model request failed"
		}
	}
}

func textOf(blocks []ompBlock) string {
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}
