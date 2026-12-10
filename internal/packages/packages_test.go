package packages_test

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/thedataflows/dotdrift/internal/packages"
)

// execExitErr returns a real *exec.ExitError with the given exit code by
// running a shell command that exits with it.
func execExitErr(t *testing.T, code int) error {
	t.Helper()
	cmd := exec.Command("sh", "-c", "exit "+strconv.Itoa(code))
	err := cmd.Run()
	require.Error(t, err)
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)
	require.Equal(t, code, exitErr.ExitCode())
	return err
}

type fakeRunner struct {
	ctx   context.Context
	calls []call
	out   string
	err   error
}

type call struct {
	name string
	args []string
}

func (f *fakeRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	f.ctx = ctx
	f.calls = append(f.calls, call{name: name, args: args})
	return f.out, f.err
}

func TestParu_presentCommandLine(t *testing.T) {
	f := &fakeRunner{}
	b := &packages.Paru{Runner: f}
	require.NoError(t, b.Present(context.Background(), []string{"neovim", "ripgrep", "neovim"}))
	require.Len(t, f.calls, 1)
	require.Equal(t, "paru", f.calls[0].name)
	require.Equal(t, []string{"-S", "--needed", "--noconfirm", "neovim", "ripgrep"}, f.calls[0].args)
}

func TestParu_presentNoPackages(t *testing.T) {
	f := &fakeRunner{}
	b := &packages.Paru{Runner: f}
	require.NoError(t, b.Present(context.Background(), nil))
	require.Empty(t, f.calls)
}

func TestParu_absent(t *testing.T) {
	f := &fakeRunner{}
	b := &packages.Paru{Runner: f}
	require.NoError(t, b.Absent(context.Background(), []string{"nano", "vim"}))
	require.Len(t, f.calls, 1)
	require.Equal(t, "paru", f.calls[0].name)
	require.Equal(t, []string{"-R", "--noconfirm", "nano", "vim"}, f.calls[0].args)
}

func TestParu_absentNoPackages(t *testing.T) {
	f := &fakeRunner{}
	b := &packages.Paru{Runner: f}
	require.NoError(t, b.Absent(context.Background(), nil))
	require.Empty(t, f.calls)
}

func TestParu_propagatesContext(t *testing.T) {
	f := &fakeRunner{}
	b := &packages.Paru{Runner: f}
	type ctxKey struct{}
	ctx := context.WithValue(context.Background(), ctxKey{}, "v")
	require.NoError(t, b.Present(ctx, []string{"neovim"}))
	require.Equal(t, "v", f.ctx.Value(ctxKey{}), "backend must pass ctx through to the runner")
}

func TestPacman_isInstalled(t *testing.T) {
	f := &fakeRunner{out: "neovim 0.10.0-1\n"}
	b := &packages.Paru{Runner: f}
	ok, err := b.IsInstalled(context.Background(), "neovim")
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, f.calls, 1)
	require.Equal(t, "pacman", f.calls[0].name)
	require.Equal(t, []string{"-Q", "neovim"}, f.calls[0].args)
}

func TestPacman_isInstalledNotFound(t *testing.T) {
	f := &fakeRunner{err: execExitErr(t, 1)}
	b := &packages.Paru{Runner: f}
	ok, err := b.IsInstalled(context.Background(), "missing")
	require.NoError(t, err)
	require.False(t, ok)
}

func TestPacman_isInstalledErrorPropagates(t *testing.T) {
	boom := errors.New("boom")
	f := &fakeRunner{err: boom}
	b := &packages.Paru{Runner: f}
	ok, err := b.IsInstalled(context.Background(), "neovim")
	require.ErrorIs(t, err, boom)
	require.False(t, ok)
}

func TestPacman_isInstalledRejectsProvidesMatch(t *testing.T) {
	f := &fakeRunner{out: "ntfsprogs-plus 1.0.0-4\n"}
	b := &packages.Paru{Runner: f}
	ok, err := b.IsInstalled(context.Background(), "ntfs-3g")
	require.NoError(t, err)
	require.False(t, ok, "Provides match from another package must not count as installed")
}

func TestPacman_isInstalledEmptyOutput(t *testing.T) {
	f := &fakeRunner{out: ""}
	b := &packages.Paru{Runner: f}
	ok, err := b.IsInstalled(context.Background(), "neovim")
	require.NoError(t, err)
	require.False(t, ok)
}

