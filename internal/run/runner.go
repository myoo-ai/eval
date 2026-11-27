package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/myoo-ai/eval/internal/result"
	"github.com/myoo-ai/eval/internal/skillset"
	"github.com/myoo-ai/eval/internal/suite"
)

// Run executes the suite and returns its results and results directory.
func Run(ctx context.Context, opts Options) (*result.Results, string, error) {
	con := newConsole(opts.Log, opts.Verbose)
	defer con.close()
	opts.Log = con
	r, err := newRunner(ctx, opts, con)
	if err != nil {
		return nil, "", err
	}
	defer func() {
		if err := r.close(); err != nil {
			fmt.Fprintf(r.log, "warning: %v\n", err)
		}
	}()
	jobs, cases, err := r.plan()
	if err != nil {
		return nil, "", err
	}
	if err := r.openResults(cases); err != nil {
		return nil, "", err
	}
	done := r.reusable()
	var todo []*job
	for _, j := range jobs {
		if prev, ok := done[j.fingerprint]; ok {
			r.res.Runs = append(r.res.Runs, prev)
			continue
		}
		todo = append(todo, j)
	}
	fmt.Fprintf(r.log, "%d runs planned, %d reused, results in %s\n", len(jobs), len(jobs)-len(todo), r.out)
	con.plan(len(todo))
	r.execAll(ctx, todo)
	r.res.Finished = now()
	r.res.CostUSD = r.spentNow()
	if ctx.Err() != nil && r.res.Partial == "" {
		r.res.Partial = "interrupted"
	}
	slices.SortFunc(r.res.Runs, func(a, b result.Run) int { return strings.Compare(a.ID, b.ID) })
	if err := r.writeJSON(filepath.Join(r.out, ResultsFile), r.res); err != nil {
		return r.res, r.out, err
	}
	return r.res, r.out, markLatest(r.out)
}

func (r *Runner) spentNow() float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.spent
}

// execAll runs jobs on a fixed number of workers. Once the budget is
// spent or the context ends, the remaining jobs are recorded as skipped.
func (r *Runner) execAll(ctx context.Context, todo []*job) {
	jobs := make(chan *job)
	var wg sync.WaitGroup
	var finished int
	workers := max(1, r.opts.Jobs)
	for range workers {
		wg.Go(func() {
			for j := range jobs {
				r.con.start(j.id)
				run := r.runOrSkip(ctx, j)
				r.mu.Lock()
				r.res.Runs = append(r.res.Runs, run)
				finished++
				n := finished
				r.mu.Unlock()
				r.con.finish(j.id)
				r.progress(n, len(todo), run)
			}
		})
	}
	for _, j := range todo {
		jobs <- j
	}
	close(jobs)
	wg.Wait()
}

func (r *Runner) runOrSkip(ctx context.Context, j *job) result.Run {
	skipped := func(reason string) result.Run {
		return result.Run{ID: j.id, Case: j.c.Name, Harness: j.harness, Arm: j.arm.Name, Index: j.index, Status: result.StatusSkipped, Error: reason, Fingerprint: j.fingerprint}
	}
	partial := func(reason string) result.Run {
		r.mu.Lock()
		if r.res.Partial == "" {
			r.res.Partial = reason
		}
		r.mu.Unlock()
		return skipped(reason)
	}
	if ctx.Err() != nil {
		return partial("interrupted")
	}
	if missing := MissingTools(r.s, j.c); len(missing) > 0 {
		return skipped("requires " + strings.Join(missing, ", ") + ", which the sandbox PATH does not hold")
	}
	if r.opts.MaxCost > 0 && r.spentNow() >= r.opts.MaxCost {
		return partial(fmt.Sprintf("budget of $%.2f reached", r.opts.MaxCost))
	}
	run := r.runOne(ctx, j)
	r.addCost(run.Usage.CostUSD)
	return run
}

func (r *Runner) progress(n, total int, run result.Run) {
	status := run.Status
	if run.Status == result.StatusOK {
		status = fmt.Sprintf("score %.2f", run.Score)
		if run.Pass {
			status += " pass"
		}
	}
	line := fmt.Sprintf("[%d/%d] %s %s %s #%d %s $%.3f %.0fs", n, total, run.Case, run.Harness, run.Arm, run.Index+1, status, run.Usage.CostUSD, run.Seconds)
	if run.Error != "" && run.Status != result.StatusOK {
		line += " (" + clipText(run.Error, 160) + ")"
	}
	fmt.Fprintln(r.log, line)
}

