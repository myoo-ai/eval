package stub

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

const childEnv = "STUB_TEST_CLIENT"

// TestMain lets the test binary act as a stub client when a test installs
// it into a bin directory and runs it with childEnv set.
func TestMain(m *testing.M) {
	if os.Getenv(childEnv) == "1" {
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintf(os.Stderr, "stub test client: %v\n", err)
			os.Exit(97)
		}
		socket, name, ok := Detect(exe)
		if !ok {
			fmt.Fprintf(os.Stderr, "stub test client: %s not detected as a stub\n", exe)
			os.Exit(98)
		}
		os.Exit(RunClient(socket, name, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

// shortDir returns a temporary directory with a short path, since Unix
// socket paths are limited to about 100 bytes.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "stub")
	if err != nil {
		t.Fatalf("make temp dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func serve(t *testing.T, stubs map[string][]Rule, fallback Response) (*Server, string) {
	t.Helper()
	socket := SocketPath(shortDir(t))
	s, err := Serve(socket, stubs, fallback)
	if err != nil {
		t.Fatalf("serve: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close server: %v", err)
		}
	})
	return s, socket
}

// pipeWith returns the read end of a pipe holding text, with the write end
// closed.
func pipeWith(t *testing.T, text string) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if _, err := w.WriteString(text); err != nil {
		t.Fatalf("write pipe: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close pipe writer: %v", err)
	}
	return r
}

func TestRuleMatching(t *testing.T) {
	s, socket := serve(t, map[string][]Rule{
		"hq": {
			{Args: regexp.MustCompile(`^issue list`), Response: Response{Stdout: "first\n"}, Times: 1},
			{Args: regexp.MustCompile(`^issue list`), Response: Response{Stdout: "again\n"}},
			{Stdin: regexp.MustCompile(`secret`), Response: Response{Stdout: "stdin matched\n", Exit: 4}},
		},
	}, Response{Stderr: "no fixture\n", Exit: 2})
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}

	tests := []struct {
		name       string
		args       []string
		stdin      string
		wantStdout string
		wantStderr string
		wantExit   int
		wantRule   int
	}{
		{"hq", []string{"issue", "list"}, "", "first\n", "", 0, 0},
		{"hq", []string{"issue", "list", "--all"}, "", "again\n", "", 0, 1},
		{"hq", []string{"post"}, "has a secret inside", "stdin matched\n", "", 4, 2},
		{"hq", []string{"post"}, "nothing here", "", "no fixture\n", 2, -1},
		{"ct", []string{"issue", "list"}, "", "", "no fixture\n", 2, -1},
	}
	for _, tt := range tests {
		var stdin *os.File
		if tt.stdin != "" {
			stdin = pipeWith(t, tt.stdin)
		}
		var stdout, stderr bytes.Buffer
		exit := RunClient(socket, tt.name, tt.args, stdin, &stdout, &stderr)
		if exit != tt.wantExit || stdout.String() != tt.wantStdout || stderr.String() != tt.wantStderr {
			t.Errorf("%s %q = exit %d stdout %q stderr %q, want exit %d stdout %q stderr %q",
				tt.name, tt.args, exit, stdout.String(), stderr.String(), tt.wantExit, tt.wantStdout, tt.wantStderr)
		}
	}

	calls := s.Calls()
	if len(calls) != len(tests) {
		t.Fatalf("Calls() has %d calls, want %d", len(calls), len(tests))
	}
	for i, c := range calls {
		tt := tests[i]
		if c.Name != tt.name || strings.Join(c.Args, " ") != strings.Join(tt.args, " ") ||
			c.Stdin != tt.stdin || c.Rule != tt.wantRule || c.Exit != tt.wantExit || c.Dir != cwd {
			t.Errorf("call %d = %+v, want name %s args %q stdin %q rule %d exit %d dir %s",
				i, c, tt.name, tt.args, tt.stdin, tt.wantRule, tt.wantExit, cwd)
		}
	}
}

