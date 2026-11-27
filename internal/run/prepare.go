package run

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/myoo-ai/eval/internal/harness"
	"github.com/myoo-ai/eval/internal/result"
	"github.com/myoo-ai/eval/internal/sandbox"
	"github.com/myoo-ai/eval/internal/skillset"
	"github.com/myoo-ai/eval/internal/suite"
)

// Runner holds what all runs of one invocation share.
type Runner struct {
	opts    Options
	s       *suite.Suite
	tmp     string
	kind    sandbox.Kind
	arms    map[string]*arm
	harn    map[string]*harnessInfo
	names   harness.SkillNames
	secrets []string
	judge   *judge
	out     string
	log     io.Writer
	// con shows progress. It is nil outside of Run, and its methods then
	// print nothing.
	con *console

	mu    sync.Mutex
	spent float64
	res   *result.Results
}

// arm is one staged variant of what the agent gets installed.
type arm struct {
	Name    string
	Set     *skillset.Set
	Dir     string
	Preload bool
}

type harnessInfo struct {
	h     harness.Harness
	bin   harness.Binary
	model string
	creds map[string]string
}

// Installed lists the skill names the arm installs.
func (a *arm) Installed() []string {
	if a.Set == nil {
		return nil
	}
	return a.Set.Names()
}

// workDir creates a temp directory with symlinks resolved, because the
// sandbox matches real paths (/private/var, not /var).
func workDir(prefix string) (string, error) {
	dir, err := os.MkdirTemp("", prefix)
	if err != nil {
		return "", fmt.Errorf("create work directory: %w", err)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", dir, err)
	}
	return real, nil
}

func newRunner(ctx context.Context, opts Options, con *console) (*Runner, error) {
	r := &Runner{opts: opts, s: opts.Suite, kind: opts.Sandbox, log: opts.Log, con: con}
	if r.log == nil {
		r.log = io.Discard
	}
	var err error
	if r.tmp, err = workDir("myoo-eval-"); err != nil {
		return nil, err
	}
	con.setPhase("checking that the sandbox holds")
	if err := r.checkSandbox(ctx); err != nil {
		return nil, err
	}
	con.setPhase("staging the arms")
	if err := r.stageArms(ctx); err != nil {
		return nil, err
	}
	con.setPhase("finding the harnesses and their credentials")
	if err := r.setupHarnesses(ctx); err != nil {
		return nil, err
	}
	r.collectSecrets()
	con.setPhase("finding the judge harness")
	if err := r.setupJudge(ctx); err != nil {
		return nil, err
	}
	return r, nil
}

// close removes the invocation's work directory.
func (r *Runner) close() error {
	if r.opts.Keep {
		return nil
	}
	if err := os.RemoveAll(r.tmp); err != nil {
		return fmt.Errorf("remove %s: %w", r.tmp, err)
	}
	return nil
}

// checkSandbox refuses to run when the sandbox lets a probe escape.
func (r *Runner) checkSandbox(ctx context.Context) error {
	if r.kind == sandbox.None {
		fmt.Fprintln(r.log, "warning: running without a sandbox, the agent can read and change your files and reach any host")
		return nil
	}
	if err := sandbox.Available(ctx, r.kind); err != nil {
		return fmt.Errorf("sandbox %s is not usable: %w", r.kind, err)
	}
	b, err := openBox(boxConfig{Kind: r.kind, Parent: r.tmp, Prefix: "selftest-", Self: r.opts.Self})
	if err != nil {
		return err
	}
	probes, err := sandbox.SelfTest(ctx, r.kind, b.policy, b.env.list())
	if rmErr := b.discard(nil); rmErr != nil {
		fmt.Fprintf(r.log, "warning: %v\n", rmErr)
	}
	if err != nil {
		return fmt.Errorf("sandbox self test: %w", err)
	}
	var escaped []string
	for _, p := range probes {
		if p.Escaped {
			escaped = append(escaped, p.Name+": "+p.Detail)
		}
	}
	if len(escaped) > 0 {
		return fmt.Errorf("sandbox %s failed its self test, refusing to run agents: %s", r.kind, strings.Join(escaped, "; "))
	}
	return nil
}

