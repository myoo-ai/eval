package run

import (
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// spinnerFrames animate the status line. They are braille cells, which
// every common terminal font draws.
var spinnerFrames = []rune("\u280b\u2819\u2839\u2838\u283c\u2834\u2826\u2827\u2807\u280f")

// defaultWidth is the status line width when the terminal does not say.
const defaultWidth = 100

// console prints the progress of a suite run. On a terminal it keeps a
// status line with a spinner and the active runs at the bottom, and
// prints everything else above it. With verbose set it also prints what
// each agent does. A nil console prints nothing.
type console struct {
	mu      sync.Mutex
	w       io.Writer
	tty     bool
	verbose bool
	phase   string
	total   int
	done    int
	active  map[string]*activity
	frame   int
	shown   bool
	stop    chan struct{}
	stopped chan struct{}
}

// activity is what the status line shows about one running agent.
type activity struct {
	started time.Time
	try     int
	tools   int
	state   string
}

func newConsole(w io.Writer, verbose bool) *console {
	if w == nil {
		w = io.Discard
	}
	c := &console{w: w, verbose: verbose, tty: isTerminal(w), active: map[string]*activity{}}
	if c.tty {
		c.stop, c.stopped = make(chan struct{}), make(chan struct{})
		go c.spin()
	}
	return c
}

func (c *console) spin() {
	defer close(c.stopped)
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-c.stop:
			return
		case <-tick.C:
			c.mu.Lock()
			c.frame++
			c.redraw()
			c.mu.Unlock()
		}
	}
}

// close stops the spinner and removes the status line.
func (c *console) close() {
	if c == nil || !c.tty {
		return
	}
	close(c.stop)
	<-c.stopped
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clear()
}

// Write prints p above the status line, so warnings written to the
// runner's log do not tear it.
func (c *console) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clear()
	n, err := c.w.Write(p)
	c.redraw()
	return n, err
}

func (c *console) printf(format string, args ...any) {
	if c == nil {
		return
	}
	fmt.Fprintf(c, format+"\n", args...)
}

// event prints what one agent did, when verbose is on.
func (c *console) event(id, format string, args ...any) {
	if c == nil || !c.verbose {
		return
	}
	c.printf("  %s  %s", id, fmt.Sprintf(format, args...))
}

func (c *console) setPhase(phase string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.phase = phase
	c.redraw()
}

func (c *console) plan(total int) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.phase, c.total = "", total
}

func (c *console) start(id string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.active[id] = &activity{started: time.Now(), state: "starting"}
}

// update changes what the status line shows about a running agent.
func (c *console) update(id string, change func(*activity)) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if a := c.active[id]; a != nil {
		change(a)
	}
}

func (c *console) finish(id string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.active, id)
	c.done++
}

// clear removes the status line. The caller holds mu.
func (c *console) clear() {
	if c.tty && c.shown {
		fmt.Fprint(c.w, "\r\x1b[2K")
		c.shown = false
	}
}

// redraw writes the status line again. The caller holds mu.
func (c *console) redraw() {
	if !c.tty {
		return
	}
	line := c.status()
	if line == "" {
		c.clear()
		return
	}
	fmt.Fprint(c.w, "\r\x1b[2K"+clipRunes(line, terminalWidth(c.w)-1))
	c.shown = true
}

func (c *console) status() string {
	spinner := string(spinnerFrames[c.frame%len(spinnerFrames)])
	if c.total == 0 {
		if c.phase == "" {
			return ""
		}
		return spinner + " " + c.phase
	}
	parts := []string{fmt.Sprintf("%s %d/%d done", spinner, c.done, c.total)}
	for _, id := range slices.Sorted(maps.Keys(c.active)) {
		a := c.active[id]
		desc := fmt.Sprintf("%s %s %.0fs", id, a.state, time.Since(a.started).Seconds())
		if a.try > 0 {
			desc = fmt.Sprintf("%s try %d, %d tools, %s %.0fs", id, a.try, a.tools, a.state, time.Since(a.started).Seconds())
		}
		parts = append(parts, desc)
	}
	return strings.Join(parts, " | ")
}

func clipRunes(s string, n int) string {
	if n < 4 || utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-3]) + "..."
}

// isTerminal reports whether w is a character device, such as a terminal,
// and not a pipe or a file.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok || os.Getenv("TERM") == "dumb" {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}