// plan lists the jobs. Runs of the same case and index sit next to each
// other across arms, so model drift during a long run hits arms alike.
func (r *Runner) plan() ([]*job, []*suite.Case, error) {
	cases, err := r.selectCases()
	if err != nil {
		return nil, nil, err
	}
	hashes := map[string]string{}
	for _, c := range cases {
		if hashes[c.Name], err = caseHash(c); err != nil {
			return nil, nil, err
		}
	}
	maxRuns := 0
	for _, c := range cases {
		maxRuns = max(maxRuns, r.runsFor(c))
	}
	var jobs []*job
	for i := range maxRuns {
		for _, c := range cases {
			if i >= r.runsFor(c) {
				continue
			}
			jobs = append(jobs, r.caseJobs(c, i, hashes[c.Name])...)
		}
	}
	if len(jobs) == 0 {
		return nil, nil, fmt.Errorf("nothing to run: %d cases selected, check --case, --tag, --harness and --arm", len(cases))
	}
	return jobs, cases, nil
}

func (r *Runner) runsFor(c *suite.Case) int {
	if r.opts.Runs > 0 {
		return r.opts.Runs
	}
	return c.Runs
}

func (r *Runner) caseJobs(c *suite.Case, index int, caseHash string) []*job {
	var out []*job
	for _, h := range r.opts.Harnesses {
		if len(c.Harnesses) > 0 && !slices.Contains(c.Harnesses, h) {
			continue
		}
		for _, name := range r.opts.Arms {
			a := r.arms[name]
			if len(c.Arms) > 0 && !slices.Contains(c.Arms, name) {
				continue
			}
			if c.Kind == suite.KindTrigger && len(a.Installed()) == 0 {
				continue
			}
			id := fmt.Sprintf("%s/%s/%s/%d", c.Name, h, safeID(name), index+1)
			out = append(out, &job{c: c, harness: h, arm: a, index: index, id: id, fingerprint: r.fingerprint(c, caseHash, h, a, index)})
		}
	}
	return out
}

func safeID(s string) string {
	return strings.NewReplacer(":", "-", "/", "-", " ", "-").Replace(s)
}