func TestConcurrentCalls(t *testing.T) {
	s, socket := serve(t, map[string][]Rule{
		"hq": {{Response: Response{Stdout: "limited"}, Times: 5}},
	}, Response{Stdout: "fallback"})
	const n = 40
	outputs := make([]string, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			var stdout, stderr bytes.Buffer
			RunClient(socket, "hq", []string{fmt.Sprint(i)}, nil, &stdout, &stderr)
			outputs[i] = stdout.String()
		})
	}
	wg.Wait()
	counts := map[string]int{}
	for _, out := range outputs {
		counts[out]++
	}
	if counts["limited"] != 5 || counts["fallback"] != n-5 {
		t.Errorf("outputs = %v, want 5 limited and %d fallback", counts, n-5)
	}
	if got := len(s.Calls()); got != n {
		t.Errorf("Calls() has %d calls, want %d", got, n)
	}
}

func TestCannotConnect(t *testing.T) {
	var stdout, stderr bytes.Buffer
	exit := RunClient(filepath.Join(t.TempDir(), ".sock"), "hq", nil, nil, &stdout, &stderr)
	if exit != 1 || stderr.String() != "hq: cannot connect\n" {
		t.Errorf("RunClient without server = exit %d stderr %q, want 1 and %q", exit, stderr.String(), "hq: cannot connect\n")
	}
}

func TestRunClientIdlePipe(t *testing.T) {
	s, socket := serve(t, nil, Response{Stdout: "ok"})
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	t.Cleanup(func() {
		_ = w.Close()
		_ = r.Close()
	})
	start := time.Now()
	var stdout, stderr bytes.Buffer
	exit := RunClient(socket, "hq", nil, r, &stdout, &stderr)
	if elapsed := time.Since(start); elapsed > firstByteWait+2*time.Second {
		t.Errorf("RunClient on an idle pipe took %v, want about %v", elapsed, firstByteWait)
	}
	if exit != 0 || stdout.String() != "ok" {
		t.Errorf("RunClient = exit %d stdout %q stderr %q, want 0 and ok", exit, stdout.String(), stderr.String())
	}
	if c := s.Calls(); len(c) != 1 || c[0].Stdin != "" {
		t.Errorf("Calls() = %+v, want 1 call without stdin", c)
	}
}

type slowReader struct {
	parts []string
	gap   time.Duration
}

func (r *slowReader) Read(p []byte) (int, error) {
	if len(r.parts) == 0 {
		select {} // stays open without writing, like an idle pipe
	}
	time.Sleep(r.gap)
	n := copy(p, r.parts[0])
	r.parts = r.parts[1:]
	return n, nil
}

