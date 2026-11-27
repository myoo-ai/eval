package run

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/myoo-ai/eval/internal/result"
)

// ResultsVersion is the results.json format version. Version 2 added
// tries, the original and modified workspaces and multi-skill expects.
const ResultsVersion = 2

// File names inside a results directory.
const (
	ResultsFile = "results.json"
	ReportFile  = "report.md"
	runFile     = "run.json"
	latestLink  = "latest"
)

// ResultsRoot is where a suite's result directories go by default.
func ResultsRoot(suiteDir string) string {
	return filepath.Join(suiteDir, "results")
}

// NewResultsDir creates a timestamped directory under root.
func NewResultsDir(root string) (string, error) {
	name := time.Now().Format("20060102-150405")
	dir := filepath.Join(root, name)
	for i := 2; ; i++ {
		if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
			break
		}
		dir = filepath.Join(root, fmt.Sprintf("%s-%d", name, i))
	}
	if err := os.MkdirAll(filepath.Join(dir, "runs"), 0o755); err != nil {
		return "", fmt.Errorf("create results directory: %w", err)
	}
	return dir, nil
}

// Latest resolves the most recent results directory under root.
func Latest(root string) (string, error) {
	link := filepath.Join(root, latestLink)
	if target, err := os.Readlink(link); err == nil {
		if !filepath.IsAbs(target) {
			target = filepath.Join(root, target)
		}
		return target, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", fmt.Errorf("no results under %s: %w", root, err)
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	if len(dirs) == 0 {
		return "", fmt.Errorf("no results under %s yet, run `myoo-eval run` first", root)
	}
	slices.Sort(dirs)
	return filepath.Join(root, dirs[len(dirs)-1]), nil
}

func markLatest(dir string) error {
	root := filepath.Dir(dir)
	link := filepath.Join(root, latestLink)
	if err := os.Remove(link); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("replace %s: %w", link, err)
	}
	if err := os.Symlink(filepath.Base(dir), link); err != nil {
		return fmt.Errorf("link %s: %w", link, err)
	}
	return nil
}

// saveRun writes one run's artifacts and its run.json.
func (r *Runner) saveRun(run *result.Run, art *runArtifacts) error {
	files := map[string]string{
		"stdout.jsonl": r.redact(art.stdout.String()),
		"stderr.txt":   r.redact(clipText(art.stderr.String(), 1<<20)),
		DiffFile:       r.redact(art.diff),
	}
	for name, text := range files {
		if text == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(art.dir, name), []byte(text), 0o644); err != nil {
			return fmt.Errorf("write %s: %w", name, err)
		}
	}
	values := map[string]any{runFile: run}
	if art.trace != nil {
		values["trace.json"] = art.trace
		values["changes.json"] = art.changes
	}
	if len(art.commands) > 0 {
		values["commands.json"] = art.commands
	}
	if len(art.network) > 0 {
		values["network.json"] = art.network
	}
	for name, v := range values {
		if err := r.writeJSON(filepath.Join(art.dir, name), v); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runner) writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	text := r.redact(string(data))
	if err := os.WriteFile(path, []byte(text+"\n"), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// Load reads a results directory. When results.json is missing, as after
// an interrupted run, it rebuilds the run list from the run.json files.
func Load(dir string) (*result.Results, error) {
	data, err := os.ReadFile(filepath.Join(dir, ResultsFile))
	if err == nil {
		var res result.Results
		if err := json.Unmarshal(data, &res); err != nil {
			return nil, fmt.Errorf("parse %s: %w", filepath.Join(dir, ResultsFile), err)
		}
		if res.Version != ResultsVersion {
			return nil, fmt.Errorf("%s has format %d and this myoo-eval reads format %d, run the suite again", dir, res.Version, ResultsVersion)
		}
		return &res, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read results: %w", err)
	}
	runs, err := loadRuns(dir)
	if err != nil {
		return nil, err
	}
	return &result.Results{Version: ResultsVersion, Runs: runs, Partial: "results.json missing, rebuilt from run files"}, nil
}

func loadRuns(dir string) ([]result.Run, error) {
	var runs []result.Run
	err := filepath.WalkDir(filepath.Join(dir, "runs"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return filepath.SkipAll
			}
			return err
		}
		if d.IsDir() && (d.Name() == OriginalDir || d.Name() == ModifiedDir) {
			return filepath.SkipDir
		}
		if d.IsDir() || d.Name() != runFile {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		var run result.Run
		if err := json.Unmarshal(data, &run); err != nil {
			return fmt.Errorf("parse %s: %w", p, err)
		}
		runs = append(runs, run)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read runs in %s: %w", dir, err)
	}
	slices.SortFunc(runs, func(a, b result.Run) int { return strings.Compare(a.ID, b.ID) })
	return runs, nil
}

// RunDir is where the artifacts of a run live.
func RunDir(resultsDir string, run result.Run) string {
	return filepath.Join(resultsDir, filepath.FromSlash(run.Dir))
}

// Directories and files of a run's artifacts. Run graders see the two
// workspaces under the same names, beside the case's eval directory.
const (
	OriginalDir = "original"
	ModifiedDir = "modified"
	DiffFile    = "diff.patch"
)
