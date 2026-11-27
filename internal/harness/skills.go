package harness

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/myoo-ai/eval/internal/trace"
)

var (
	skillURL  = regexp.MustCompile(`skill://([A-Za-z0-9._-]+)(?:/([A-Za-z0-9._-]+))?`)
	skillFile = regexp.MustCompile(`([A-Za-z0-9._-]+)/SKILL\.md`)
	// skillRead matches a shell command that prints a SKILL.md, the way
	// Codex reads a skill.
	skillRead = regexp.MustCompile(`(?:^|[\s;&|('"])(?:cat|sed|head|tail|less|more|nl|bat|awk|Get-Content)\s[^;&|]*?([A-Za-z0-9._-]+)/SKILL\.md`)
)

// SkillNames maps skill names and directory names to the canonical skill
// name, so loads by path and loads by name count as the same skill.
type SkillNames map[string]string

// SkillOf returns the skill a tool call loads. It recognizes Claude's
// Skill tool, skill:// reads (omp), Codex shell commands that print a
// SKILL.md, and any other tool input that names a SKILL.md path, which
// covers harnesses that read skills as files (read in pi, view_file in agy).
func SkillOf(c trace.ToolCall, names SkillNames) (string, bool) {
	switch {
	case c.Name == "Skill":
		return skillToolName(c, names)
	case c.Name == "command_execution":
		return codexSkill(c, names)
	case writes(c.Name):
		return "", false
	}
	input := string(c.Input)
	if m := skillURL.FindStringSubmatch(input); m != nil {
		if _, known := names[m[1]]; !known && m[2] != "" && m[2] != "SKILL.md" {
			if _, nested := names[m[2]]; nested {
				return names.canonical(m[2]), true
			}
		}
		return names.canonical(m[1]), true
	}
	if m := skillFile.FindStringSubmatch(input); m != nil {
		return names.canonical(m[1]), true
	}
	return "", false
}

func skillToolName(c trace.ToolCall, names SkillNames) (string, bool) {
	var in struct {
		Skill   string `json:"skill"`
		Command string `json:"command"`
	}
	if err := json.Unmarshal(c.Input, &in); err != nil {
		return "", false
	}
	name := in.Skill
	if name == "" {
		name = in.Command
	}
	if i := strings.LastIndexByte(name, ':'); i >= 0 {
		name = name[i+1:]
	}
	if name == "" {
		return "", false
	}
	return names.canonical(name), true
}

// codexSkill reads the skill a Codex command prints. A command that only
// lists or searches skill files loads none.
func codexSkill(c trace.ToolCall, names SkillNames) (string, bool) {
	var in struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(c.Input, &in); err != nil {
		return "", false
	}
	if m := skillRead.FindStringSubmatch(in.Command); m != nil {
		return names.canonical(m[1]), true
	}
	return "", false
}

// writes reports tools that create or change files. A skill path in their
// input belongs to a skill the agent is authoring.
func writes(tool string) bool {
	t := strings.ToLower(tool)
	return strings.Contains(t, "write") || strings.Contains(t, "edit") ||
		strings.Contains(t, "replace") || t == "file_change"
}

func (n SkillNames) canonical(name string) string {
	if c, ok := n[name]; ok {
		return c
	}
	return name
}

// DetectSkills records every skill load in the trace's tool calls.
func DetectSkills(t *trace.Trace, names SkillNames) {
	t.Skills = t.Skills[:0]
	for i, c := range t.Tools {
		if name, ok := SkillOf(c, names); ok {
			t.Skills = append(t.Skills, trace.Load{Name: name, Tool: i, Time: c.Time})
		}
	}
}
