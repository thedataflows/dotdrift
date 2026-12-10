// Package mise bootstraps the mise binary and runs mise operations.
package mise

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/rs/zerolog/log"
	"github.com/thedataflows/dotdrift/internal/executil"
	"github.com/thedataflows/dotdrift/internal/facts"
	"github.com/thedataflows/dotdrift/internal/profile"
	"github.com/thedataflows/dotdrift/internal/resolve"
)

// MinMiseVersion is the hardcoded minimum mise version required by dotdrift.
const MinMiseVersion = "2026.11.9"

// InstallerURL is the official mise installer.
const InstallerURL = "https://mise.run"

// InstallKind classifies how a mise binary is managed.
type InstallKind int

const (
	InstallKindUnknown InstallKind = iota
	InstallKindSystemWide
	InstallKindUserManaged
)

func (k InstallKind) String() string {
	switch k {
	case InstallKindSystemWide:
		return "system-wide"
	case InstallKindUserManaged:
		return "user-managed"
	default:
		return "unknown"
	}
}

// Mise finds, installs, or upgrades a mise binary.
//
// RunContext is preferred over the legacy Run; both are kept so existing
// fakes that only set Run keep working. The result of the first Ensure call
// is memoized for the lifetime of the struct.
type Mise struct {
	LookPath   func(string) (string, error)
	Run        func(string, ...string) (string, error)
	RunContext func(context.Context, string, ...string) (string, error)
	Install    func() (string, error)
	Classify   func(string) InstallKind

	// Env is extra environment ("KEY=value") appended to the subprocess
	// environment on the real exec path; fakes (Run/RunContext) bypass it.
	Env []string

	// WorkDir pins the working directory for every real mise subprocess —
	// probes (issue 0039) and operations alike (issue 0041); empty defaults
	// to the user's home. mise loads configs from the cwd upward additively
	// (--cd does not suppress them), so a stray or broken mise.toml anywhere
	// above the caller's cwd would otherwise leak into probes and break
	// apply phases. Fakes (Run/RunContext) bypass it like Env.
	WorkDir string

	// Verbose streams operation subprocesses (install/dotfiles/tasks) live to
	// Out/Err and echoes each command line set -x-style ("+ argv") to Err
	// before it runs. Interactive applies (both Out and Err are terminals)
	// also stream — to keep the child's own color output — but omit the
	// "+ argv" trace, which stays a Verbose affordance; a non-verbose, piped
	// run captures instead (see runOp). Version probes always stay captured
	// unechoed (their output is parsed).
	Verbose bool

	// Out/Err are the Verbose streaming destinations; nil defaults to
	// os.Stdout/os.Stderr.
	Out io.Writer
	Err io.Writer

	// ForceStream streams operation subprocesses to Out/Err even when they
	// are not terminals, without the "+ argv" echo (that stays a Verbose
	// affordance). The apply session's event mode sets it: the child is
	// piped (so it emits no ANSI — the honest colorless default) and its
	// output lands in the session's line collector instead of a capture
	// buffer only surfaced on failure. Fakes (Run/RunContext) bypass it
	// like every streaming decision.
	ForceStream bool

	ensureOnce sync.Once
	ensurePath string
	ensureErr  error
}

// DefaultMise returns a Mise configured with real OS dependencies. Run and
// RunContext stay nil so runner() uses the env-aware real exec path.
func DefaultMise() *Mise {
	return &Mise{
		LookPath: defaultLookPath,
		Install:  defaultInstall,
		Classify: ClassifyInstall,
	}
}

// opStdin returns os.Stdin when it is a terminal so an interactive child
// can actually be answered: mise asks before changing files (files: apply
// <target>?) and without wiring, the prompt reads the null device,
// resolves as "No", and skips the change while still exiting 0 — the
// pipeline then records the step complete and the drift persists (issue
// 0028). Non-terminal stdin keeps the null device so nothing blocks on
// input nobody will provide. Interactivity is marked in the generated
// mise config, not forced through stdio (issue 0136): hook tasks carry
// mise's `interactive = true` (0088), and terminal-bound children keep
// the caller's process group so the marking can take effect (see
// runOp). A package var so tests can swap it.
var opStdin = func() *os.File {
	if executil.IsStdinTerminal() {
		return os.Stdin
	}
	return nil
}

// runContextEnv executes a command with extra environment entries appended
// to the inherited environment; a later duplicate key wins over an inherited
// one, so callers can override (merged) variables. dir pins the working
// directory when non-empty (see Mise.WorkDir). It cancels with ctx; on
// failure the trimmed combined output is appended so callers surface mise's
// own message.
func runContextEnv(ctx context.Context, env []string, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Stdin = opStdin()
	executil.SetGroupKill(cmd)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		if trimmed := strings.TrimSpace(string(out)); trimmed != "" {
			return string(out), fmt.Errorf("%w\n%s", err, trimmed)
		}
		return string(out), err
	}
	return string(out), nil
}

