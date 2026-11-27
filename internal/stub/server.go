package stub

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

const connTimeout = 30 * time.Second

// Server answers stub clients on a Unix socket. It never reads files, all
// output comes from the rules it was given.
type Server struct {
	ln       net.Listener
	fallback Response
	stubs    map[string][]Rule

	wg     sync.WaitGroup
	mu     sync.Mutex
	closed bool
	used   map[string][]int
	conns  map[net.Conn]struct{}
	calls  []Call
}

// Serve listens on socket (mode 0600) and answers each call with the first
// matching rule for its command name, or with fallback when none matches.
func Serve(socket string, stubs map[string][]Rule, fallback Response) (*Server, error) {
	ln, err := net.Listen("unix", socket)
	if err != nil {
		return nil, fmt.Errorf("listen on stub socket %s: %w", socket, err)
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		return nil, errors.Join(fmt.Errorf("chmod stub socket %s: %w", socket, err), ln.Close())
	}
	s := &Server{
		ln:       ln,
		fallback: fallback,
		stubs:    make(map[string][]Rule, len(stubs)),
		used:     make(map[string][]int, len(stubs)),
		conns:    map[net.Conn]struct{}{},
	}
	for name, rules := range stubs {
		s.stubs[name] = slices.Clone(rules)
		s.used[name] = make([]int, len(rules))
	}
	s.wg.Go(s.accept)
	return s, nil
}

func (s *Server) accept() {
	for {
		c, err := s.ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			// Accept fails transiently when file descriptors run out, so
			// back off and keep serving.
			time.Sleep(10 * time.Millisecond)
			continue
		}
		if !s.track(c) {
			closeConn(c)
			return
		}
		s.wg.Go(func() {
			defer s.untrack(c)
			s.handle(c)
		})
	}
}

func (s *Server) track(c net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.conns[c] = struct{}{}
	return true
}

func (s *Server) untrack(c net.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.conns, c)
	closeConn(c)
}

func closeConn(c net.Conn) {
	// The exchange is over or abandoned, a close error leaves nothing to do.
	_ = c.Close()
}

func (s *Server) handle(c net.Conn) {
	if err := c.SetDeadline(time.Now().Add(connTimeout)); err != nil {
		return // the connection is already closed, there is no client to answer
	}
	var req request
	resp := Response{Exit: 1}
	if err := json.UnmarshalRead(io.LimitReader(c, maxRequest), &req); err != nil {
		resp.Stderr = fmt.Sprintf("stub server: decode request: %v\n", err)
	} else {
		resp = s.answer(req)
	}
	if err := json.MarshalWrite(c, resp); err != nil {
		return // the client went away, nobody is left to tell
	}
}

func (s *Server) answer(req request) Response {
	call := Call{
		Time:  time.Now(),
		Name:  req.Name,
		Args:  req.Args,
		Stdin: req.Stdin,
		Dir:   req.Dir,
		Rule:  -1,
	}
	joined := strings.Join(req.Args, " ")
	resp := s.fallback
	s.mu.Lock()
	defer s.mu.Unlock()
	used := s.used[req.Name]
	for i, r := range s.stubs[req.Name] {
		if r.Times > 0 && used[i] >= r.Times {
			continue
		}
		if r.Args != nil && !r.Args.MatchString(joined) || r.Stdin != nil && !r.Stdin.MatchString(req.Stdin) {
			continue
		}
		used[i]++
		call.Rule = i
		resp = r.Response
		break
	}
	call.Exit = resp.Exit
	s.calls = append(s.calls, call)
	return resp
}

// Calls returns a copy of the calls received so far, in arrival order.
func (s *Server) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	calls := slices.Clone(s.calls)
	for i := range calls {
		calls[i].Args = slices.Clone(calls[i].Args)
	}
	return calls
}

// Close stops listening, removes the socket and ends open connections.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	conns := slices.Collect(maps.Keys(s.conns))
	s.mu.Unlock()
	err := s.ln.Close()
	for _, c := range conns {
		closeConn(c)
	}
	s.wg.Wait()
	if err != nil {
		return fmt.Errorf("close stub socket %s: %w", s.ln.Addr(), err)
	}
	return nil
}