func (r *Runner) selectCases() ([]*suite.Case, error) {
	failing, err := failingCases(r.opts.Failing)
	if err != nil {
		return nil, err
	}
	var out []*suite.Case
	for _, c := range r.s.Cases {
		if len(r.opts.Cases) > 0 && !slices.ContainsFunc(r.opts.Cases, func(g string) bool { return suite.MatchGlob(g, c.Name) || strings.Contains(c.Name, g) }) {
			continue
		}
		if len(r.opts.Tags) > 0 && !slices.ContainsFunc(r.opts.Tags, func(t string) bool { return slices.Contains(c.Tags, t) }) {
			continue
		}
		if failing != nil && !failing[c.Name] {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

// failingCases lists cases that had a failed or broken run in an earlier
// results directory. Nil means no filter.
func failingCases(dir string) (map[string]bool, error) {
	if dir == "" {
		return nil, nil
	}
	res, err := Load(dir)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, run := range res.Runs {
		if run.Status != result.StatusOK || !run.Pass {
			out[run.Case] = true
		}
	}
	return out, nil
}

// caseHash covers everything about a case that changes what the agent
// sees. With more than one try, grades decide whether the agent gets the
// retry prompt, so graders, max_changed_lines and the eval directory count
// too. With one try, editing them does not force new runs.
func caseHash(c *suite.Case) (string, error) {
	fields := map[string]any{
		"prompt": c.Prompt, "setup": c.Setup, "env": c.Env, "stubs": c.Stubs, "network": c.Network,
		"kind": c.Kind, "window": c.Window, "max_turns": c.MaxTurns, "timeout": c.Timeout, "skills": c.Skills,
		"tries": c.Tries, "retry_prompt": c.RetryPrompt, "max_tokens": c.MaxTokens, "expect": c.Expect, "acceptable": c.Acceptable,
	}
	var trees []string
	if c.Workspace != "" {
		trees = append(trees, filepath.Join(c.Dir, c.Workspace))
	}
	if c.Tries > 1 {
		fields["graders"], fields["max_changed_lines"] = c.Graders, c.MaxChangedLines
		if st, err := os.Stat(c.EvalPath()); err == nil && st.IsDir() {
			trees = append(trees, c.EvalPath())
		}
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return "", fmt.Errorf("hash case %s: %w", c.Name, err)
	}
	h := sha256.New()
	h.Write(data)
	for _, dir := range trees {
		tree, err := skillset.HashTree(dir)
		if err != nil {
			return "", err
		}
		h.Write([]byte("\x00" + tree))
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

// fingerprint identifies one run for --resume. When judge verdicts decide
// whether a case retries, the judge harness and model are part of it.
func (r *Runner) fingerprint(c *suite.Case, caseHash, harnessName string, a *arm, index int) string {
	info := r.harn[harnessName]
	armHash := "none"
	if a.Set != nil {
		armHash = a.Set.Hash
	}
	parts := []string{caseHash, harnessName, info.bin.SHA, info.model, a.Name, armHash, fmt.Sprint(index)}
	if r.judge != nil && c.Tries > 1 && slices.ContainsFunc(c.Graders, func(g suite.Grader) bool { return g.Judge != "" }) {
		parts = append(parts, r.judge.info.h.Name(), r.judge.info.model)
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])[:16]
}

// openResults creates or reopens the results directory and its header.
func (r *Runner) openResults(cases []*suite.Case) error {
	r.out = r.opts.Out
	if r.opts.Resume {
		if err := os.MkdirAll(filepath.Join(r.out, "runs"), 0o755); err != nil {
			return fmt.Errorf("open results directory: %w", err)
		}
	} else {
		dir, err := NewResultsDir(r.opts.Out)
		if err != nil {
			return err
		}
		r.out = dir
	}
	r.res = &result.Results{
		Version: ResultsVersion, Suite: r.s.Name, SuiteDir: r.s.Dir, Started: now(), Arms: r.opts.Arms,
		Harnesses: r.opts.Harnesses, Margin: r.s.Margin, Provenance: map[string]result.Provenance{},
		ArmInfo: map[string]result.Arm{}, Sandbox: string(r.kind), Tool: r.opts.Version,
	}
	for name, info := range r.harn {
		p := result.Provenance{Harness: name, Binary: info.bin.Path, Version: info.bin.Version, BinarySHA: info.bin.SHA, Model: info.model}
		if r.judge != nil {
			p.Judge = r.judge.info.h.Name() + "/" + r.judge.info.model
		}
		r.res.Provenance[name] = p
	}
	for name, a := range r.arms {
		info := result.Arm{Name: name, Hash: "none", Skills: a.Installed()}
		if a.Set != nil {
			info.Hash = a.Set.Hash
		}
		if a.Preload {
			info.Note = "skill bodies are put in front of the prompt"
		}
		r.res.ArmInfo[name] = info
	}
	for _, c := range cases {
		hash, err := caseHash(c)
		if err != nil {
			return err
		}
		r.res.Cases = append(r.res.Cases, result.Case{Name: c.Name, Kind: c.Kind, Tags: c.Tags, Skills: c.Skills, Expect: c.Expect, Acceptable: c.Acceptable, Query: c.Query, Hash: hash})
	}
	return nil
}

// reusable returns finished runs of a resumed results directory by
// fingerprint. Errors are rerun when Retry is set, skipped runs always.
func (r *Runner) reusable() map[string]result.Run {
	out := map[string]result.Run{}
	if !r.opts.Resume {
		return out
	}
	runs, err := loadRuns(r.out)
	if err != nil {
		fmt.Fprintf(r.log, "warning: cannot reuse earlier runs: %v\n", err)
		return out
	}
	for _, run := range runs {
		switch {
		case run.Status == result.StatusSkipped:
		case run.Status != result.StatusOK && r.opts.Retry:
		default:
			out[run.Fingerprint] = run
		}
	}
	return out
}
