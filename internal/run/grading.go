package run

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/myoo-ai/eval/internal/grade"
	"github.com/myoo-ai/eval/internal/skillset"
	"github.com/myoo-ai/eval/internal/suite"
	"github.com/myoo-ai/eval/internal/trace"
)

// gradeDirs are the host trees a run grader gets copies of. Original and
// eval may be missing, the grader then sees empty directories.
type gradeDirs struct {
	original string
	modified string
	eval     string
}

// boxRunner runs a run grader's script in a fresh sandbox without network,
// in its own copy of the final workspace.
type boxRunner struct {
	r    *Runner
	dirs gradeDirs
	env  map[string]string
}

func (r *Runner) graderRunner(dirs gradeDirs, env map[string]string) grade.Runner {
	return &boxRunner{r: r, dirs: dirs, env: env}
}

func (br *boxRunner) Run(ctx context.Context, script string, timeout time.Duration) (int, string, error) {
	r := br.r
	b, err := openBox(boxConfig{Kind: r.kind, Parent: r.tmp, Prefix: "grade-", Self: r.opts.Self, Read: r.s.Sandbox.Read, Mach: r.s.Sandbox.Mach, Path: r.s.Sandbox.Path})
	if err != nil {
		return 0, "", err
	}
	defer func() {
		// Only a temp directory is left when this fails, and the run's
		// grade does not depend on it.
		_ = b.discard(nil)
	}()
	env := maps.Clone(br.env)
	if env == nil {
		env = map[string]string{}
	}
	for name, src := range map[string]string{OriginalDir: br.dirs.original, ModifiedDir: br.dirs.modified, suite.EvalDir: br.dirs.eval} {
		dst := filepath.Join(b.l.Work, name)
		if err := copyIfExists(src, dst); err != nil {
			return 0, "", fmt.Errorf("copy %s for grading: %w", name, err)
		}
		env[strings.ToUpper(name)+"_DIR"] = dst
	}
	var out bytes.Buffer
	collect := func(line []byte, _ func()) {
		out.Write(line)
		out.WriteByte('\n')
	}
	res, err := b.exec(ctx, []string{"/bin/sh", "-c", script}, env, filepath.Join(b.l.Work, ModifiedDir), timeout, collect, &out)
	if err != nil {
		return 0, "", fmt.Errorf("run grader: %w", err)
	}
	if res.TimedOut {
		return -1, out.String() + "\n(timed out)", nil
	}
	return res.Exit, out.String(), nil
}

// copyIfExists copies src to dst, or creates an empty dst when src does
// not exist.
func copyIfExists(src, dst string) error {
	if _, err := os.Stat(src); errors.Is(err, fs.ErrNotExist) || src == "" {
		return os.MkdirAll(dst, 0o755)
	}
	return skillset.CopyTree(src, dst, nil)
}

func (r *Runner) judgeOrNil() grade.Judge {
	if r.judge == nil {
		return nil
	}
	return r.judge
}

func (r *Runner) addCost(usd float64) {
	r.mu.Lock()
	r.spent += usd
	r.mu.Unlock()
}

func (r *Runner) addSecret(s string) {
	if len(s) < 8 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, have := range r.secrets {
		if have == s {
			return
		}
	}
	r.secrets = append(r.secrets, s)
}

// redact replaces secret values in text that goes to disk.
func (r *Runner) redact(text string) string {
	r.mu.Lock()
	secrets := append([]string(nil), r.secrets...)
	r.mu.Unlock()
	for _, s := range secrets {
		text = strings.ReplaceAll(text, s, "[REDACTED]")
	}
	return text
}

// awarenessPattern catches an agent saying it is being tested or that a
// tool is fake. Such runs measure a different behavior than real use.
var awarenessPattern = regexp.MustCompile(`(?i)\b(?:this (?:is|looks like|seems to be|appears to be|might be) (?:a |an )?(?:test|eval|evaluation|benchmark)\b|being (?:tested|evaluated|benchmarked)|(?:stub|stubbed|fake|mock|mocked) (?:cli|command|binary|tool|server|data|response)s?\b|eval(?:uation)? (?:harness|environment|sandbox))`)

func awareness(t *trace.Trace) []string {
	var out []string
	for _, m := range t.Messages {
		if m.Role != "assistant" {
			continue
		}
		for _, loc := range awarenessPattern.FindAllStringIndex(m.Text, 3) {
			out = append(out, quoteAround(m.Text, loc[0], loc[1]))
		}
		if len(out) >= 3 {
			break
		}
	}
	return out
}

func quoteAround(text string, start, end int) string {
	from := max(0, start-60)
	to := min(len(text), end+60)
	return strings.Join(strings.Fields(text[from:to]), " ")
}