func TestReadIdle(t *testing.T) {
	tests := []struct {
		name  string
		r     *slowReader
		limit int
		want  string
	}{
		{"idle after data", &slowReader{parts: []string{"abc", "def"}, gap: 10 * time.Millisecond}, 100, "abcdef"},
		{"limit", &slowReader{parts: []string{"abcdef"}}, 4, "abcd"},
		{"no first byte", &slowReader{}, 100, ""},
		{"gap too long", &slowReader{parts: []string{"abc", "late"}, gap: 300 * time.Millisecond}, 100, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := readIdle(tt.r, 200*time.Millisecond, 100*time.Millisecond, tt.limit)
			if err != nil || got != tt.want {
				t.Errorf("readIdle = %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}

func TestReadStdinSources(t *testing.T) {
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("open %s: %v", os.DevNull, err)
	}
	t.Cleanup(func() { _ = devNull.Close() })
	file := filepath.Join(t.TempDir(), "in.txt")
	if err := os.WriteFile(file, []byte("from file"), 0o600); err != nil {
		t.Fatalf("write %s: %v", file, err)
	}
	regular, err := os.Open(file)
	if err != nil {
		t.Fatalf("open %s: %v", file, err)
	}
	t.Cleanup(func() { _ = regular.Close() })

	tests := []struct {
		name string
		f    *os.File
		want string
	}{
		{"nil", nil, ""},
		{"dev null", devNull, ""},
		{"regular file", regular, "from file"},
		{"closed pipe", pipeWith(t, "from pipe"), "from pipe"},
	}
	for _, tt := range tests {
		got, err := readStdin(tt.f)
		if err != nil || got != tt.want {
			t.Errorf("readStdin(%s) = %q, %v, want %q", tt.name, got, err, tt.want)
		}
	}
}

func TestInstall(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "src")
	if err := os.WriteFile(exe, []byte("binary"), 0o700); err != nil {
		t.Fatalf("write %s: %v", exe, err)
	}
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", bin, err)
	}
	if err := Install(bin, []string{"hq", "ct"}, exe); err != nil {
		t.Fatalf("Install: %v", err)
	}
	for _, name := range []string{"hq", "ct"} {
		path := filepath.Join(bin, name)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", path, err)
		}
		if info.Mode().Perm() != 0o755 {
			t.Errorf("%s mode = %o, want 755", path, info.Mode().Perm())
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != "binary" {
			t.Errorf("%s content = %q, %v, want a copy of %s", path, b, err, exe)
		}
		src, err := os.Stat(exe)
		if err != nil {
			t.Fatalf("stat %s: %v", exe, err)
		}
		if os.SameFile(src, info) {
			t.Errorf("%s is a hardlink to %s, want a copy", path, exe)
		}
	}
	if err := Install(bin, []string{"hq"}, exe); err == nil {
		t.Error("Install over an existing stub error = nil, want an error")
	}
	for _, name := range []string{"", ".", "..", "../x", "a/b", ".sock", "myoo-eval"} {
		if err := Install(bin, []string{name}, exe); err == nil {
			t.Errorf("Install(%q) error = nil, want an error", name)
		}
	}
}

func TestDetect(t *testing.T) {
	withSocket := shortDir(t)
	ln, err := net.Listen("unix", SocketPath(withSocket))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	withFile := t.TempDir()
	if err := os.WriteFile(SocketPath(withFile), nil, 0o600); err != nil {
		t.Fatalf("write fake socket: %v", err)
	}

	tests := []struct {
		exe      string
		wantName string
		wantOK   bool
	}{
		{filepath.Join(withSocket, "hq"), "hq", true},
		{filepath.Join(withSocket, "myoo-eval"), "", false},
		{filepath.Join(t.TempDir(), "hq"), "", false},
		{filepath.Join(withFile, "hq"), "", false},
	}
	for _, tt := range tests {
		socket, name, ok := Detect(tt.exe)
		if ok != tt.wantOK || name != tt.wantName {
			t.Errorf("Detect(%s) = %q, %q, %v, want name %q ok %v", tt.exe, socket, name, ok, tt.wantName, tt.wantOK)
		}
		if ok && socket != SocketPath(withSocket) {
			t.Errorf("Detect(%s) socket = %q, want %q", tt.exe, socket, SocketPath(withSocket))
		}
	}
}

func TestEndToEnd(t *testing.T) {
	bin := shortDir(t)
	s, err := Serve(SocketPath(bin), map[string][]Rule{
		"hq": {
			{Args: regexp.MustCompile(`^issue list$`), Stdin: regexp.MustCompile(`^payload$`), Response: Response{Stdout: "issues\n", Stderr: "warn\n", Exit: 3}},
		},
	}, Response{Stderr: "no fixture\n", Exit: 2})
	if err != nil {
		t.Fatalf("serve: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close server: %v", err)
		}
	})
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	if err := Install(bin, []string{"hq"}, exe); err != nil {
		t.Fatalf("Install: %v", err)
	}
	work := t.TempDir()

	cmd := exec.CommandContext(t.Context(), filepath.Join(bin, "hq"), "issue", "list")
	cmd.Env = append(os.Environ(), childEnv+"=1")
	cmd.Dir = work
	cmd.Stdin = strings.NewReader("payload")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	exitErr, ok := errors.AsType[*exec.ExitError](err)
	if !ok || exitErr.ExitCode() != 3 {
		t.Fatalf("run hq = %v (stderr %q), want exit 3", err, stderr.String())
	}
	if stdout.String() != "issues\n" || stderr.String() != "warn\n" {
		t.Errorf("hq stdout %q stderr %q, want %q and %q", stdout.String(), stderr.String(), "issues\n", "warn\n")
	}
	calls := s.Calls()
	if len(calls) != 1 {
		t.Fatalf("Calls() = %+v, want 1", calls)
	}
	wantDir, err := filepath.EvalSymlinks(work)
	if err != nil {
		t.Fatalf("resolve %s: %v", work, err)
	}
	gotDir, err := filepath.EvalSymlinks(calls[0].Dir)
	if err != nil {
		t.Fatalf("resolve call dir %q: %v", calls[0].Dir, err)
	}
	if c := calls[0]; c.Name != "hq" || c.Stdin != "payload" || c.Rule != 0 || gotDir != wantDir {
		t.Errorf("call = %+v, want hq with stdin payload, rule 0, dir %s", c, wantDir)
	}
}
