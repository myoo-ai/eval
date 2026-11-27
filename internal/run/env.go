package run

import (
	"fmt"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/myoo-ai/eval/internal/suite"
)

// relayPort is the in-namespace proxy port the Linux relay listens on.
const relayPort = 3128

// systemPath lists the directories every sandboxed PATH ends with. Dirs
// that do not exist on the host are dropped.
var systemPath = []string{"/opt/homebrew/bin", "/opt/homebrew/sbin", "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin"}

// MissingTools lists the commands a case requires that are on neither
// the suite's sandbox path nor the system path of the sandbox.
func MissingTools(s *suite.Suite, c *suite.Case) []string {
	dirs := append(slices.Clone(s.Sandbox.Path), systemPath...)
	var out []string
	for _, name := range c.Requires {
		found := slices.ContainsFunc(dirs, func(d string) bool {
			st, err := os.Stat(filepath.Join(d, name))
			return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
		})
		if !found {
			out = append(out, name)
		}
	}
	return out
}

// layout is the directory tree of one sandboxed launch.
type layout struct {
	Root string
	Home string
	Work string
	Tmp  string
	Bin  string
}

func newLayout(parent, prefix string) (*layout, error) {
	dir, err := os.MkdirTemp(parent, prefix)
	if err != nil {
		return nil, fmt.Errorf("create run directory: %w", err)
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", dir, err)
	}
	l := &layout{Root: root, Home: filepath.Join(root, "home"), Work: filepath.Join(root, "work"), Tmp: filepath.Join(root, "tmp"), Bin: filepath.Join(root, "bin")}
	for _, d := range []string{l.Home, l.Work, l.Tmp, l.Bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, fmt.Errorf("create %s: %w", d, err)
		}
	}
	return l, nil
}

// envSpec collects the variables of a sandboxed process.
type envSpec struct {
	layout   *layout
	path     []string
	proxyURL string
	vars     map[string]string
}

// baseEnv builds the environment from scratch. Nothing of the host
// environment passes unless a later layer adds it by name.
func baseEnv(l *layout, extraPath []string, proxyURL string) *envSpec {
	e := &envSpec{layout: l, proxyURL: proxyURL, vars: map[string]string{}}
	e.path = append([]string{l.Bin}, extraPath...)
	for _, d := range systemPath {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			e.path = append(e.path, d)
		}
	}
	name := "agent"
	if u, err := user.Current(); err == nil && u.Username != "" {
		name = u.Username
	}
	shell := "/bin/sh"
	if _, err := os.Stat("/bin/bash"); err == nil {
		shell = "/bin/bash"
	}
	lang := "C.UTF-8"
	if runtime.GOOS == "darwin" {
		lang = "en_US.UTF-8"
	}
	set := map[string]string{
		"HOME":                l.Home,
		"TMPDIR":              l.Tmp,
		"USER":                name,
		"LOGNAME":             name,
		"SHELL":               shell,
		"LANG":                lang,
		"TERM":                "dumb",
		"NO_COLOR":            "1",
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_CONFIG_GLOBAL":   filepath.Join(l.Home, ".gitconfig"),
		"GIT_TERMINAL_PROMPT": "0",
	}
	if proxyURL != "" {
		// Omp and pi send model requests through PI_PROXY and do not read
		// HTTPS_PROXY for them.
		for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy", "PI_PROXY"} {
			set[k] = proxyURL
		}
		set["NO_PROXY"] = "localhost,127.0.0.1,::1"
		set["no_proxy"] = set["NO_PROXY"]
		set["NODE_USE_ENV_PROXY"] = "1"
	}
	for k, v := range set {
		e.vars[k] = v
	}
	return e
}

func (e *envSpec) add(vars map[string]string) {
	for k, v := range vars {
		e.vars[k] = v
	}
}

// list renders KEY=VALUE pairs in a stable order.
func (e *envSpec) list() []string {
	vars := map[string]string{}
	for k, v := range e.vars {
		vars[k] = v
	}
	vars["PATH"] = strings.Join(e.path, string(os.PathListSeparator))
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+vars[k])
	}
	return out
}

// relayURL points the proxy URL at the relay inside a Linux network
// namespace, keeping the credentials.
func relayURL(proxyURL string) (string, error) {
	u, err := url.Parse(proxyURL)
	if err != nil {
		return "", fmt.Errorf("parse proxy URL: %w", err)
	}
	u.Host = "localhost:" + strconv.Itoa(relayPort)
	return u.String(), nil
}

// writeGitConfig gives git an identity, so cases can commit without
// reading the host's configuration.
func writeGitConfig(home string) error {
	cfg := "[user]\n\tname = Eval Agent\n\temail = agent@example.invalid\n[init]\n\tdefaultBranch = main\n[advice]\n\tdetachedHead = false\n"
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(cfg), 0o644); err != nil {
		return fmt.Errorf("write git config: %w", err)
	}
	return nil
}
