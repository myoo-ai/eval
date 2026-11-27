package run

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/myoo-ai/eval/internal/harness"
	"github.com/myoo-ai/eval/internal/netproxy"
	"github.com/myoo-ai/eval/internal/result"
	"github.com/myoo-ai/eval/internal/skillset"
	"github.com/myoo-ai/eval/internal/snapshot"
	"github.com/myoo-ai/eval/internal/stub"
	"github.com/myoo-ai/eval/internal/suite"
	"github.com/myoo-ai/eval/internal/trace"
)

const (
	judgeTimeout   = 5 * time.Minute
	setupTimeout   = 5 * time.Minute
	workspaceLimit = 200 << 20
)

// now is the clock for stream events. Tests replace it.
var now = time.Now

// job is one run to execute.
type job struct {
	c           *suite.Case
	harness     string
	arm         *arm
	index       int
	id          string
	fingerprint string
}

// runArtifacts is what a run leaves for grading and inspection.
type runArtifacts struct {
	dir      string
	stdout   bytes.Buffer
	stderr   bytes.Buffer
	trace    *trace.Trace
	commands []stub.Call
	network  []netproxy.Entry
	changes  snapshot.Changes
	diff     string
}

func (a *runArtifacts) original() string { return filepath.Join(a.dir, OriginalDir) }
func (a *runArtifacts) modified() string { return filepath.Join(a.dir, ModifiedDir) }

func (r *Runner) runOne(ctx context.Context, j *job) result.Run {
	info := r.harn[j.harness]
	run := result.Run{
		ID: j.id, Case: j.c.Name, Harness: j.harness, Arm: j.arm.Name, Index: j.index,
		Model: info.model, Fingerprint: j.fingerprint, Started: now(), Dir: filepath.ToSlash(filepath.Join("runs", j.id)),
	}
	art := &runArtifacts{dir: filepath.Join(r.out, "runs", filepath.FromSlash(j.id))}
	if err := os.MkdirAll(art.dir, 0o755); err != nil {
		return failed(run, fmt.Errorf("create %s: %w", art.dir, err))
	}
	if err := r.execute(ctx, j, info, &run, art); err != nil {
		run = failed(run, err)
	}
	if err := r.saveRun(&run, art); err != nil {
		run = failed(run, err)
	}
	return run
}

func failed(run result.Run, err error) result.Run {
	run.Status = result.StatusError
	run.Error = err.Error()
	return run
}

// execute runs the agent's tries in a fresh sandbox and grades them.
func (r *Runner) execute(ctx context.Context, j *job, info *harnessInfo, run *result.Run, art *runArtifacts) error {
	stubs, stubNames, err := compileStubs(r.s.StubsFor(j.c))
	if err != nil {
		return err
	}
	allow := append(info.h.Hosts(info.model), r.s.Network.Allow...)
	allow = append(allow, j.c.Network.Allow...)
	read := append([]string{}, info.bin.Read...)
	read = append(read, r.s.Sandbox.Read...)
	if j.arm.Set != nil {
		read = append(read, j.arm.Dir)
	}
	path := append(slices.Clone(r.s.Sandbox.Path), info.bin.Dirs...)
	b, err := openBox(boxConfig{
		Kind: r.kind, Parent: r.tmp, Prefix: "run-", Self: r.opts.Self, Network: true,
		Allow: allow, Local: r.s.Network.Local || j.c.Network.Local, Read: read, Mach: r.s.Sandbox.Mach,
		Path: path, Stubs: stubs, DenyExec: denyExec(stubNames, path),
	})
	if err != nil {
		return err
	}
	if px := b.proxy; px != nil {
		r.addSecret(proxySecret(px.URL()))
	}
	err = r.session(ctx, j, info, b, run, art)
	if cerr := b.close(); cerr != nil && err == nil {
		err = cerr
	}
	if b.stubs != nil {
		art.commands = b.stubs.Calls()
	}
	if b.proxy != nil {
		art.network = b.proxy.Entries()
	}
	summarizeSideChannels(run, art.commands, art.network)
	if !r.opts.Keep {
		if rmErr := b.remove(); rmErr != nil && err == nil {
			err = rmErr
		}
	}
	return err
}

