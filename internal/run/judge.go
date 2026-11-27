package run

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/myoo-ai/eval/internal/harness"
	"github.com/myoo-ai/eval/internal/result"
)

//go:embed prompts/judge-system.txt
var judgeSystem string

//go:embed prompts/judge-user.txt
var judgeUser string

// judge answers judge graders with a harness in judge mode, which has no
// tools or skills and a fixed system prompt. Each vote is its own
// sandboxed run.
type judge struct {
	r     *Runner
	info  *harnessInfo
	votes int

	mu   sync.Mutex
	cost float64
}

func (r *Runner) setupJudge(ctx context.Context) error {
	needed := false
	for _, c := range r.s.Cases {
		for _, g := range c.Graders {
			needed = needed || g.Judge != ""
		}
	}
	if !needed {
		return nil
	}
	var info *harnessInfo
	var err error
	if name := r.opts.Judge; name != "" {
		info, err = r.openHarness(ctx, name, r.opts.JudgeModel)
		if err != nil {
			return fmt.Errorf("judge: %w", err)
		}
	} else if info, err = r.findJudge(ctx); err != nil {
		return err
	}
	for _, v := range info.creds {
		if len(v) >= 8 {
			r.secrets = append(r.secrets, v)
		}
	}
	r.judge = &judge{r: r, info: info, votes: r.s.Judge.Votes}
	return nil
}

// findJudge picks the first built-in harness, in the order of
// harness.Builtins, that is installed and has credentials.
func (r *Runner) findJudge(ctx context.Context) (*harnessInfo, error) {
	var reasons []string
	for _, name := range harness.Installed() {
		info, err := r.openHarness(ctx, name, r.opts.JudgeModel)
		if err == nil {
			return info, nil
		}
		reasons = append(reasons, err.Error())
	}
	msg := "cases use judge graders and no judge harness is ready, install one of " + strings.Join(harness.Builtins, ", ") + " with credentials or pass --judge"
	if len(reasons) > 0 {
		msg += ": " + strings.Join(reasons, "; ")
	}
	return nil, errors.New(msg)
}

// openHarness locates a harness and gets its credentials for model, or
// for the harness's default model when model is empty.
func (r *Runner) openHarness(ctx context.Context, name, model string) (*harnessInfo, error) {
	h, err := harness.Get(name, r.s.Custom)
	if err != nil {
		return nil, err
	}
	bin, err := h.Locate(ctx)
	if err != nil {
		return nil, err
	}
	if model == "" {
		model = h.DefaultModel()
	}
	creds, err := h.Credentials(ctx, model)
	if err != nil {
		return nil, err
	}
	return &harnessInfo{h: h, bin: bin, model: model, creds: creds}, nil
}

type judgeReply struct {
	Verdict  string `json:"verdict"`
	Evidence string `json:"evidence"`
	Reason   string `json:"reason"`
}

// Verdict asks the judge votes times and takes the majority. A pass vote
// whose evidence is not in the content counts as unknown, so a judge cannot
// pass content by inventing a quote.
func (j *judge) Verdict(ctx context.Context, criterion, content string, votes int) (string, string, error) {
	if votes <= 0 {
		votes = j.votes
	}
	tally := map[string]int{}
	var reasons []string
	for range votes {
		reply, err := j.ask(ctx, criterion, content)
		if err != nil {
			return "", "", err
		}
		v := strings.ToLower(reply.Verdict)
		if v == result.GradePass && !quoted(content, reply.Evidence) {
			v = "unknown"
			reply.Reason = "evidence not found in content: " + reply.Reason
		}
		tally[v]++
		reasons = append(reasons, v+": "+reply.Reason)
	}
	detail := strings.Join(reasons, " | ")
	for _, v := range []string{result.GradePass, result.GradeFail} {
		if tally[v]*2 > votes {
			return v, detail, nil
		}
	}
	return "unknown", detail, nil
}

func (j *judge) ask(ctx context.Context, criterion, content string) (judgeReply, error) {
	marker := "CONTENT-" + rand.Text()[:12]
	prompt := strings.NewReplacer(
		"{{criterion}}", criterion,
		"{{open}}", "BEGIN "+marker,
		"{{close}}", "END "+marker,
		"{{content}}", content,
	).Replace(judgeUser)
	b, err := openBox(boxConfig{
		Kind: j.r.kind, Parent: j.r.tmp, Prefix: "judge-", Self: j.r.opts.Self, Network: true,
		Allow: j.info.h.Hosts(j.info.model), Read: j.info.bin.Read, Path: j.info.bin.Dirs,
	})
	if err != nil {
		return judgeReply{}, err
	}
	defer func() {
		// The judge's run root holds nothing worth keeping, and a failed
		// cleanup leaves only a temp directory behind.
		_ = b.discard(nil)
	}()
	req := &harness.Request{Prompt: prompt, Model: j.info.model, Home: b.l.Home, Work: b.l.Work, Tmp: b.l.Tmp, System: judgeSystem, NoTools: true}
	launch, err := j.info.h.Prepare(j.info.bin, req)
	if err != nil {
		return judgeReply{}, err
	}
	env := map[string]string{}
	for k, v := range launch.Env {
		env[k] = v
	}
	for k, v := range j.info.creds {
		env[k] = v
	}
	parser := j.info.h.NewParser()
	var stderr bytes.Buffer
	res, err := b.exec(ctx, launch.Argv, env, b.l.Work, judgeTimeout, func(line []byte, _ func()) { parser.Feed(line, now()) }, &stderr)
	if err != nil {
		return judgeReply{}, fmt.Errorf("judge run: %w", err)
	}
	t := parser.Trace()
	j.mu.Lock()
	j.cost += t.Usage.CostUSD
	j.mu.Unlock()
	j.r.addCost(t.Usage.CostUSD)
	if res.TimedOut {
		return judgeReply{}, errors.New("judge timed out")
	}
	reply, err := parseReply(t.Final)
	if err != nil {
		return judgeReply{}, fmt.Errorf("judge (%s, exit %d): %w: %s", j.info.h.Name(), res.Exit, err, clipText(stderr.String()+t.Error, 300))
	}
	return reply, nil
}

// parseReply reads the last JSON object of the judge's answer.
func parseReply(text string) (judgeReply, error) {
	end := strings.LastIndexByte(text, '}')
	for start := end; start >= 0; start-- {
		if text[start] != '{' {
			continue
		}
		var r judgeReply
		if err := json.Unmarshal([]byte(text[start:end+1]), &r); err == nil && r.Verdict != "" {
			return r, nil
		}
	}
	return judgeReply{}, fmt.Errorf("no verdict JSON in judge reply %q", clipText(text, 200))
}

// quoted checks that evidence appears in content, ignoring whitespace
// differences.
func quoted(content, evidence string) bool {
	ev := strings.Join(strings.Fields(evidence), " ")
	if ev == "" {
		return false
	}
	return strings.Contains(strings.Join(strings.Fields(content), " "), ev)
}

func clipText(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}
