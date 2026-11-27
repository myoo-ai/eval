package stub

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"
)

const (
	dialTimeout   = 5 * time.Second
	firstByteWait = 2 * time.Second
	stdinIdleWait = 2 * time.Second
)

// Detect reports whether exe, the path of the running executable, is a
// stub client. It is when exe is not named myoo-eval and its directory holds
// the stub server socket. name is the stubbed command name.
func Detect(exe string) (socket, name string, ok bool) {
	name = filepath.Base(exe)
	if name == mainName {
		return "", "", false
	}
	socket = SocketPath(filepath.Dir(exe))
	info, err := os.Stat(socket)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		return "", "", false
	}
	return socket, name, true
}

// RunClient forwards one invocation of the stubbed command name to the stub
// server at socket, writes the answer to stdout and stderr and returns the
// exit code. stdin may be nil. It prints "<name>: cannot connect" and
// returns 1 when the server is unreachable.
func RunClient(socket, name string, args []string, stdin *os.File, stdout, stderr io.Writer) int {
	conn, err := net.DialTimeout("unix", socket, dialTimeout)
	if err != nil {
		report(stderr, "%s: cannot connect\n", name)
		return 1
	}
	defer closeConn(conn)
	input, err := readStdin(stdin)
	if err != nil {
		report(stderr, "%s: %v\n", name, err)
		return 1
	}
	dir, err := os.Getwd()
	if err != nil {
		dir = "" // the server records the directory only as context for graders
	}
	resp, err := exchange(conn, request{Name: name, Args: args, Stdin: input, Dir: dir})
	if err != nil {
		report(stderr, "%s: %v\n", name, err)
		return 1
	}
	if _, err := io.WriteString(stdout, resp.Stdout); err != nil {
		report(stderr, "%s: write stdout: %v\n", name, err)
		return 1
	}
	if _, err := io.WriteString(stderr, resp.Stderr); err != nil {
		return 1 // stderr itself failed, nowhere left to report
	}
	return resp.Exit
}

func exchange(conn net.Conn, req request) (Response, error) {
	var resp Response
	if err := conn.SetDeadline(time.Now().Add(connTimeout)); err != nil {
		return resp, fmt.Errorf("set stub connection deadline: %w", err)
	}
	if err := json.MarshalWrite(conn, req); err != nil {
		return resp, fmt.Errorf("send stub request: %w", err)
	}
	if uc, ok := conn.(*net.UnixConn); ok {
		if err := uc.CloseWrite(); err != nil {
			return resp, fmt.Errorf("finish stub request: %w", err)
		}
	}
	if err := json.UnmarshalRead(io.LimitReader(conn, maxResponse), &resp); err != nil {
		return resp, fmt.Errorf("read stub response: %w", err)
	}
	return resp, nil
}

func report(w io.Writer, format string, args ...any) {
	// Reporting goes to stderr, a failure there has no other outlet.
	_, _ = fmt.Fprintf(w, format, args...)
}

// readStdin returns at most maxStdin bytes of stdin. Terminals and
// /dev/null give no input. Pipes and sockets are read with timeouts, so a
// caller that leaves stdin open without writing does not hang the client.
func readStdin(f *os.File) (string, error) {
	if f == nil {
		return "", nil
	}
	info, err := f.Stat()
	if err != nil {
		return "", nil // a closed or invalid stdin carries no input
	}
	mode := info.Mode()
	switch {
	case mode.IsRegular():
		b, err := io.ReadAll(io.LimitReader(f, maxStdin))
		if err != nil {
			return "", fmt.Errorf("read stdin file %s: %w", f.Name(), err)
		}
		return string(b), nil
	case mode&(os.ModeNamedPipe|os.ModeSocket) != 0:
		return readIdle(f, firstByteWait, stdinIdleWait, maxStdin)
	default:
		return "", nil
	}
}

type chunk struct {
	b   []byte
	err error
}

// readIdle reads r until EOF, limit bytes, no first byte within first, or
// a gap longer than idle after that. The reader goroutine stays blocked in
// Read when the input goes quiet. The client process exits soon after, so
// that goroutine does not outlive it for long.
func readIdle(r io.Reader, first, idle time.Duration, limit int) (string, error) {
	chunks := make(chan chunk)
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			buf := make([]byte, 32<<10)
			n, err := r.Read(buf)
			select {
			case chunks <- chunk{buf[:n], err}:
			case <-done:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	var out []byte
	timer := time.NewTimer(first)
	defer timer.Stop()
	for {
		select {
		case c := <-chunks:
			out = append(out, c.b...)
			if len(out) >= limit {
				return string(out[:limit]), nil
			}
			if errors.Is(c.err, io.EOF) {
				return string(out), nil
			}
			if c.err != nil {
				return string(out), fmt.Errorf("read stdin: %w", c.err)
			}
			timer.Reset(idle)
		case <-timer.C:
			return string(out), nil
		}
	}
}
