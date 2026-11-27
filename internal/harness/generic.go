package harness

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/myoo-ai/eval/internal/suite"
	"github.com/myoo-ai/eval/internal/trace"
)

// generic runs any CLI defined in eval.yml. It installs skills into a
// directory under HOME and reads the output as plain text or in the
// stream format of a built-in harness.
type generic struct {
	name string
	def  suite.Harness
}

func newGeneric(name string, def suite.Harness) (Harness, error) {
	if len(def.Command) == 0 {
		return nil, fmt.Errorf("harness %s in eval.yml has no command", name)
	}
	switch def.Output {
	case "", "text", Claude, Omp:
	default:
		return nil, fmt.Errorf("harness %s: output %q is not one of text, claude, omp", name, def.Output)
	}
	return generic{name: name, def: def}, nil
}

func (g generic) Name() string { return g.name }

func (generic) DefaultModel() string { return "" }

func (g generic) Locate(ctx context.Context) (Binary, error) {
	b, err := locate(ctx, g.def.Command[0], g.def.Version...)
	if err != nil {
		return b, err
	}
	if dir, ok := underHome(b.Path); ok {
		b.Read = append(b.Read, dir)
	}
	return b, nil
}

func (g generic) Hosts(string) []string { return g.def.Hosts }

func (g generic) Credentials(context.Context, string) (map[string]string, error) {
	out := map[string]string{}
	for _, name := range g.def.AuthEnv {
		if v := os.Getenv(name); v != "" {
			out[name] = v
		}
	}
	if len(g.def.AuthEnv) > 0 && len(out) == 0 {
		return nil, fmt.Errorf("harness %s needs one of %s in the environment", g.name, strings.Join(g.def.AuthEnv, ", "))
	}
	return out, nil
}

func (g generic) Prepare(bin Binary, req *Request) (*Launch, error) {
	if req.Continue && len(g.def.Continue) == 0 {
		return nil, fmt.Errorf("harness %s has no continue arguments in eval.yml: %w", g.name, ErrNoContinue)
	}
	l := &Launch{Env: map[string]string{}}
	for k, v := range g.def.Env {
		l.Env[k] = v
	}
	fromPlugins, notes, err := pluginSkills("harness "+g.name, req.Plugins)
	if err != nil {
		return nil, err
	}
	l.Notes = notes
	skills := slices.Concat(req.Skills, fromPlugins)
	switch {
	case g.def.SkillsDir != "":
		if err := copyInto(filepath.Join(req.Home, g.def.SkillsDir), skills); err != nil {
			return nil, err
		}
	case len(skills) > 0:
		l.Notes = append(l.Notes, fmt.Sprintf("harness %s has no skills_dir, the arm's skills were not installed", g.name))
	}
	if len(req.Agents)+len(req.Rules) > 0 {
		l.Notes = append(l.Notes, fmt.Sprintf("harness %s does not load agents or rules", g.name))
	}
	args := g.def.Command[1:]
	if req.Continue {
		args = slices.Concat(args, g.def.Continue)
	}
	argv := []string{bin.Path}
	hasPrompt := false
	for _, a := range args {
		hasPrompt = hasPrompt || strings.Contains(a, "{prompt}")
		a = strings.ReplaceAll(a, "{prompt}", req.Prompt)
		a = strings.ReplaceAll(a, "{model}", req.Model)
		argv = append(argv, strings.ReplaceAll(a, "{workspace}", req.Work))
	}
	argv = append(argv, req.Args...)
	if !hasPrompt {
		argv = append(argv, req.Prompt)
	}
	l.Argv = argv
	return l, nil
}

func (g generic) NewParser() Parser {
	switch g.def.Output {
	case Claude:
		p := newClaudeParser()
		p.t.Harness = g.name
		return p
	case Omp:
		p := newOmpParser()
		p.t.Harness = g.name
		return p
	}
	return &textParser{t: trace.Trace{Harness: g.name}}
}

// textParser keeps stdout as the final message. It sees no tool calls,
// so skill and tool graders have nothing to match for such harnesses.
type textParser struct {
	t     trace.Trace
	lines []string
}

func (p *textParser) Feed(line []byte, at time.Time) {
	p.lines = append(p.lines, string(line))
	p.t.Final = strings.TrimSpace(strings.Join(p.lines, "\n"))
	p.t.Messages = []trace.Message{{Role: "assistant", Text: p.t.Final, Time: at}}
}

func (p *textParser) Trace() *trace.Trace { return &p.t }