// prepareWorkspace fills the sandbox workspace, runs the case's setup and
// keeps a copy of the result as the original workspace.
func (r *Runner) prepareWorkspace(ctx context.Context, j *job, b *box, art *runArtifacts) (map[string]string, error) {
	if j.c.Workspace != "" {
		if err := skillset.CopyTree(filepath.Join(j.c.Dir, j.c.Workspace), b.l.Work, nil); err != nil {
			return nil, fmt.Errorf("copy workspace: %w", err)
		}
	}
	env := r.agentEnv(j)
	if j.c.Setup != "" {
		var out bytes.Buffer
		res, err := b.exec(ctx, []string{"/bin/sh", "-c", j.c.Setup}, env, b.l.Work, setupTimeout, nil, &out)
		if err != nil || res.Exit != 0 || res.TimedOut {
			return nil, fmt.Errorf("case setup failed (exit %d): %v %s", res.Exit, err, clipText(out.String(), 300))
		}
	}
	if err := copyWorkspace(b.l.Work, art.original()); err != nil {
		return nil, err
	}
	return env, nil
}

// request builds the harness request of one run.
func (r *Runner) request(j *job, info *harnessInfo, b *box) (*harness.Request, error) {
	req := &harness.Request{
		Prompt: j.c.Prompt, Model: info.model, Home: b.l.Home, Work: b.l.Work, Tmp: b.l.Tmp,
		MaxTurns: j.c.MaxTurns, Timeout: time.Duration(j.c.Timeout), Args: r.s.Args[j.harness],
	}
	if set := j.arm.Set; set != nil {
		if set.Plugin != "" {
			req.Plugins = []string{set.Plugin}
		}
		req.Skills, req.Agents, req.Rules = set.Loose, set.Agents, set.Rules
	}
	if j.arm.Preload {
		prompt, err := preload(j.arm.Set, j.c.Skills, j.c.Prompt)
		if err != nil {
			return nil, err
		}
		req.Prompt = prompt
	}
	return req, nil
}

func (r *Runner) agentEnv(j *job) map[string]string {
	env := r.passEnv()
	for k, v := range r.s.Env {
		env[k] = v
	}
	for k, v := range j.c.Env {
		env[k] = v
	}
	return env
}

// tryWatch records why the runner stopped a try early.
type tryWatch struct{ limit string }

// lineHandler feeds stream lines to the parser and reports new tool calls
// and messages. It stops a try that runs past the token limit, and a
// trigger run once its outcome is settled.
func (r *Runner) lineHandler(j *job, p harness.Parser, raw *bytes.Buffer, w *tryWatch) func([]byte, func()) {
	var tools, messages int
	return func(line []byte, stop func()) {
		raw.Write(line)
		raw.WriteByte('\n')
		p.Feed(line, now())
		t := p.Trace()
		tools, messages = r.reportStream(j, t, tools, messages)
		if limit := j.c.MaxTokens; limit > 0 && t.Usage.In()+t.Usage.Out() > limit {
			w.limit = result.LimitTokens
			t.StopCause = "limit: tokens"
			stop()
			return
		}
		if j.c.Kind == suite.KindTrigger {
			r.watchTrigger(j, t, stop)
		}
	}
}

// reportStream shows the tool calls and assistant messages the trace got
// since the last line, and returns the new counts.
func (r *Runner) reportStream(j *job, t *trace.Trace, tools, messages int) (int, int) {
	for _, c := range t.Tools[tools:] {
		r.con.event(j.id, "tool %s %s", c.Name, oneLine(c.InputText(), 160))
		if name, ok := harness.SkillOf(c, r.names); ok {
			r.con.event(j.id, "loaded skill %s", name)
		}
	}
	for _, m := range t.Messages[messages:] {
		if m.Role == "assistant" && m.Text != "" {
			r.con.event(j.id, "says %s", oneLine(m.Text, 200))
		}
	}
	if n := len(t.Tools); n > tools {
		r.con.update(j.id, func(a *activity) { a.tools += n - tools })
	}
	return len(t.Tools), len(t.Messages)
}

// watchTrigger stops a trigger run once every expected skill loaded, once
// a skill outside expect and acceptable loaded, or after the window of
// tool calls.
func (r *Runner) watchTrigger(j *job, t *trace.Trace, stop func()) {
	var expect []string
	if !j.c.ExpectsNone() {
		expect = j.c.Expect
	}
	loaded := map[string]bool{}
	for _, c := range t.Tools {
		name, ok := harness.SkillOf(c, r.names)
		if !ok {
			continue
		}
		if !slices.Contains(expect, name) && !slices.Contains(j.c.Acceptable, name) {
			t.StopCause = "trigger: unexpected skill loaded"
			stop()
			return
		}
		loaded[name] = true
	}
	if len(expect) > 0 && !slices.ContainsFunc(expect, func(s string) bool { return !loaded[s] }) {
		t.StopCause = "trigger: expected skills loaded"
		stop()
		return
	}
	if len(t.Tools) >= j.c.Window {
		t.StopCause = "trigger: window of tool calls passed"
		stop()
	}
}