// runner resolves the ctx-aware runner: RunContext wins, then legacy Run.
// The real exec paths pin the working directory (Mise.WorkDir) and honor Env.
func (m *Mise) runner() func(context.Context, string, ...string) (string, error) {
	if m.RunContext != nil {
		return m.RunContext
	}
	if m.Run != nil {
		run := m.Run
		return func(_ context.Context, name string, args ...string) (string, error) {
			return run(name, args...)
		}
	}
	dir := m.workDir()
	if len(m.Env) > 0 {
		env := m.Env
		return func(ctx context.Context, name string, args ...string) (string, error) {
			return runContextEnv(ctx, env, dir, name, args...)
		}
	}
	return func(ctx context.Context, name string, args ...string) (string, error) {
		return runContextEnv(ctx, nil, dir, name, args...)
	}
}

// runWithEnv executes one command with per-call extra environment merged
// after Env. Shared struct state is never mutated, so concurrent callers are
// race-free. The real exec path pins the working directory; fakes
// (Run/RunContext) receive neither env nor Dir and are called as-is.
func (m *Mise) runWithEnv(ctx context.Context, extraEnv []string, name string, args ...string) (string, error) {
	if m.RunContext == nil && m.Run == nil {
		env := make([]string, 0, len(m.Env)+len(extraEnv))
		env = append(env, m.Env...)
		env = append(env, extraEnv...)
		return runContextEnv(ctx, env, m.workDir(), name, args...)
	}
	return m.runner()(ctx, name, args...)
}

// writers resolves the Verbose streaming destinations.
func (m *Mise) writers() (io.Writer, io.Writer) {
	out, errW := m.Out, m.Err
	if out == nil {
		out = os.Stdout
	}
	if errW == nil {
		errW = os.Stderr
	}
	return out, errW
}

// runOp executes one operation command (install/dotfiles/task). On the real
// exec path the child's stdout/stderr stream live to the configured writers
// whenever --verbose is set OR both destinations are terminals (an interactive
// apply), wiring the child's fds straight to them — never piped through a
// MultiWriter — so the child's isatty checks pass and it keeps its own color
// output. (mise/paru emit zero ANSI when their output is a pipe and honor no
// force-color override, so a pipe is the only thing that strips color; piping
// nothing preserves it, and dotdrift never strips color itself.) Under
// --verbose the command line is also echoed set -x-style ("+ argv") to Err
// before execution; the interactive default omits that trace. A failure
// returns the bare exec error — the output already streamed live — so callers
// that need to react to a failure do so up front (e.g. systemFilesStep probes
// target writability before choosing sudo). Fakes bypass streaming (they own
// their output); a non-verbose, piped run still captures via runWithEnv so a
// failure carries self-contained diagnostics. Probes never come through here.
func (m *Mise) runOp(ctx context.Context, extraEnv []string, name string, args ...string) (string, error) {
	out, errW := m.writers()
	if (m.RunContext != nil || m.Run != nil) || (!m.ForceStream && !executil.StreamLive(m.Verbose, out, errW)) {
		return m.runWithEnv(ctx, extraEnv, name, args...)
	}
	cmd := m.newOpCmd(ctx, extraEnv, name, args...)
	cmd.Stdin = opStdin()
	// A child streamed to real terminals keeps the caller's process
	// group — the terminal's foreground group — so an interactive
	// prompt inside it (sudo's password read, mise's own questions)
	// can own the terminal (issue 0136). SetGroupKill would background
	// it: the prompt's tty read fails with EIO and the typed password
	// echoes in clear. Only piped children (ForceStream into the
	// session collector) get their own group, where cancel must kill
	// the whole tree and no terminal is involved.
	if !executil.IsTerminal(out) || !executil.IsTerminal(errW) {
		executil.SetGroupKill(cmd)
	}
	cmd.Stdout = out
	cmd.Stderr = errW
	if runErr := cmd.Run(); runErr != nil {
		return "", runErr
	}
	return "", nil
}

// newOpCmd builds (but never starts) the child for one operation command,
// identical to how runOp streams it: inherited env plus per-run entries
// (the caller's trust paths; MISE_VERBOSE under Verbose), the pinned work
// directory, and the set -x-style echo under Verbose. Stdio stays nil —
// the streaming path wires the writers, the handover path leaves wiring
// to the consumer (0064-D9). Neither Setpgid nor Cancel is set here:
// each consumer adds its own process-group policy.
func (m *Mise) newOpCmd(ctx context.Context, extraEnv []string, name string, args ...string) *exec.Cmd {
	env := make([]string, 0, len(m.Env)+len(extraEnv)+1)
	env = append(env, m.Env...)
	env = append(env, extraEnv...)
	// Run mise itself verbosely: MISE_VERBOSE is mise's own env var for
	// verbose mode (DEBUG logging to stderr). An argv --verbose flag can't
	// be used here — the sudo path is `sudo -E <mise> …`, so the flag would
	// land on sudo; the env var is preserved by `sudo -E` uniformly.
	if m.Verbose {
		env = append(env, "MISE_VERBOSE=1")
	}
	cmd := exec.CommandContext(ctx, name, args...)
	if dir := m.workDir(); dir != "" {
		cmd.Dir = dir
	}
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	if m.Verbose {
		_, errW := m.writers()
		executil.EchoCommand(errW, append([]string{name}, args...))
	}
	return cmd
}

