package harness

import (
	"bufio"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/myoo-ai/eval/internal/trace"
)

func feedFile(t *testing.T, p Parser, path string) *trace.Trace {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	at := time.Unix(0, 0)
	for sc.Scan() {
		at = at.Add(time.Second)
		p.Feed(sc.Bytes(), at)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return p.Trace()
}

func TestOmpParser(t *testing.T) {
	tr := feedFile(t, newOmpParser(), "testdata/omp-skill.jsonl")
	if tr.Model != "claude-haiku-5-5" {
		t.Errorf("model = %q, want claude-haiku-5-5", tr.Model)
	}
	if got := len(tr.Tools); got != 2 {
		t.Fatalf("tool calls = %d, want 2", got)
	}
	if tr.Tools[0].Name != "read" || tr.Tools[1].Name != "write" {
		t.Errorf("tools = %s, %s, want read, write", tr.Tools[0].Name, tr.Tools[1].Name)
	}
	if tr.Tools[1].Output == "" {
		t.Error("write tool result was not attached")
	}
	if tr.Turns != 3 {
		t.Errorf("turns = %d, want 3", tr.Turns)
	}
	if tr.Usage.CostUSD <= 0 || tr.Usage.Total() == 0 {
		t.Errorf("usage = %+v, want tokens and cost", tr.Usage)
	}
	if tr.Final == "" {
		t.Error("final message is empty")
	}
	DetectSkills(tr, SkillNames{"greet-pirate": "greet-pirate"})
	if got := tr.LoadedSkills(); !slices.Equal(got, []string{"greet-pirate"}) {
		t.Errorf("loaded skills = %v, want [greet-pirate]", got)
	}
}

func TestClaudeParser(t *testing.T) {
	tr := feedFile(t, newClaudeParser(), "testdata/claude-skill.jsonl")
	if tr.Final != "Saved the greeting to greeting.txt." {
		t.Errorf("final = %q", tr.Final)
	}
	if !slices.Equal(tr.Visible, []string{"greet-pirate", "pdf"}) {
		t.Errorf("visible skills = %v", tr.Visible)
	}
	want := trace.Usage{Input: 10, Output: 20, CacheRead: 300, CacheWrite: 40, CostUSD: 0.0123}
	if tr.Usage != want {
		t.Errorf("usage = %+v, want %+v", tr.Usage, want)
	}
	if tr.Turns != 3 || tr.StopCause != "success" {
		t.Errorf("turns = %d stop = %q, want 3 success", tr.Turns, tr.StopCause)
	}
	if got := tr.Tools[1].Output; got != "(no output)" {
		t.Errorf("bash output = %q, want (no output)", got)
	}
	if tr.Tools[2].Agent != "t9" {
		t.Errorf("sub-agent call agent = %q, want t9", tr.Tools[2].Agent)
	}
	DetectSkills(tr, SkillNames{"greet-pirate": "greet-pirate", "pdf": "pdf"})
	if got := tr.LoadedSkills(); !slices.Equal(got, []string{"greet-pirate", "pdf"}) {
		t.Errorf("loaded skills = %v, want [greet-pirate pdf]", got)
	}
}

func TestSkillOf(t *testing.T) {
	names := SkillNames{"prose": "prose", "db-dir": "database"}
	tests := []struct {
		name  string
		tool  string
		input string
		want  string
	}{
		{"claude skill tool", "Skill", `{"skill":"sansec:prose"}`, "prose"},
		{"omp skill url", "read", `{"path":"skill://prose"}`, "prose"},
		{"omp reference file", "read", `{"path":"skill://prose/references/rules.md"}`, "prose"},
		{"omp namespaced", "read", `{"path":"skill://sansec/prose"}`, "prose"},
		{"read by path", "Read", `{"file_path":"/h/.claude/skills/db-dir/SKILL.md"}`, "database"},
		{"cat by path", "bash", `{"command":"cat ~/.agents/skills/db-dir/SKILL.md"}`, "database"},
		{"writing a skill", "write", `{"path":"skills/new/SKILL.md","content":"x"}`, ""},
		{"unrelated read", "read", `{"path":"main.go"}`, ""},
		{"pi read", "read", `{"path":"/h/.pi/agent/skills/prose/SKILL.md"}`, "prose"},
		{"codex sed", "command_execution", `{"command":"/bin/zsh -lc \"sed -n '1,200p' /h/.agents/skills/db-dir/SKILL.md\""}`, "database"},
		{"codex cat", "command_execution", `{"command":"bash -lc 'cat .agents/skills/prose/SKILL.md'"}`, "prose"},
		{"codex ls", "command_execution", `{"command":"bash -lc 'ls .agents/skills/prose/SKILL.md'"}`, ""},
		{"codex file change", "file_change", `{"changes":[{"path":"skills/prose/SKILL.md","kind":"add"}]}`, ""},
		{"agy view file", "view_file", `{"AbsolutePath":"/h/.gemini/config/skills/prose/SKILL.md"}`, "prose"},
		{"agy replace", "replace_file_content", `{"TargetFile":"skills/prose/SKILL.md"}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := SkillOf(trace.ToolCall{Name: tt.tool, Input: []byte(tt.input)}, names)
			if got != tt.want {
				t.Errorf("SkillOf(%s %s) = %q, want %q", tt.tool, tt.input, got, tt.want)
			}
		})
	}
}

func TestPiParser(t *testing.T) {
	tr := feedFile(t, piHarness{}.NewParser(), "testdata/pi-skill.jsonl")
	if tr.Harness != Pi || tr.Model != "claude-haiku-5-5" || tr.Session != "01a21b25-d214-7061-b051-10bcbc53bcea" {
		t.Errorf("harness %q model %q session %q", tr.Harness, tr.Model, tr.Session)
	}
	if len(tr.Tools) != 2 || tr.Tools[0].Name != "read" || tr.Tools[1].Name != "bash" {
		t.Fatalf("tools = %+v, want read and bash", tr.Tools)
	}
	if tr.Tools[1].Output != "greeted\n" {
		t.Errorf("bash output = %q, want greeted", tr.Tools[1].Output)
	}
	if tr.Final != "Ahoy, Kevin! Fair winds and following seas to ye!" {
		t.Errorf("final = %q", tr.Final)
	}
	if tr.Turns != 4 {
		t.Errorf("turns = %d, want 4", tr.Turns)
	}
	if u := tr.Usage; u.Input != 8 || u.Output != 160 || u.CacheRead != 6089 || u.CacheWrite != 1346 || u.CostUSD <= 0 {
		t.Errorf("usage = %+v", u)
	}
	if tr.Error != "529 overloaded_error: Overloaded" || tr.StopCause != "error" {
		t.Errorf("error %q stop %q, want the overloaded error", tr.Error, tr.StopCause)
	}
	DetectSkills(tr, SkillNames{"greet-pirate": "greet-pirate"})
	if got := tr.LoadedSkills(); !slices.Equal(got, []string{"greet-pirate"}) {
		t.Errorf("loaded skills = %v, want [greet-pirate]", got)
	}
}

func TestCodexParser(t *testing.T) {
	tr := feedFile(t, newCodexParser(), "testdata/codex-skill.jsonl")
	if tr.Session != "0199a213-81c0-7800-8aa1-bbab2a035a53" {
		t.Errorf("session = %q", tr.Session)
	}
	var names []string
	for _, c := range tr.Tools {
		names = append(names, c.Name)
	}
	want := []string{"command_execution", "command_execution", "command_execution", "file_change", "mcp__docs__search"}
	if !slices.Equal(names, want) {
		t.Fatalf("tools = %v, want %v", names, want)
	}
	if !tr.Tools[2].IsError || tr.Tools[1].IsError {
		t.Errorf("failed command IsError = %v, good one %v", tr.Tools[2].IsError, tr.Tools[1].IsError)
	}
	if tr.Tools[1].InputText() != `/bin/zsh -lc "sed -n '1,200p' /h/.agents/skills/greet-pirate/SKILL.md"` {
		t.Errorf("command input = %s", tr.Tools[1].InputText())
	}
	if !strings.Contains(tr.Tools[4].Output, "no hits") {
		t.Errorf("mcp output = %q", tr.Tools[4].Output)
	}
	if tr.Final != "Saved the greeting to greeting.txt." || tr.Turns != 1 || tr.StopCause != "completed" {
		t.Errorf("final %q turns %d stop %q", tr.Final, tr.Turns, tr.StopCause)
	}
	if wantUsage := (trace.Usage{Input: 315, Output: 122, CacheRead: 24448}); tr.Usage != wantUsage {
		t.Errorf("usage = %+v, want %+v", tr.Usage, wantUsage)
	}
	if tr.Error != "" {
		t.Errorf("error = %q, a reconnect is no failure", tr.Error)
	}
	DetectSkills(tr, SkillNames{"greet-pirate": "greet-pirate"})
	if got := tr.LoadedSkills(); !slices.Equal(got, []string{"greet-pirate"}) || tr.Skills[0].Tool != 1 {
		t.Errorf("loaded skills = %+v, want greet-pirate from tool 1", tr.Skills)
	}

	p := newCodexParser()
	p.Feed([]byte(`{"type":"turn.failed","error":{"message":"stream disconnected"}}`), time.Unix(1, 0))
	if p.Trace().Error != "stream disconnected" {
		t.Errorf("turn.failed error = %q", p.Trace().Error)
	}
}

func TestAgyParser(t *testing.T) {
	tr := feedFile(t, newAgyParser(), "testdata/agy-skill.jsonl")
	if tr.Session != "c3b66b04-0d2e-4f4b-9a51-2f0e7c9b1a10" || tr.Model != "gemini-3-pro" {
		t.Errorf("session %q model %q", tr.Session, tr.Model)
	}
	if len(tr.Tools) != 3 || tr.Tools[0].Name != "view_file" || tr.Tools[2].Name != "write_to_file" {
		t.Fatalf("tools = %+v", tr.Tools)
	}
	if !strings.Contains(tr.Tools[0].Output, "greet-pirate") {
		t.Errorf("view_file output = %q", tr.Tools[0].Output)
	}
	if !tr.Tools[1].IsError || !strings.Contains(tr.Tools[1].Output, "No such file") {
		t.Errorf("failed command = %+v", tr.Tools[1])
	}
	if len(tr.Messages) != 1 || tr.Messages[0].Text != "Ahoy, Kevin!\n" || tr.Final != "Ahoy, Kevin!\n" {
		t.Errorf("messages %+v final %q", tr.Messages, tr.Final)
	}
	if wantUsage := (trace.Usage{Input: 2305, Output: 589, CacheRead: 8113}); tr.Usage != wantUsage {
		t.Errorf("usage = %+v, want %+v", tr.Usage, wantUsage)
	}
	if tr.Turns != 1 || tr.StopCause != "SUCCESS" || tr.Error != "" {
		t.Errorf("turns %d stop %q error %q", tr.Turns, tr.StopCause, tr.Error)
	}
	DetectSkills(tr, SkillNames{"greet-pirate": "greet-pirate"})
	if got := tr.LoadedSkills(); !slices.Equal(got, []string{"greet-pirate"}) {
		t.Errorf("loaded skills = %v, want [greet-pirate]", got)
	}

	p := newAgyParser()
	p.Feed([]byte(`{"event":"result","result":{"status":"ERROR","error":"authentication required"}}`), time.Unix(1, 0))
	if p.Trace().Error != "authentication required" {
		t.Errorf("result error = %q", p.Trace().Error)
	}
}