func TestPacman_providedBy(t *testing.T) {
	f := &fakeRunner{out: "ntfsprogs-plus 1.0.0-4\n"}
	b := &packages.Paru{Runner: f}
	provider, err := b.ProvidedBy(context.Background(), "ntfs-3g")
	require.NoError(t, err)
	require.Equal(t, "ntfsprogs-plus", provider)
	require.Equal(t, []string{"-Q", "ntfs-3g"}, f.calls[0].args)
}

func TestPacman_providedByExactMatchReturnsEmpty(t *testing.T) {
	f := &fakeRunner{out: "neovim 0.10.0-1\n"}
	b := &packages.Paru{Runner: f}
	provider, err := b.ProvidedBy(context.Background(), "neovim")
	require.NoError(t, err)
	require.Empty(t, provider)
}

func TestPacman_providedByNotFoundReturnsEmpty(t *testing.T) {
	f := &fakeRunner{err: execExitErr(t, 1)}
	b := &packages.Paru{Runner: f}
	provider, err := b.ProvidedBy(context.Background(), "missing")
	require.NoError(t, err)
	require.Empty(t, provider)
}

func TestPacman_providedByErrorPropagates(t *testing.T) {
	boom := errors.New("boom")
	f := &fakeRunner{err: boom}
	b := &packages.Paru{Runner: f}
	provider, err := b.ProvidedBy(context.Background(), "ntfs-3g")
	require.ErrorIs(t, err, boom)
	require.Empty(t, provider)
}

func TestPacman_providedByStripsPrefix(t *testing.T) {
	f := &fakeRunner{out: "foo-git 1.0-1\n"}
	b := &packages.Paru{Runner: f}
	provider, err := b.ProvidedBy(context.Background(), "aur/foo")
	require.NoError(t, err)
	require.Equal(t, "foo-git", provider)
	require.Equal(t, []string{"-Q", "foo"}, f.calls[0].args)
}

func TestPacman_isInstalledStripsAurPrefix(t *testing.T) {
	f := &fakeRunner{out: "lmstudio-bin 0.3.0-1\n"}
	b := &packages.Paru{Runner: f}
	ok, err := b.IsInstalled(context.Background(), "aur/lmstudio-bin")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []string{"-Q", "lmstudio-bin"}, f.calls[0].args,
		"aur/ marker must be stripped so pacman -Q sees the bare name")
}

func TestPacman_isInstalledStripsManagerPrefix(t *testing.T) {
	f := &fakeRunner{out: "yay 12.3.5-1\n"}
	b := &packages.Paru{Runner: f}
	ok, err := b.IsInstalled(context.Background(), "paru:yay")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []string{"-Q", "yay"}, f.calls[0].args,
		"manager: prefix must be stripped so pacman -Q sees the bare name")
}

func TestParu_absentStripsAurPrefix(t *testing.T) {
	f := &fakeRunner{}
	b := &packages.Paru{Runner: f}
	require.NoError(t, b.Absent(context.Background(), []string{"aur/foo", "bar"}))
	require.Equal(t, []string{"-R", "--noconfirm", "bar", "foo"}, f.calls[0].args)
}

func TestParu_presentStripsAurPrefix(t *testing.T) {
	f := &fakeRunner{}
	b := &packages.Paru{Runner: f}
	require.NoError(t, b.Present(context.Background(), []string{"aur/foo", "bar"}))
	require.Equal(t, []string{"-S", "--needed", "--noconfirm", "bar", "foo"}, f.calls[0].args)
}

func TestFor_paruFamily(t *testing.T) {
	for _, name := range []string{"paru", "arch", "cachyos", "manjaro"} {
		b := packages.For(name)
		require.Implements(t, (*packages.Backend)(nil), b)
	}
}

func TestParu_presentError(t *testing.T) {
	f := &fakeRunner{err: errors.New("cancelled")}
	b := &packages.Paru{Runner: f}
	err := b.Present(context.Background(), []string{"x"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "cancelled")
}

func TestExecRunner_Run(t *testing.T) {
	out, err := packages.ExecRunner{}.Run(context.Background(), "echo", "hello")
	require.NoError(t, err)
	require.Equal(t, "hello\n", out)
}

func TestExecRunner_Run_alreadyCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := packages.ExecRunner{}.Run(ctx, "sleep", "30")
	require.Error(t, err, "cancelled context must fail the command")
}

func TestExecRunner_Run_contextCancelKillsCommand(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	start := time.Now()
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	_, err := packages.ExecRunner{}.Run(ctx, "sleep", "30")
	require.Error(t, err, "cancelling ctx must kill the running command")
	require.Less(t, time.Since(start), 10*time.Second, "command must be killed promptly, not run to completion")
}