func (r *Runner) stageArms(ctx context.Context) error {
	full, err := skillset.Discover(r.s.Dir, r.s.Install)
	if err != nil {
		return fmt.Errorf("read install section of %s: %w", r.s.File, err)
	}
	r.names = harness.SkillNames{}
	for _, sk := range full.Skills {
		r.names[sk.Name] = sk.Name
		r.names[sk.DirName] = sk.Name
	}
	exclude := slices.Concat(skillset.DefaultExclude, r.s.Install.Exclude)
	r.arms = map[string]*arm{}
	for i, name := range r.opts.Arms {
		dir := filepath.Join(r.tmp, "arms", fmt.Sprintf("%d", i))
		a, err := stageArm(ctx, r.s, full, name, dir, exclude)
		if err != nil {
			return err
		}
		r.arms[name] = a
	}
	return nil
}

func stageArm(ctx context.Context, s *suite.Suite, full *skillset.Set, name, dir string, exclude []string) (*arm, error) {
	a := &arm{Name: name, Dir: dir}
	kind, arg, _ := strings.Cut(name, ":")
	src := full
	var drop []string
	switch kind {
	case "none":
		return a, nil
	case "with", "available":
	case "preloaded":
		a.Preload = true
	case "without":
		if _, ok := full.Find(arg); !ok {
			return nil, fmt.Errorf("arm %s: no skill named %q in the install section", name, arg)
		}
		drop = []string{arg}
	case "only":
		if _, ok := full.Find(arg); !ok {
			return nil, fmt.Errorf("arm %s: no skill named %q in the install section", name, arg)
		}
		for _, sk := range full.Skills {
			if sk.Name != arg && sk.DirName != arg {
				drop = append(drop, sk.Name)
			}
		}
	case "ref":
		if arg == "" {
			return nil, fmt.Errorf("arm %s needs a git ref, such as ref:main", name)
		}
		set, err := skillset.FromGit(ctx, s.Dir, s.Install, arg, filepath.Join(dir, "export"))
		if err != nil {
			return nil, err
		}
		src = set
	default:
		return nil, fmt.Errorf("unknown arm %q, use with, none, preloaded, without:<skill>, only:<skill> or ref:<git-ref>", name)
	}
	staged, err := src.Stage(filepath.Join(dir, "staged"), drop, exclude)
	if err != nil {
		return nil, fmt.Errorf("stage arm %s: %w", name, err)
	}
	a.Set = staged
	return a, nil
}

func (r *Runner) setupHarnesses(ctx context.Context) error {
	r.harn = map[string]*harnessInfo{}
	for _, name := range r.opts.Harnesses {
		model := r.s.Models[name]
		if m, ok := r.opts.Models[name]; ok {
			model = m
		}
		info, err := r.openHarness(ctx, name, model)
		if err != nil {
			return err
		}
		r.harn[name] = info
	}
	return nil
}

// collectSecrets lists values to scrub from stored transcripts.
func (r *Runner) collectSecrets() {
	add := func(v string) {
		if len(v) >= 8 && !slices.Contains(r.secrets, v) {
			r.secrets = append(r.secrets, v)
		}
	}
	for _, info := range r.harn {
		for _, v := range info.creds {
			add(v)
		}
	}
	for _, name := range r.s.PassEnv {
		add(os.Getenv(name))
	}
}

// passEnv returns the host variables the suite passes into the sandbox.
func (r *Runner) passEnv() map[string]string {
	out := map[string]string{}
	for _, name := range r.s.PassEnv {
		if v, ok := os.LookupEnv(name); ok {
			out[name] = v
		}
	}
	return out
}

// denyExec lists host binaries that stubs replace, so the agent cannot
// reach the real ones by absolute path.
func denyExec(names []string, pathDirs []string) []string {
	var out []string
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil {
			out = append(out, p)
			if real, err := filepath.EvalSymlinks(p); err == nil && real != p {
				out = append(out, real)
			}
		}
		for _, d := range pathDirs {
			p := filepath.Join(d, name)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				out = append(out, p)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// proxySecret returns the password of a proxy URL so transcripts that
// print the environment do not keep it.
func proxySecret(proxyURL string) string {
	u, err := url.Parse(proxyURL)
	if err != nil || u.User == nil {
		return ""
	}
	pw, _ := u.User.Password()
	return pw
}