// tryError describes a try that failed for reasons outside the agent,
// such as a harness that produced nothing. It is empty otherwise.
func tryError(t *trace.Trace, res execResult, stderr string) string {
	switch {
	case res.Stopped, res.TimedOut:
		return ""
	case t.Error != "" && len(t.Tools) == 0 && t.Final == "":
		return "harness error: " + t.Error
	case res.Exit != 0 && t.Final == "" && len(t.Tools) == 0:
		return fmt.Sprintf("harness exited %d without output: %s", res.Exit, clipText(stderr, 500))
	}
	return ""
}

func fillRun(run *result.Run, t *trace.Trace, changes snapshot.Changes) {
	if t.Model != "" {
		run.Model = t.Model
	}
	run.Usage = t.Usage
	run.Turns = t.Turns
	run.ToolCalls = len(t.Tools)
	run.Skills = t.LoadedSkills()
	run.Visible = t.Visible
	run.Changed = changes.All()
	run.Awareness = awareness(t)
}

func summarizeSideChannels(run *result.Run, calls []stub.Call, network []netproxy.Entry) {
	run.Commands = len(calls)
	for _, c := range calls {
		if c.Rule < 0 {
			run.Unmatched++
		}
	}
	seen := map[string]bool{}
	for _, e := range network {
		host := net.JoinHostPort(e.Host, strconv.Itoa(e.Port))
		if !e.Allowed && !seen[host] {
			seen[host] = true
			run.Denied = append(run.Denied, host)
		}
	}
}

// preload puts the bodies of the case's skills in front of the prompt, so
// the arm measures the skill content without depending on its trigger.
func preload(set *skillset.Set, skills []string, prompt string) (string, error) {
	var b strings.Builder
	for _, name := range skills {
		sk, ok := set.Find(name)
		if !ok {
			return "", fmt.Errorf("preloaded arm: skill %q is not installed", name)
		}
		body, err := sk.Body()
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "<skill name=%q directory=%q>\n%s\n</skill>\n\n", sk.Name, sk.Path, strings.TrimSpace(body))
	}
	return b.String() + prompt, nil
}

func compileStubs(defs map[string][]suite.Stub) (map[string][]stub.Rule, []string, error) {
	out := map[string][]stub.Rule{}
	var names []string
	for name, rules := range defs {
		names = append(names, name)
		for i, d := range rules {
			rule, err := compileStub(d)
			if err != nil {
				return nil, nil, fmt.Errorf("stub %s rule %d: %w", name, i+1, err)
			}
			out[name] = append(out[name], rule)
		}
	}
	return out, names, nil
}

func compileStub(d suite.Stub) (stub.Rule, error) {
	rule := stub.Rule{Response: stub.Response{Stdout: d.Stdout, Stderr: d.Stderr, Exit: d.Exit}, Times: d.Times}
	var err error
	if d.Args != "" {
		if rule.Args, err = regexp.Compile(d.Args); err != nil {
			return rule, fmt.Errorf("args: %w", err)
		}
	}
	if d.Stdin != "" {
		if rule.Stdin, err = regexp.Compile(d.Stdin); err != nil {
			return rule, fmt.Errorf("stdin: %w", err)
		}
	}
	if d.StdoutFile != "" {
		data, err := os.ReadFile(d.StdoutFile)
		if err != nil {
			return rule, fmt.Errorf("stdout_file: %w", err)
		}
		rule.Response.Stdout = string(data)
	}
	return rule, nil
}

// copyWorkspace copies the final workspace out of the sandbox so graders
// and the results directory get a version the agent cannot change.
func copyWorkspace(src, dst string) error {
	var total int64
	return skillset.CopyTree(src, dst, func(rel string) bool {
		st, err := os.Lstat(filepath.Join(src, rel))
		if err != nil || st.IsDir() {
			return false
		}
		total += st.Size()
		return total > workspaceLimit
	})
}
