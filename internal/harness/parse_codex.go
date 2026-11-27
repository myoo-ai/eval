package harness

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/myoo-ai/eval/internal/trace"
)

// codexParser reads `codex exec --json`. Tool items start in progress and
// complete with their result. The stream names no model.
type codexParser struct {
	t       trace.Trace
	pending map[string]int
}

func newCodexParser() *codexParser {
	return &codexParser{t: trace.Trace{Harness: Codex}, pending: map[string]int{}}
}

type codexEvent struct {
	Type     string     `json:"type"`
	ThreadID string     `json:"thread_id"`
	Item     codexItem  `json:"item"`
	Usage    codexUsage `json:"usage"`
	Message  string     `json:"message"`
	Error    codexError `json:"error"`
}

type codexItem struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Message   string          `json:"message"`
	Command   string          `json:"command"`
	Output    string          `json:"aggregated_output"`
	ExitCode  *int            `json:"exit_code"`
	Status    string          `json:"status"`
	Changes   json.RawMessage `json:"changes"`
	Server    string          `json:"server"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Result    json.RawMessage `json:"result"`
	Error     *codexError     `json:"error"`
	Query     string          `json:"query"`
}

type codexError struct {
	Message string `json:"message"`
}

// codexUsage counts cached input inside input_tokens, the trace keeps
// them apart.
type codexUsage struct {
	Input      int64 `json:"input_tokens"`
	CacheRead  int64 `json:"cached_input_tokens"`
	CacheWrite int64 `json:"cache_write_input_tokens"`
	Output     int64 `json:"output_tokens"`
}

func (p *codexParser) Trace() *trace.Trace { return &p.t }

func (p *codexParser) Feed(line []byte, at time.Time) {
	var ev codexEvent
	if err := json.Unmarshal(line, &ev); err != nil {
		// Codex logs to stderr, a stdout line that is not JSON holds no
		// event.
		return
	}
	switch ev.Type {
	case "thread.started":
		p.t.Session = ev.ThreadID
	case "item.started":
		p.toolStart(ev.Item, at)
	case "item.completed":
		p.completed(ev.Item, at)
	case "turn.completed":
		// A Codex turn is one prompt with every model call it took.
		p.t.Turns++
		p.t.Usage.Add(trace.Usage{
			Input:      max(ev.Usage.Input-ev.Usage.CacheRead-ev.Usage.CacheWrite, 0),
			Output:     ev.Usage.Output,
			CacheRead:  ev.Usage.CacheRead,
			CacheWrite: ev.Usage.CacheWrite,
		})
		p.t.StopCause = "completed"
	case "turn.failed":
		p.t.StopCause = "failed"
		p.t.Error = ev.Error.Message
	case "error":
		// Codex reports each retry of a dropped connection as an error
		// event, only the message after the retries ends the run.
		if !strings.HasPrefix(ev.Message, "Reconnecting") {
			p.t.Error = ev.Message
		}
	}
}

// toolStart records a tool item when it begins, so its time orders it
// against stub commands it runs.
func (p *codexParser) toolStart(it codexItem, at time.Time) {
	name, input, ok := codexTool(it)
	if !ok {
		return
	}
	p.pending[it.ID] = len(p.t.Tools)
	p.t.Tools = append(p.t.Tools, trace.ToolCall{ID: it.ID, Name: name, Input: input, Time: at})
}

func (p *codexParser) completed(it codexItem, at time.Time) {
	if it.Type == "agent_message" {
		p.t.Messages = append(p.t.Messages, trace.Message{Role: "assistant", Text: it.Text, Time: at})
		p.t.Final = it.Text
		return
	}
	if _, _, ok := codexTool(it); !ok {
		return
	}
	i, ok := p.pending[it.ID]
	if !ok {
		p.toolStart(it, at)
		i = len(p.t.Tools) - 1
	}
	delete(p.pending, it.ID)
	c := &p.t.Tools[i]
	switch it.Type {
	case "command_execution":
		c.Output = it.Output
		c.IsError = it.Status == "failed" || (it.ExitCode != nil && *it.ExitCode != 0)
	case "mcp_tool_call":
		c.Output = string(it.Result)
		if it.Error != nil {
			c.Output, c.IsError = it.Error.Message, true
		}
	default:
		c.Output = it.Status
		c.IsError = it.Status == "failed"
	}
}

// codexTool names a tool item and renders its input. Messages, reasoning
// and plans are not tool calls.
func codexTool(it codexItem) (string, json.RawMessage, bool) {
	var (
		name  = it.Type
		input any
	)
	switch it.Type {
	case "command_execution":
		input = map[string]string{"command": it.Command}
	case "file_change":
		input = map[string]json.RawMessage{"changes": it.Changes}
	case "mcp_tool_call":
		name = "mcp__" + it.Server + "__" + it.Tool
		input = it.Arguments
	case "web_search":
		input = map[string]string{"query": it.Query}
	default:
		return "", nil, false
	}
	raw, err := json.Marshal(input)
	if err != nil {
		// The input came out of JSON, so it encodes again. Should that
		// ever fail the call still counts, without its input.
		return name, nil, true
	}
	return name, raw, true
}