// trustEnv returns the mise environment for a dotdrift-generated config:
//   - MISE_TRUSTED_CONFIG_PATHS covers the directory of configPath, so mise
//     accepts configs outside its default trusted paths.
//   - MISE_CEILING_PATHS names the parent of that directory, so mise config
//     discovery does not read any mise.toml above the step directory (issue
//     0173). mise excludes the ceiling directory itself, so the step's own
//     mise.toml and the global configs still load. Not set when the directory
//     has no parent (filesystem root).
//
// Any pre-existing user value is preserved and the generated path is
// appended (colon-separated), never clobbered.
func trustEnv(configPath string) []string {
	dir := filepath.Dir(configPath)
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	env := []string{"MISE_TRUSTED_CONFIG_PATHS=" + appendPath("MISE_TRUSTED_CONFIG_PATHS", dir)}
	if ceiling := filepath.Dir(dir); ceiling != dir {
		env = append(env, "MISE_CEILING_PATHS="+appendPath("MISE_CEILING_PATHS", ceiling))
	}
	return env
}

// appendPath returns the current value of the env variable key with path
// appended as the last list entry.
func appendPath(key, path string) string {
	if existing := os.Getenv(key); existing != "" {
		return existing + string(os.PathListSeparator) + path
	}
	return path
}

