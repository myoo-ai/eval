// Package cli parses myoo-eval command lines and prints help.
package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"
)

// Env is what a command can read and write.
type Env struct {
	Stdout  io.Writer
	Stderr  io.Writer
	Dir     string
	Version string
	Self    string
}

// Command is one subcommand.
type Command struct {
	Name    string
	Summary string
	Usage   string
	Help    string
	Flags   []Flag
	MinArgs int
	MaxArgs int // -1 for no limit
	Run     func(env *Env, inv *Invocation) error
	Hidden  bool
}

// Flag kinds.
const (
	Bool = iota
	String
)

// Flag is a long option with an optional short alias.
type Flag struct {
	Long    string
	Short   string
	Kind    int
	Value   string
	Default string
	Usage   string
}

// Invocation holds parsed arguments.
type Invocation struct {
	Args   []string
	values map[string]string
	set    map[string]bool
}

// Bool reports whether a Bool flag was given.
func (in *Invocation) Bool(long string) bool { return in.set[long] }

// String returns a flag value or its default.
func (in *Invocation) String(long string) string { return in.values[long] }

// List splits a comma-separated flag value.
func (in *Invocation) List(long string) []string {
	var out []string
	for _, part := range strings.Split(in.values[long], ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// Has reports whether the flag was on the command line.
func (in *Invocation) Has(long string) bool { return in.set[long] }

// UsageError makes the process exit with code 2.
type UsageError struct{ Msg string }

func (e *UsageError) Error() string { return e.Msg }

// Usagef builds a UsageError.
func Usagef(format string, args ...any) error {
	return &UsageError{Msg: fmt.Sprintf(format, args...)}
}

// ExitError ends the process with Code after the command printed its
// own output.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

// ExitCode maps a command error to the process exit code.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	if e, ok := errors.AsType[*ExitError](err); ok {
		return e.Code
	}
	if _, ok := errors.AsType[*UsageError](err); ok {
		return 2
	}
	return 1
}

// Parse reads flags and positional arguments in any order. "--" ends flag
// parsing, the rest is positional.
func Parse(cmd *Command, args []string) (*Invocation, error) {
	in := &Invocation{values: map[string]string{}, set: map[string]bool{}}
	for _, f := range cmd.Flags {
		in.values[f.Long] = f.Default
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			in.Args = append(in.Args, args[i+1:]...)
			break
		}
		if len(a) < 2 || a[0] != '-' {
			in.Args = append(in.Args, a)
			continue
		}
		name, value, inline := strings.Cut(strings.TrimLeft(a, "-"), "=")
		f, ok := lookup(cmd.Flags, name)
		if !ok {
			return nil, Usagef("unknown flag %s for %s", a, cmd.Name)
		}
		in.set[f.Long] = true
		if f.Kind == Bool {
			if inline {
				return nil, Usagef("flag --%s takes no value", f.Long)
			}
			continue
		}
		if !inline {
			if i+1 >= len(args) {
				return nil, Usagef("flag --%s needs a value", f.Long)
			}
			i++
			value = args[i]
		}
		in.values[f.Long] = value
	}
	if len(in.Args) < cmd.MinArgs || cmd.MaxArgs >= 0 && len(in.Args) > cmd.MaxArgs {
		return nil, Usagef("wrong number of arguments, usage: myoo-eval %s", cmd.Usage)
	}
	return in, nil
}

func lookup(flags []Flag, name string) (Flag, bool) {
	for _, f := range flags {
		if f.Long == name || f.Short != "" && f.Short == name {
			return f, true
		}
	}
	return Flag{}, false
}

// Dispatch runs the command named by args[0] and returns the exit code.
func Dispatch(cmds []*Command, args []string, env *Env) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		Overview(env.Stdout, cmds)
		return 0
	}
	if args[0] == "version" || args[0] == "--version" {
		fmt.Fprintf(env.Stdout, "myoo-eval %s\n", env.Version)
		return 0
	}
	for _, c := range cmds {
		if c.Name != args[0] {
			continue
		}
		rest := args[1:]
		for _, a := range rest {
			if a == "--" {
				break
			}
			if a == "-h" || a == "--help" {
				Help(env.Stdout, c)
				return 0
			}
		}
		inv, err := Parse(c, rest)
		if err == nil {
			err = c.Run(env, inv)
		}
		return report(env, err)
	}
	return report(env, Usagef("unknown command %q, see myoo-eval --help", args[0]))
}

func report(env *Env, err error) int {
	code := ExitCode(err)
	if err == nil {
		return 0
	}
	if _, silent := errors.AsType[*ExitError](err); silent {
		return code
	}
	fmt.Fprintf(env.Stderr, "err: %s\n", err)
	return code
}

// Overview prints the command list.
func Overview(w io.Writer, cmds []*Command) {
	fmt.Fprint(w, "myoo-eval - evaluate agent skills in a sandbox, with and without them\n\nusage: myoo-eval <command> [flags]\n\ncommands:\n")
	width := 0
	for _, c := range cmds {
		if !c.Hidden {
			width = max(width, len(c.Name))
		}
	}
	for _, c := range cmds {
		if !c.Hidden {
			fmt.Fprintf(w, "  %-*s  %s\n", width, c.Name, c.Summary)
		}
	}
	fmt.Fprint(w, "\nmyoo-eval <command> --help shows the flags of a command.\n")
}

// Help prints one command's usage and flags.
func Help(w io.Writer, c *Command) {
	fmt.Fprintf(w, "usage: myoo-eval %s\n\n%s\n", c.Usage, c.Summary)
	if c.Help != "" {
		fmt.Fprintf(w, "\n%s\n", strings.TrimSpace(c.Help))
	}
	if len(c.Flags) == 0 {
		return
	}
	fmt.Fprint(w, "\nflags:\n")
	for _, f := range c.Flags {
		name := "--" + f.Long
		if f.Short != "" {
			name = "-" + f.Short + ", " + name
		}
		if f.Kind == String {
			name += "=<" + f.Value + ">"
		}
		usage := f.Usage
		if f.Default != "" {
			usage += " (default " + f.Default + ")"
		}
		fmt.Fprintf(w, "  %-32s %s\n", name, usage)
	}
}
