// Package executil holds tiny helpers shared by the exec runners.
package executil

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unicode"

	"golang.org/x/sys/unix"
)

// needsQuoting reports whether an argv element must be single-quoted for a
// set -x-style echo: anything containing whitespace or a single quote.
func needsQuoting(arg string) bool {
	if strings.Contains(arg, "'") {
		return true
	}
	return strings.IndexFunc(arg, unicode.IsSpace) >= 0
}

// ShellJoin renders argv as a shell-style command line: elements are joined
// with single spaces; any element containing whitespace or a single quote is
// single-quoted (each ' escaped as '\”), bash set -x style. Simple elements
// pass through unquoted. Empty argv joins to the empty string.
func ShellJoin(argv []string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		if needsQuoting(arg) {
			arg = "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
		}
		quoted[i] = arg
	}
	return strings.Join(quoted, " ")
}

// EchoCommand writes the set -x-style echo line "+ <argv>\n" to w.
func EchoCommand(w io.Writer, argv []string) {
	fmt.Fprintf(w, "+ %s\n", ShellJoin(argv))
}

// LockedWriter serializes concurrent writes to W. os/exec spawns one copy
// goroutine per stream when Stdout and Stderr are different writers, so two
// MultiWriters capturing into one bytes.Buffer race (and silently lose
// writes) without it.
type LockedWriter struct {
	mu sync.Mutex
	W  io.Writer
}

func (l *LockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.W.Write(p)
}

// IsStdinTerminal reports whether stdin is connected to a terminal. dotdrift
// uses it to decide how hook children run in this session (0064-D4): with a
// TTY — or a UI that can hand the terminal over — interactive hook commands
// run on the consumer's terminal, where an interactive command (e.g. sudo)
// can disable echo instead of reading the password with echo on. The
// generated hook tasks themselves are always `interactive = true` (issue
// 0088); this only keys the session-side routing. Stdlib-only char-device
// check (golang.org/x/term is not vendored). A variable so tests and callers
// can substitute it.
var IsStdinTerminal = func() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// IsTerminal reports whether w is a terminal (char device), generalizing
// IsStdinTerminal to any writer. A non-*os.File (capture buffer) or a regular
// file never qualifies. A variable so tests and callers can substitute it.
var IsTerminal = func(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok || f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// StreamLive reports whether a child's stdout/stderr should stream live to
// out/err instead of being captured. Streaming connects the child's fds
// directly to out/err, so when they are terminals the child keeps its own
// color output — and its output stays off error/log lines instead of being
// jammed into an error value. It streams under verbose (the set -x trace) or
// whenever both destinations are terminals (an interactive apply); a
// non-verbose, piped run still captures so a failure carries self-contained
// diagnostics.
func StreamLive(verbose bool, out, err io.Writer) bool {
	return verbose || (IsTerminal(out) && IsTerminal(err))
}

// SetGroupKill makes ctx cancellation kill the whole process group: the
// default Cancel kills only the direct child, and a shell wrapper (sh -c)
// may fork — surviving grandchildren keep the output pipes open and Wait
// hangs until they exit (observed with dash: ctx cancel blocked for the
// child's full runtime). ESRCH means the group already exited. Shared by
// every child dotdrift starts (mise streaming, session handover twins).
func SetGroupKill(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}

// NoColor disables ANSI color output in dotdrift's own rendering when true.
// Set by the --no-color flag or the NO_COLOR env var (no-color.org standard).
var NoColor bool

// ColorEnabled reports whether color should be applied for w: it is a terminal
// and NoColor has not been set.
func ColorEnabled(w io.Writer) bool {
	return !NoColor && IsTerminal(w)
}

// PathUserWritable reports whether the current user can write to path: if
// path exists, check it directly; otherwise walk up to the nearest existing
// ancestor (the directory that must hold the new entry) and check that. The
// walk-up also resolves edit keys like /etc/foo.conf/<id>: the file the edit
// keys into is itself the ancestor that must be writable. Reaching the
// filesystem root without a writable ancestor means not writable.
func PathUserWritable(path string) bool {
	p := path
	for {
		if _, err := os.Stat(p); err == nil {
			return unix.Access(p, unix.W_OK) == nil
		}
		parent := filepath.Dir(p)
		if parent == p {
			return false
		}
		p = parent
	}
}

// ShortenHome replaces a leading current-user home directory prefix in an
// absolute path with "~" (issue 0169). Relative paths, non-path strings,
// and paths outside the home directory pass through unchanged.
func ShortenHome(path string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return ShortenHomeWith(path, home)
}

// ShortenHomeWith replaces a leading home directory prefix in an absolute
// path with "~" using a strict path-segment boundary so sibling paths like
// /home/user2/... do not match /home/user.
func ShortenHomeWith(path, home string) string {
	if path == "" || home == "" || !filepath.IsAbs(path) {
		return path
	}
	cleanPath := filepath.Clean(path)
	cleanHome := filepath.Clean(home)
	sep := string(filepath.Separator)
	if cleanHome == sep {
		return path
	}
	if cleanPath == cleanHome {
		return "~"
	}
	if rel, ok := strings.CutPrefix(cleanPath, cleanHome+sep); ok {
		out := "~/" + filepath.ToSlash(rel)
		if strings.HasSuffix(path, sep) {
			out += "/"
		}
		return out
	}
	return path
}