func defaultLookPath(name string) (string, error) {
	if name != "mise" {
		return exec.LookPath(name)
	}
	if path, err := exec.LookPath(name); err == nil {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	wellKnown := []string{
		filepath.Join(home, ".local", "bin", "mise"),
		filepath.Join(home, ".local", "share", "mise", "bin", "mise"),
	}
	for _, path := range wellKnown {
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("mise not found")
}

func defaultInstall() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	installPath := filepath.Join(home, ".local", "bin", "mise")
	if err := os.MkdirAll(filepath.Dir(installPath), 0o755); err != nil {
		return "", err
	}
	script := fmt.Sprintf("curl -fsSL %s | MISE_INSTALL_PATH=%s sh", InstallerURL, installPath)
	cmd := exec.Command("sh", "-c", script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", installFailure(installPath, err, out)
	}
	return installPath, nil
}

func installFailure(installPath string, err error, out []byte) error {
	msg := fmt.Sprintf("install mise via %s: %v", InstallerURL, err)
	if trimmed := strings.TrimSpace(string(out)); trimmed != "" {
		msg += "\n" + trimmed
	}
	return fmt.Errorf("%s\nhint: check network connectivity or pre-seed %s", msg, installPath)
}

// Ensure finds or installs a mise binary meeting the minimum version.
// The result (success or failure) is computed once and memoized.
func (m *Mise) Ensure() (string, error) {
	return m.EnsureContext(context.Background())
}

// EnsureContext is Ensure with ctx propagated to every subprocess.
func (m *Mise) EnsureContext(ctx context.Context) (string, error) {
	m.ensureOnce.Do(func() {
		m.ensurePath, m.ensureErr = m.ensure(ctx)
	})
	return m.ensurePath, m.ensureErr
}

func (m *Mise) ensure(ctx context.Context) (string, error) {
	lookPath := m.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	run := m.runner()

	path, err := lookPath("mise")
	if err != nil || path == "" {
		if m.Install == nil {
			return "", fmt.Errorf("mise not found and no installer configured")
		}
		log.Info().Msgf("mise not found; installing via %s …", InstallerURL)
		path, err = m.Install()
		if err != nil {
			return "", fmt.Errorf("install mise: %w", err)
		}
		if path == "" {
			return "", fmt.Errorf("mise not found after install")
		}
	}

	version, err := m.version(ctx, run, path)
	if err != nil {
		return "", fmt.Errorf("check mise version: %w", err)
	}
	cmp, err := CompareVersions(version, MinMiseVersion)
	if err != nil {
		return "", fmt.Errorf("check mise version: %w", err)
	}
	if cmp >= 0 {
		return path, nil
	}

	classify := m.Classify
	if classify == nil {
		classify = ClassifyInstall
	}
	kind := classify(path)

	switch kind {
	case InstallKindSystemWide:
		return "", fmt.Errorf("mise %s at %s is older than required %s; system install — upgrade with your package manager", version, path, MinMiseVersion)
	case InstallKindUnknown:
		return "", fmt.Errorf("mise %s at %s is older than required %s; ambiguous install — upgrade with your package manager or reinstall via %s", version, path, MinMiseVersion, InstallerURL)
	}

	if m.Install == nil {
		return "", fmt.Errorf("mise %s at %s is older than required %s and no installer configured", version, path, MinMiseVersion)
	}

	// Prefer self-update for user-managed installs.
	log.Info().Msgf("mise %s < required %s; upgrading user install…", version, MinMiseVersion)
	if _, err := run(ctx, path, "self-update"); err == nil {
		newVersion, verr := m.version(ctx, run, path)
		if verr == nil {
			if cmp, cerr := CompareVersions(newVersion, MinMiseVersion); cerr == nil && cmp >= 0 {
				return path, nil
			}
		}
	}

	path, err = m.Install()
	if err != nil {
		return "", fmt.Errorf("upgrade mise: %w", err)
	}
	version, err = m.version(ctx, run, path)
	if err != nil {
		return "", fmt.Errorf("re-check mise version after upgrade: %w", err)
	}
	cmp, err = CompareVersions(version, MinMiseVersion)
	if err != nil {
		return "", fmt.Errorf("re-check mise version after upgrade: %w", err)
	}
	if cmp < 0 {
		return "", fmt.Errorf("mise %s at %s is still older than required %s after upgrade", version, path, MinMiseVersion)
	}
	return path, nil
}

// version runs `mise --version` and scans the output for the first token
// that looks like a version (leading digit), so a leading program name or
// other token does not break parsing.
func (m *Mise) version(ctx context.Context, run func(context.Context, string, ...string) (string, error), path string) (string, error) {
	out, err := run(ctx, path, "--version")
	if err != nil {
		return "", err
	}
	for _, f := range strings.Fields(strings.TrimSpace(out)) {
		f = strings.TrimPrefix(f, "v")
		if f == "" {
			continue
		}
		if c := f[0]; c >= '0' && c <= '9' {
			return f, nil
		}
	}
	return "", fmt.Errorf("no version token in mise --version output %q", strings.TrimSpace(out))
}

// ClassifyInstall determines whether a mise binary is system-wide or user-managed.
//
// System-wide (no auto-upgrade):
//   - DOTDRIFT_MISE_SYSTEM=1
//   - path under /usr/bin, /usr/local/bin, /bin, /sbin, /usr/sbin, /opt
//   - path under $HOME but not writable by the current user
//
// User-managed (may auto-upgrade):
//   - path under $HOME and writable by the current user
func ClassifyInstall(path string) InstallKind {
	if os.Getenv("DOTDRIFT_MISE_SYSTEM") == "1" {
		return InstallKindSystemWide
	}
	if path == "" {
		return InstallKindUnknown
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	abs = filepath.Clean(abs)

	systemDirs := []string{"/usr/bin", "/usr/local/bin", "/bin", "/sbin", "/usr/sbin", "/opt"}
	for _, dir := range systemDirs {
		dir = filepath.Clean(dir)
		if abs == dir || strings.HasPrefix(abs, dir+string(filepath.Separator)) {
			return InstallKindSystemWide
		}
	}

	home, _ := os.UserHomeDir()
	if home != "" {
		home = filepath.Clean(home)
		if abs == home || strings.HasPrefix(abs, home+string(filepath.Separator)) {
			if isWritable(abs) {
				return InstallKindUserManaged
			}
			return InstallKindSystemWide
		}
	}

	return InstallKindUnknown
}

func isWritable(path string) bool {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

// CompareVersions compares calendar-style versions like 2026.6.6.
// Returns -1 if a < b, 0 if equal, 1 if a > b. A version carrying a
// pre-release/build suffix (e.g. "2025.1.0-rc1", "2025.1.0+build.5")
// compares below the plain release. Unparseable input is an error.
func CompareVersions(a, b string) (int, error) {
	pa, preA, err := parseVersion(a)
	if err != nil {
		return 0, fmt.Errorf("parse version %q: %w", a, err)
	}
	pb, preB, err := parseVersion(b)
	if err != nil {
		return 0, fmt.Errorf("parse version %q: %w", b, err)
	}
	for i := range max(len(pa), len(pb)) {
		var va, vb int
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va < vb {
			return -1, nil
		}
		if va > vb {
			return 1, nil
		}
	}
	switch {
	case preA == preB:
		return 0, nil
	case preA:
		return -1, nil
	default:
		return 1, nil
	}
}

// parseVersion splits v into numeric segments. Any non-numeric suffix on a
// segment (e.g. "-rc1", "-dev.1", "+build.5") marks the version as a
// pre-release and ends parsing; segments must start with a digit.
func parseVersion(v string) (segs []int, prerelease bool, err error) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	if v == "" {
		return nil, false, fmt.Errorf("empty version string")
	}
	for _, p := range strings.Split(v, ".") {
		i := 0
		for i < len(p) && p[i] >= '0' && p[i] <= '9' {
			i++
		}
		if i == 0 {
			return nil, false, fmt.Errorf("invalid version segment %q", p)
		}
		n, cerr := strconv.Atoi(p[:i])
		if cerr != nil {
			return nil, false, fmt.Errorf("invalid version segment %q: %v", p, cerr)
		}
		segs = append(segs, n)
		if i < len(p) {
			prerelease = true
			break
		}
	}
	return segs, prerelease, nil
}

// ExecMise wraps a Mise value so it can be used as a Runner by step code.
type ExecMise struct {
	mise *Mise
}

// NewExecMise creates a Runner backed by a Mise instance.
func NewExecMise(m *Mise) *ExecMise {
	return &ExecMise{mise: m}
}

func (e *ExecMise) EnsureAndInstall(ctx context.Context, configPath string) error {
	path, err := e.mise.EnsureContext(ctx)
	if err != nil {
		return err
	}
	_, err = e.mise.runOp(ctx, trustEnv(configPath), path, "install", "--cd", filepath.Dir(configPath))
	return err
}

func (e *ExecMise) DotfilesApply(ctx context.Context, configPath string, yes, force bool) error {
	path, err := e.mise.EnsureContext(ctx)
	if err != nil {
		return err
	}
	args := []string{"dotfiles", "apply", "--cd", filepath.Dir(configPath)}
	if yes {
		args = append(args, "--yes")
	}
	if force {
		args = append(args, "--force")
	}
	_, err = e.mise.runOp(ctx, trustEnv(configPath), path, args...)
	return err
}

// geteuid is a test seam for the already-root check in dotfilesApplyArgv.
var geteuid = os.Geteuid

// dotfilesApplyArgv builds the argv for applying system-scope dotfiles:
// directly as <mise> dotfiles apply when already root (EUID 0, e.g.
// containers), otherwise elevated as sudo -E <mise> dotfiles apply. The -E
// preserves the trustEnv entries (MISE_TRUSTED_CONFIG_PATHS and
// MISE_CEILING_PATHS) set on the sudo child environment, so the trust and
// ceiling handling keep working through the elevation.
func dotfilesApplyArgv(euid int, misePath, configPath string, yes, force bool) []string {
	args := []string{"dotfiles", "apply", "--cd", filepath.Dir(configPath)}
	if yes {
		args = append(args, "--yes")
	}
	if force {
		args = append(args, "--force")
	}
	if euid == 0 {
		return append([]string{misePath}, args...)
	}
	return append([]string{"sudo", "-E", misePath}, args...)
}

// DotfilesApplySudoCmd builds (never starts) the child for the elevated
// system-edits apply — the handover twin source (issue 0071): `sudo -E
// <mise> dotfiles apply` when not root, directly as `<mise> dotfiles
// apply` when already root (EUID 0, e.g. containers). Stdio nil for the
// consumer to wire; env carries the trust plumbing and MISE_VERBOSE under
// Verbose.
func (e *ExecMise) DotfilesApplySudoCmd(ctx context.Context, configPath string, yes, force bool) (*exec.Cmd, error) {
	path, err := e.mise.EnsureContext(ctx)
	if err != nil {
		return nil, err
	}
	argv := dotfilesApplyArgv(geteuid(), path, configPath, yes, force)
	env := trustEnv(configPath)
	if geteuid() != 0 {
		env = append(env, elevatedEnv()...)
	}
	return e.mise.newOpCmd(ctx, env, argv[0], argv[1:]...), nil
}

// rootHomeDir resolves the root account's home directory, falling back
// to /root. A var so tests can pin it.
var rootHomeDir = func() string {
	if u, err := user.Lookup("root"); err == nil && u.HomeDir != "" {
		return u.HomeDir
	}
	return "/root"
}

// elevatedEnv re-anchors the home-based directories at root's home for
// the elevated (sudo) child (issue 0157). sudo -E preserves the invoking
// user's HOME and XDG dirs, so without this the root mise process writes
// its history and state into the user's ~/.local/state — where it fails
// on permissions and where root-owned leftovers would break the user's
// own mise afterwards. The elevated child acts on system files only;
// mise's bookkeeping belongs to root. Later env entries win over the
// inherited duplicates (newOpCmd appends).
func elevatedEnv() []string {
	home := rootHomeDir()
	return []string{
		"HOME=" + home,
		"XDG_STATE_HOME=" + filepath.Join(home, ".local", "state"),
		"XDG_DATA_HOME=" + filepath.Join(home, ".local", "share"),
		"XDG_CACHE_HOME=" + filepath.Join(home, ".cache"),
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"MISE_STATE_DIR=" + filepath.Join(home, ".local", "state", "mise"),
		"MISE_DATA_DIR=" + filepath.Join(home, ".local", "share", "mise"),
		"MISE_CACHE_DIR=" + filepath.Join(home, ".cache", "mise"),
		"MISE_CONFIG_DIR=" + filepath.Join(home, ".config", "mise"),
	}
}

// RunTaskCmd builds (never starts) the child for one mise task run — the
// handover twin source (issue 0071): stdio nil for the consumer to wire,
// env carrying the trust plumbing, argv `mise run --cd <dir> <task>`.
func (e *ExecMise) RunTaskCmd(ctx context.Context, configPath, taskName string) (*exec.Cmd, error) {
	path, err := e.mise.EnsureContext(ctx)
	if err != nil {
		return nil, err
	}
	return e.mise.newOpCmd(ctx, trustEnv(configPath), path, "run", "--cd", filepath.Dir(configPath), taskName), nil
}

// Bootstrap invokes `mise bootstrap --yes` against the config. It runs the
// full declarative convergence (packages, files, services, etc.) in one call.
// dotdrift's resume orchestrator may instead drive `--only`/`--skip` slices.
func (e *ExecMise) Bootstrap(ctx context.Context, configPath string, yes bool, only ...string) error {
	path, err := e.mise.EnsureContext(ctx)
	if err != nil {
		return err
	}
	args := []string{"bootstrap", "--cd", filepath.Dir(configPath)}
	if yes {
		args = append(args, "--yes")
	}
	for _, phase := range only {
		args = append(args, "--only", phase)
	}
	_, err = e.mise.runOp(ctx, trustEnv(configPath), path, args...)
	return err
}

// Current returns the active version of a tool per `mise current <tool>`.
// Probe-only: resolves the binary via LookPath (never installs) and runs
// through the probe runner (never streamed/echoed). Any failure is an
// error; callers report the tool as unknown.
// Failure sentinels from Current, so status can classify (issue 0036):
// ErrUnavailable — no mise binary resolves (unknown: "mise not available");
// ErrNotInstalled — mise answered "not installed" (drift: apply installs it).
var (
	ErrUnavailable  = errors.New("mise not available")
	ErrNotInstalled = errors.New("tool not installed in mise")
)

func (e *ExecMise) Current(ctx context.Context, tool string) (string, error) {
	out, err := e.probeTool(ctx, "current", tool)
	if err != nil && strings.Contains(err.Error(), "not installed") {
		return "", fmt.Errorf("%w: %v", ErrNotInstalled, err)
	}
	return out, err
}

// IsLatest reports whether the active version matches mise's local latest link.
func (e *ExecMise) IsLatest(ctx context.Context, tool, version string) (bool, error) {
	dir, err := e.probeTool(ctx, "where", tool+"@"+version)
	if err != nil {
		return false, fmt.Errorf("mise where: %w", err)
	}
	if !filepath.IsAbs(dir) {
		return false, fmt.Errorf("mise where returned no absolute install path for %s", tool)
	}
	alias := filepath.Join(filepath.Dir(dir), "latest")
	if _, err := os.Readlink(alias); err != nil {
		return false, err
	}
	latest, err := os.Stat(alias)
	if err != nil {
		return false, err
	}
	if !latest.IsDir() {
		return false, fmt.Errorf("%s does not point to an install directory", alias)
	}
	active, err := os.Stat(dir)
	if err != nil {
		return false, err
	}
	return os.SameFile(active, latest), nil
}

func (e *ExecMise) probeTool(ctx context.Context, command, tool string) (string, error) {
	lookPath := e.mise.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	path, err := lookPath("mise")
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	out, err := e.mise.runProbe(ctx, path, command, tool)
	return strings.TrimSpace(out), err
}

// runProbe runs a global-state probe in the neutral working directory (see
// Mise.WorkDir). The Run/RunContext test seams keep their shape and argv; the
// real path appends captured stderr to a failure error.
func (m *Mise) runProbe(ctx context.Context, name string, args ...string) (string, error) {
	if m.Run != nil || m.RunContext != nil {
		return m.runner()(ctx, name, args...)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	if dir := m.workDir(); dir != "" {
		cmd.Dir = dir
	}
	out, err := cmd.Output()
	var ee *exec.ExitError
	if err != nil && errors.As(err, &ee) && len(ee.Stderr) > 0 {
		return strings.TrimSpace(string(out)), fmt.Errorf("%w: %s", err, strings.TrimSpace(string(ee.Stderr)))
	}
	return strings.TrimSpace(string(out)), err
}

// workDir resolves the neutral working directory for mise subprocesses:
// WorkDir when set, else the user's home (mise's global-config view).
func (m *Mise) workDir() string {
	if m.WorkDir != "" {
		return m.WorkDir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

type Runner interface {
	EnsureAndInstall(ctx context.Context, configPath string) error
	Bootstrap(ctx context.Context, configPath string, yes bool, only ...string) error
	DotfilesApply(ctx context.Context, configPath string, yes, force bool) error
}

func tomlEscape(s string) string {
	return tomlEscaper.Replace(s)
}

// tomlEscaper escapes a string for a TOML basic string. The replacer runs
// single-pass: backslash is first so an already-escaped sequence is not
// double-escaped. Newlines/tabs/CR are escaped so multi-line blocks survive
// as one-line basic strings (TOML basic strings may not contain raw control
// chars — a literal newline would end the value early).
var tomlEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`, "\r", `\r`)

// bareTomlKey reports whether s is a valid TOML bare key: non-empty,
// only letters, digits, "-" and "_". Registry-prefixed tool ids
// (github:owner/repo, npm:@scope/pkg) are not — they must be emitted
// as quoted basic strings or mise rejects the file.
func bareTomlKey(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// tomlKey emits s as a bare key when legal (mise's own style) and as a
// quoted basic string otherwise.
func tomlKey(s string) string {
	if bareTomlKey(s) {
		return s
	}
	return `"` + tomlEscape(s) + `"`
}

// GenerateTools emits a mise.toml [tools] section from the resolved plan.
func GenerateTools(versions map[string]string) string {
	if len(versions) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("[tools]\n")
	keys := make([]string, 0, len(versions))
	for k := range versions {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "%s = \"%s\"\n", tomlKey(k), tomlEscape(versions[k]))
	}
	return b.String()
}

// GenerateDotfiles emits a mise.toml [dotfiles] section from the resolved
// plan. Whole-file entries emit { source, mode }; edit entries emit the form
// mise's dotfiles phase parses: { line }, { block[, comment] }, or
// { source, template }. The map key is the entry Target verbatim — for an
// edit entry that is the full "<file-path>/<edit-id>" string.
//
// A whole-file entry whose source is another entry's target in the same
// config, or lies under it, declares depends on that target (mise
// 2026.11.0): mise writes the target before it reads the source, so a
// chained pair converges in one apply. Edit entries never declare or
// satisfy a depends; mise does not accept the key for them. A source
// dependency cycle, including an entry that sources itself, is an error
// naming the targets (issue 0158; the per-level passes of 0155 are gone).
func GenerateDotfiles(entries []resolve.DotfileEntry) (string, error) {
	if len(entries) == 0 {
		return "", nil
	}
	deps, err := dotfileDepends(entries)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("[dotfiles]\n")
	for _, e := range entries {
		switch {
		case e.Line != "":
			fmt.Fprintf(&b, "\"%s\" = { line = \"%s\" }\n", tomlEscape(e.Target), tomlEscape(e.Line))
		case e.Block != "":
			fmt.Fprintf(&b, "\"%s\" = { block = \"%s\"", tomlEscape(e.Target), tomlEscape(e.Block))
			if e.Comment != "" {
				fmt.Fprintf(&b, ", comment = \"%s\"", tomlEscape(e.Comment))
			}
			b.WriteString(" }\n")
		case e.Template != "":
			fmt.Fprintf(&b, "\"%s\" = { source = \"%s\", template = \"%s\" }\n",
				tomlEscape(e.Target), tomlEscape(e.Source), tomlEscape(e.Template))
		default: // whole-file, unchanged
			fmt.Fprintf(&b, "\"%s\" = { source = \"%s\", mode = \"%s\"", tomlEscape(e.Target), tomlEscape(e.Source), tomlEscape(e.Mode))
			if len(e.Exclude) > 0 {
				quoted := make([]string, len(e.Exclude))
				for i, ex := range e.Exclude {
					quoted[i] = "\"" + tomlEscape(ex) + "\""
				}
				fmt.Fprintf(&b, ", exclude = [%s]", strings.Join(quoted, ", "))
			}
			if ds := deps[e.Target]; len(ds) > 0 {
				quoted := make([]string, len(ds))
				for i, d := range ds {
					quoted[i] = "\"" + tomlEscape(d) + "\""
				}
				fmt.Fprintf(&b, ", depends = [%s]", strings.Join(quoted, ", "))
			}
			b.WriteString(" }\n")
		}
	}
	return b.String(), nil
}

// dotfileDepends maps each whole-file entry target to the targets it must
// be applied after: the entries whose expanded target equals its source
// or is a parent directory of it. Targets expand a leading ~/ against
// the real home directory, because sources are resolved absolute paths.
func dotfileDepends(entries []resolve.DotfileEntry) (map[string][]string, error) {
	home, _ := os.UserHomeDir()
	expand := func(t string) string {
		if strings.HasPrefix(t, "~/") && home != "" {
			return filepath.Join(home, t[2:])
		}
		return t
	}
	type target struct{ raw, exp string }
	var targets []target
	for _, e := range entries {
		if !e.IsEdit() {
			targets = append(targets, target{e.Target, expand(e.Target)})
		}
	}
	deps := make(map[string][]string)
	for _, e := range entries {
		if e.IsEdit() || e.Source == "" {
			continue
		}
		seen := make(map[string]bool)
		for _, tg := range targets {
			if e.Source == tg.exp || strings.HasPrefix(e.Source, tg.exp+"/") {
				if !seen[tg.raw] {
					seen[tg.raw] = true
					deps[e.Target] = append(deps[e.Target], tg.raw)
				}
			}
		}
		sort.Strings(deps[e.Target])
	}
	// A cycle never resolves: drop every entry whose dependencies are all
	// placed; what remains is in the cycle (a self-source never places).
	placed := make(map[string]bool)
	for {
		progress := false
		for _, e := range entries {
			if e.IsEdit() || placed[e.Target] {
				continue
			}
			ready := true
			for _, d := range deps[e.Target] {
				if !placed[d] {
					ready = false
					break
				}
			}
			if ready {
				placed[e.Target] = true
				progress = true
			}
		}
		if !progress {
			break
		}
	}
	var stuck []string
	for _, e := range entries {
		if !e.IsEdit() && !placed[e.Target] && len(deps[e.Target]) > 0 {
			stuck = append(stuck, e.Target)
		}
	}
	if len(stuck) > 0 {
		sort.Strings(stuck)
		return nil, fmt.Errorf("dotfiles: source dependency cycle among targets: %s", strings.Join(stuck, ", "))
	}
	return deps, nil
}

// WithMinVersion prepends the min_version floor to a complete mise
// config, unless it already carries one. Empty content stays empty. A
// generated-marker comment keeps the first line, so marker checks on
// tools snippets still see it (issue 0158).
func WithMinVersion(content string) string {
	if content == "" || strings.HasPrefix(content, "min_version =") {
		return content
	}
	line := "min_version = \"" + MinMiseVersion + "\"\n"
	if rest, ok := strings.CutPrefix(content, generatedMarker); ok {
		return generatedMarker + line + rest
	}
	return line + content
}

// GenerateConfig emits a complete mise.toml with tools and dotfiles
// sections, headed by the min_version floor.
func GenerateConfig(plan *resolve.Plan) (string, error) {
	var out string
	if tools := GenerateTools(plan.Tools.Versions); tools != "" {
		out += tools + "\n"
	}
	dotfiles, err := GenerateDotfiles(plan.Dotfiles.Entries)
	if err != nil {
		return "", err
	}
	if dotfiles != "" {
		out += dotfiles + "\n"
	}
	return WithMinVersion(out), nil
}

// GenerateHookTasks emits one mise task per hook command, named
// <module>:hook-<phase>-<NN> ("shell:hook-pre-01", "shell:hook-pre-02",
// "nas:hook-post-01", ...). NN counts from 01 per module and phase. A
// command with no module name gives hook-<phase>-<NN>. One
// task per command lets HooksStep run and tolerate them individually while
// preserving order (an optional hook that fails does not skip later ones).
// Each task runs from dir (the absolute profile root) with the DOTDRIFT_*
// facts environment. Every task is marked `interactive = true` (issue 0088):
// interactivity is the hook task's intrinsic property — a hook may run an
// interactive command (e.g. sudo) — so mise connects it to the terminal's
// stdin/stdout/stderr whenever one exists and sudo can disable echo instead
// of echoing the password. Without a terminal mise runs the task exactly as
// if the key were absent (verified against mise 2026.9.10), so piped/CI runs
// are unchanged. Returns "" when both lists are empty.
func GenerateHookTasks(hooks resolve.HooksStep, profileRoot string, f *facts.Facts) string {
	var b strings.Builder
	writeHookTask(&b, "pre", hooks.Pre, profileRoot, f)
	writeHookTask(&b, "post", hooks.Post, profileRoot, f)
	return b.String()
}

// hookTaskName names one hook task. The module is the mise namespace,
// so the task list groups by module. HooksStep.Run uses the same name.
func hookTaskName(module, phase string, n int) string {
	if module == "" {
		return fmt.Sprintf("hook-%s-%02d", phase, n)
	}
	return fmt.Sprintf("%s:hook-%s-%02d", module, phase, n)
}

func writeHookTask(b *strings.Builder, phase string, commands []profile.HookCommand, profileRoot string, f *facts.Facts) {
	counts := make(map[string]int)
	for _, c := range commands {
		counts[c.Module]++
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(b, "[tasks.%q]\n", hookTaskName(c.Module, phase, counts[c.Module]))
		fmt.Fprintf(b, "run = [\"%s\"]\n", tomlEscape(c.Command))
		fmt.Fprintf(b, "dir = \"%s\"\n", tomlEscape(profileRoot))
		fmt.Fprintf(b, "env = { DOTDRIFT_PROFILE = \"%s\", DOTDRIFT_HOSTNAME = \"%s\", DOTDRIFT_USERNAME = \"%s\", DOTDRIFT_OS = \"%s\", DOTDRIFT_BACKEND = \"%s\" }\n",
			tomlEscape(profileRoot), tomlEscape(f.Hostname), tomlEscape(f.Username), tomlEscape(f.OS), tomlEscape(f.Backend))
		b.WriteString("interactive = true\n")
	}
}

// GenerateApplyConfig emits the full apply-time mise.toml: tools, dotfiles,
// and hook tasks. The hook tasks need facts and the absolute profile root, so
// only apply uses this; onboard keeps using GenerateConfig.
func GenerateApplyConfig(plan *resolve.Plan, profileRoot string, f *facts.Facts) (string, error) {
	out, err := GenerateConfig(plan)
	if err != nil {
		return "", err
	}
	if tasks := GenerateHookTasks(plan.Hooks, profileRoot, f); tasks != "" {
		out += tasks + "\n"
	}
	return out, nil
}
