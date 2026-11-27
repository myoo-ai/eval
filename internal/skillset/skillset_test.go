package skillset

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/myoo-ai/eval/internal/suite"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func skillMD(name, desc string) string {
	return "---\nname: " + name + "\ndescription: " + desc + "\n---\nBody.\n"
}

func pluginTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		".claude-plugin/plugin.json":         `{"name":"demo","version":"1.0.0"}`,
		"skills/greet/SKILL.md":              skillMD("greet", "Greets people like a pirate."),
		"skills/greet/evals/case.yaml":       "prompt: leak\n",
		"skills/greet/references/phrases.md": "Ahoy\n",
		"skills/farewell/SKILL.md":           skillMD("farewell", "Says goodbye like a pirate."),
		"agents/reviewer.md":                 "---\nname: reviewer\n---\n",
		"README.md":                          "not installed\n",
	})
	return root
}

func TestStagePlugin(t *testing.T) {
	root := pluginTree(t)
	set, err := Discover(root, suite.Install{Plugin: "."})
	if err != nil {
		t.Fatal(err)
	}
	if got := set.Names(); !slices.Equal(got, []string{"farewell", "greet"}) {
		t.Fatalf("Names = %v", got)
	}
	if set.PluginName != "demo" {
		t.Errorf("PluginName = %q, want demo", set.PluginName)
	}
	staged, err := set.Stage(filepath.Join(t.TempDir(), "with"), nil, DefaultExclude)
	if err != nil {
		t.Fatal(err)
	}
	dir := staged.Plugin
	for rel, want := range map[string]bool{
		"skills/greet/SKILL.md":              true,
		"skills/greet/references/phrases.md": true,
		"skills/greet/evals/case.yaml":       false,
		"agents/reviewer.md":                 true,
		"README.md":                          false,
	} {
		_, err := os.Stat(filepath.Join(dir, rel))
		if got := err == nil; got != want {
			t.Errorf("%s staged = %v, want %v", rel, got, want)
		}
	}

	without, err := set.Stage(filepath.Join(t.TempDir(), "without"), []string{"greet"}, DefaultExclude)
	if err != nil {
		t.Fatal(err)
	}
	if got := without.Names(); !slices.Equal(got, []string{"farewell"}) {
		t.Errorf("Names after drop = %v, want [farewell]", got)
	}
	if without.Hash == staged.Hash {
		t.Error("dropping a skill kept the content hash")
	}
	again, err := set.Stage(filepath.Join(t.TempDir(), "again"), nil, DefaultExclude)
	if err != nil {
		t.Fatal(err)
	}
	if again.Hash != staged.Hash {
		t.Errorf("equal contents hash %s and %s", again.Hash, staged.Hash)
	}
}

func TestFromGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := pluginTree(t)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-qm", "one")
	writeFiles(t, root, map[string]string{"skills/greet/SKILL.md": skillMD("greet", "Greets people politely.")})

	old, err := FromGit(t.Context(), root, suite.Install{Plugin: "."}, "HEAD", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sk, ok := old.Find("greet")
	if !ok {
		t.Fatal("greet missing from HEAD export")
	}
	if sk.Description != "Greets people like a pirate." {
		t.Errorf("HEAD description = %q, want the committed one", sk.Description)
	}
}

func TestLint(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"skills/good/SKILL.md":     skillMD("good", "Checks things. Use when the user asks for a check."),
		"skills/mismatch/SKILL.md": skillMD("other-name", "Does stuff."),
		"skills/broken/SKILL.md":   "---\nname: [broken\n---\n",
	})
	set, err := Discover(root, suite.Install{Skills: []string{"skills/good", "skills/mismatch", "skills/broken"}})
	if err != nil {
		t.Fatal(err)
	}
	bySkill := map[string]int{}
	for _, f := range set.Lint() {
		if f.Severity == "error" {
			bySkill[f.Skill]++
		}
	}
	if bySkill["good"] != 0 {
		t.Error("good skill has lint errors")
	}
	if bySkill["other-name"] == 0 && bySkill["mismatch"] == 0 {
		t.Error("name that differs from its directory passed lint")
	}
	if bySkill["broken"] == 0 {
		t.Errorf("unparsable frontmatter passed lint, findings %v", set.Lint())
	}
}
