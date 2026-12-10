package cmd

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/thedataflows/dotdrift/internal/facts"
	"github.com/thedataflows/dotdrift/internal/mise"
	"github.com/thedataflows/dotdrift/internal/packages"
	"github.com/thedataflows/dotdrift/internal/profile"
	"github.com/thedataflows/dotdrift/internal/resolve"
	"github.com/thedataflows/dotdrift/internal/service"
	"github.com/thedataflows/dotdrift/internal/smb"
	"github.com/thedataflows/dotdrift/internal/state"
)

// recordingBackend is a packages.Backend fake that records removal calls.
type recordingBackend struct {
	events *[]string
}

var _ packages.Backend = (*recordingBackend)(nil)

func (b *recordingBackend) Absent(_ context.Context, pkgs []string) error {
	*b.events = append(*b.events, "packages:absent "+strings.Join(pkgs, ","))
	return nil
}

func (b *recordingBackend) IsInstalled(context.Context, string) (bool, error) { return false, nil }
func (b *recordingBackend) Installed(context.Context) ([]string, error)       { return nil, nil }

func (b *recordingBackend) DirectDeps(context.Context, string) ([]string, error) { return nil, nil }

// fakeMise returns a mise bootstrapper that never touches the OS: the binary
// is always found and reports the minimum required version.
func fakeMise(events *[]string) *mise.Mise {
	return &mise.Mise{
		LookPath: func(string) (string, error) {
			*events = append(*events, "mise:ensure")
			return "/fake/mise", nil
		},
		Run: func(_ string, args ...string) (string, error) {
			*events = append(*events, "mise:run "+strings.Join(args, " "))
			for _, a := range args {
				if a == "--version" {
					return mise.MinMiseVersion + "\n", nil
				}
			}
			return "", nil
		},
		Install:  func() (string, error) { return "", errors.New("test: unexpected mise install") },
		Classify: func(string) mise.InstallKind { return mise.InstallKindUserManaged },
	}
}

// recordingSmbRunner is a smb.Runner fake that records every command and
// reports success with empty output (so pdbedit -L lists no accounts).
type recordingSmbRunner struct {
	events *[]string
}

func (r *recordingSmbRunner) Run(_ context.Context, name string, args ...string) (string, error) {
	*r.events = append(*r.events, "smb:run "+name+" "+strings.Join(args, " "))
	return "", nil
}

func (r *recordingSmbRunner) RunInteractive(_ context.Context, name string, args ...string) error {
	*r.events = append(*r.events, "smb:run-interactive "+name+" "+strings.Join(args, " "))
	return nil
}

// stubApplyDeps swaps the package-level seams in apply.go for fakes and
// returns the shared event log plus the recording packages backend.
// profile.Load and resolve.Resolve run for real (wrapped to record order) so
// the wiring is exercised end-to-end against a fixture profile.
// applyFakes bundles the injected session deps with the recording fakes
// tests assert on. deps is the seam: every Run-calling test threads
// &fk.deps into the ApplyCmd (issue 0070 moved the seams off package vars).
type applyFakes struct {
	events  *[]string
	backend *recordingBackend
	deps    service.ApplyDeps
}

func stubApplyDeps(t *testing.T, f *facts.Facts) *applyFakes {
	t.Helper()
	// Contain plugin source/link writes (paru.EnsureInstalled) to temp — the
	// packages step otherwise writes under the real $XDG_DATA_HOME. Same for
	// the tools step's global activation fragment under $XDG_CONFIG_HOME
	// (issue 0037).
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	events := &[]string{}
	backend := &recordingBackend{events: events}
	// Hook tasks always run through the handover seam (0104); the recording
	// stand-in keeps the fake mise path from ever forking and logs each
	// child that would own the terminal.
	recordHandover(t, events)
	return &applyFakes{
		events:  events,
		backend: backend,
		deps: service.ApplyDeps{
			Detect: func() (*facts.Facts, error) { return f, nil },
			LoadProfile: func(root string, ff *facts.Facts) (*profile.Profile, error) {
				*events = append(*events, "load")
				return profile.Load(root, ff)
			},
			Resolve: func(p *profile.Profile, ff *facts.Facts) (*resolve.Plan, error) {
				*events = append(*events, "resolve")
				return resolve.Resolve(p, ff)
			},
			NewMise:      func() *mise.Mise { return fakeMise(events) },
			PackagesFor:  func(string) packages.Backend { return backend },
			NewSmbRunner: func() smb.Runner { return &recordingSmbRunner{events: events} },
		},
	}
}

// requireOrder asserts that the given event prefixes appear in order.
func requireOrder(t *testing.T, events []string, want ...string) {
	t.Helper()
	at := 0
	for _, w := range want {
		found := -1
		for i := at; i < len(events); i++ {
			if strings.Contains(events[i], w) {
				found = i
				break
			}
		}
		require.GreaterOrEqual(t, found, 0, "event %q missing after position %d in %v", w, at, events)
		at = found + 1
	}
}

func loadStateFile(t *testing.T, path string) *state.State {
	t.Helper()
	s, err := state.NewFileStore(path).Load()
	require.NoError(t, err)
	return s
}

func resolveFixture(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "testdata", "profiles", "resolve")
}

// inputHashFor resolves the profile at root and returns the apply input
// hash for its current on-disk content (issue 0106 test helper).
func inputHashFor(t *testing.T, root string, f *facts.Facts) string {
	t.Helper()
	p, err := profile.Load(root, f)
	require.NoError(t, err)
	plan, err := resolve.Resolve(p, f)
	require.NoError(t, err)
	return resolve.InputHash(p, f, plan)
}

// Happy path: detect → load → resolve → ensure → hooks-pre →
// packages/tools/dotfiles → hooks-post in order; a successful apply removes
// the state file so the next run starts from the beginning.
func TestApply_happyPath(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)

	cmd := &ApplyCmd{deps: &fk.deps, Profile: resolveFixture(t), State: statePath, Yes: true}
	require.NoError(t, cmd.Run())

	requireOrder(t, *fk.events,
		"load",
		"resolve",
		"mise:ensure",
		"handover:/fake/mise /fake/mise run --cd "+filepath.Join(dir, "mise", "shared")+" shell:hook-pre-01",
		"packages:absent",
		"mise:run bootstrap",
		"mise:run install",
		"mise:run dotfiles apply",
		"handover:/fake/mise /fake/mise run --cd "+filepath.Join(dir, "mise", "shared")+" shell:hook-post-01",
	)
	requireOrder(t, *fk.events, "mise:run bootstrap")
	require.Contains(t, *fk.events, "packages:absent emacs,nano")
	require.Contains(t, *fk.events, "mise:run dotfiles apply --cd "+filepath.Join(dir, "mise", "dotfiles")+" --yes")

	_, statErr := os.Stat(statePath)
	require.True(t, os.IsNotExist(statErr), "state file must be removed after a successful apply")
}

// A second apply on the same state file refuses instead of queueing
// (contract 11, 0064-D6): the adapter surfaces the session's
// AlreadyRunningError, message intact.
func TestApply_alreadyRunningErrors(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)

	// Hold the sidecar lock the way a first apply would.
	store := state.NewFileStore(statePath)
	ok, err := store.TryLock()
	require.NoError(t, err)
	require.True(t, ok)
	t.Cleanup(func() { _ = store.Unlock() })

	cmd := &ApplyCmd{deps: &fk.deps, Profile: resolveFixture(t), State: statePath, Yes: true}
	err = cmd.Run()
	require.Error(t, err)
	var running *service.AlreadyRunningError
	require.ErrorAs(t, err, &running)
	require.Contains(t, err.Error(), "another apply is already running")
}

// A persisted cursor naming a completed step makes apply skip through it,
// when the stored input hash matches this run (issue 0106): seeded
// "tools" skips hooks-pre/packages/tools (no install, no packages:absent
// events), runs dotfiles, and removes the state file.
func TestApply_resumeSkipsStepsThroughCursor(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)

	root := resolveFixture(t)
	require.NoError(t, state.NewFileStore(statePath).Save(&state.State{
		LastCompleted: "tools",
		InputHash:     inputHashFor(t, root, f),
	}))

	require.NoError(t, (&ApplyCmd{deps: &fk.deps, Profile: root, State: statePath, Yes: true}).Run())

	for _, e := range *fk.events {
		require.NotContains(t, e, "mise:run install", "tools step must be skipped after a tools cursor")
		require.NotContains(t, e, "packages:absent", "packages step must be skipped after a tools cursor")
	}
	require.Contains(t, *fk.events, "mise:run dotfiles apply --cd "+filepath.Join(dir, "mise", "dotfiles")+" --yes")

	_, statErr := os.Stat(statePath)
	require.True(t, os.IsNotExist(statErr), "state file must be removed after the resumed apply completes")
}

// Hook tasks are always generated with mise's interactive = true and always
// routed through the handover seam (issues 0088, 0104): interactivity is the
// task's intrinsic property — a hook may run an interactive command (e.g.
// sudo) — never a function of the driving session's TTY. mise degenerates
// the key to plain execution without a terminal, so piped/CI runs still
// work; they stream instead of being captured.
func TestApply_hookTasksAlwaysInteractive(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)
	require.NoError(t, (&ApplyCmd{deps: &fk.deps, Profile: resolveFixture(t), State: statePath, Yes: true}).Run())
	cfg, err := os.ReadFile(filepath.Join(dir, "mise", "shared", "mise.toml"))
	require.NoError(t, err)
	require.Contains(t, string(cfg), "interactive = true")

	// The tasks ran through the handover seam, never the piped runner.
	require.Contains(t, *fk.events, "handover:/fake/mise /fake/mise run --cd "+
		filepath.Join(dir, "mise", "shared")+" shell:hook-pre-01")
	for _, e := range *fk.events {
		require.NotContains(t, e, "mise:run run", "hook tasks must not run through the piped runner")
	}
}

// The tools/dotfiles steps each get their own config (in their own
// directory) so rewriting them cannot clobber the shared full config: the
// [tasks] hook definitions must survive the whole pipeline, or hooks-post
// would run `mise run` against a config with no tasks.
func TestApply_stepsDoNotClobberSharedMiseConfig(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)

	cmd := &ApplyCmd{deps: &fk.deps, Profile: resolveFixture(t), State: statePath, Yes: true}
	require.NoError(t, cmd.Run())

	shared, err := os.ReadFile(filepath.Join(dir, "mise", "shared", "mise.toml"))
	require.NoError(t, err)
	require.Contains(t, string(shared), `[tasks."shell:hook-post-01"]`, "shared config must keep hook tasks after the pipeline")
	require.Contains(t, string(shared), "[dotfiles]")

	dotfiles, err := os.ReadFile(filepath.Join(dir, "mise", "dotfiles", "mise.toml"))
	require.NoError(t, err)
	require.Contains(t, string(dotfiles), "[dotfiles]")
}

// Apply prints the effective resolved plan (same rendering as `dotdrift plan`)
// to its Out writer before the pipeline runs.
func TestApply_printsPlan(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)

	var buf bytes.Buffer
	cmd := &ApplyCmd{deps: &fk.deps, Profile: resolveFixture(t), State: statePath, Yes: true, Out: &buf}
	require.NoError(t, cmd.Run())

	out := buf.String()
	t.Log(out)
	require.Contains(t, out, "fingerprint:")
	require.Contains(t, out, "packages:")
	require.Contains(t, out, "  - ripgrep")
	require.Contains(t, out, "remove:")
	require.Contains(t, out, "  - emacs")
	require.Contains(t, out, "tools:")
	require.Contains(t, out, "  node: 22")
	require.Contains(t, out, "dotfiles:")
	require.Contains(t, out, "~/.bashrc")

	_, statErr := os.Stat(statePath)
	require.True(t, os.IsNotExist(statErr), "state file must be removed after a successful apply")
}

// Decision D8a (keep + test): apply writes the FULL mise config (tools +
// dotfiles) before the pipeline starts. When apply fails at the first
// pipeline step, the crash snapshot on disk still contains that full config
// and the state file records the failed step.
func TestApply_crashSnapshotKeepsFullMiseConfig(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)
	// Inject a bootstrap failure (packages install now goes through mise
	// bootstrap, not the backend's Present).
	fk.deps.NewMise = func() *mise.Mise {
		m := fakeMise(fk.events)
		m.Run = func(_ string, args ...string) (string, error) {
			for _, a := range args {
				if a == "bootstrap" {
					return "", errors.New("bootstrap boom")
				}
				if a == "--version" {
					return mise.MinMiseVersion + "\n", nil
				}
			}
			return "", nil
		}
		return m
	}

	cmd := &ApplyCmd{deps: &fk.deps, Profile: resolveFixture(t), State: statePath}
	err := cmd.Run()
	require.Error(t, err)
	require.Contains(t, err.Error(), "packages")

	// On failure the cursor stays at the last successful step (hooks-pre runs
	// before packages); the file is NOT removed.
	s := loadStateFile(t, statePath)
	require.Equal(t, "hooks-pre", s.LastCompleted, "cursor must name the last step that succeeded")

	configPath := filepath.Join(dir, "mise", "shared", "mise.toml")
	data, err := os.ReadFile(configPath)
	require.NoError(t, err, "pre-pipeline full mise config must exist after a crash")
	cfg := string(data)
	require.Contains(t, cfg, "[tools]")
	require.Contains(t, cfg, `node = "22"`)
	require.Contains(t, cfg, "[dotfiles]")
	require.Contains(t, cfg, "~/.bashrc")
	require.Contains(t, cfg, `[tasks."shell:hook-pre-01"]`)
	require.Contains(t, cfg, `[tasks."shell:hook-post-01"]`)

	for _, e := range *fk.events {
		require.NotContains(t, e, "mise:run install", "tools step must not run after the packages failure")
	}
}

// --no-hooks suppresses both hooks steps: no mise task runs and the state
// records only packages/tools/dotfiles. Drives the section resolution
// (all sections minus hooks); the flag spellings are covered in
// sections_test.go.
func TestApply_noHooksFlag(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)

	cmd := &ApplyCmd{deps: &fk.deps, Profile: resolveFixture(t), State: statePath, Yes: true,
		onlySections: []string{"packages", "tools", "dotfiles", "mounts", "smb"}}
	require.NoError(t, cmd.Run())

	for _, e := range *fk.events {
		require.NotContains(t, e, "hooks:", "--no-hooks must not run any hook task")
	}

	_, statErr := os.Stat(statePath)
	require.True(t, os.IsNotExist(statErr), "state file must be removed after a successful apply")
}

// --packages runs ONLY the packages step: no tools install, no dotfiles
// apply, no hook tasks.
func TestApply_onlyPackages(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)

	cmd := &ApplyCmd{deps: &fk.deps, Profile: resolveFixture(t), State: statePath, Yes: true,
		onlySections: []string{"packages"}}
	require.NoError(t, cmd.Run())

	requireOrder(t, *fk.events, "packages:absent")
	for _, e := range *fk.events {
		require.NotContains(t, e, "mise:run install", "tools must not run")
		require.NotContains(t, e, "dotfiles apply", "dotfiles must not run")
		require.NotContains(t, e, "hooks:", "hooks must not run")
	}
}

// A positive combination runs exactly those sections: --tools --dotfiles
// installs tools and applies dotfiles, no packages step, no hooks.
func TestApply_onlyToolsAndDotfiles(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)

	cmd := &ApplyCmd{deps: &fk.deps, Profile: resolveFixture(t), State: statePath, Yes: true,
		onlySections: []string{"tools", "dotfiles"}}
	require.NoError(t, cmd.Run())

	requireOrder(t, *fk.events, "mise:run install", "dotfiles apply")
	for _, e := range *fk.events {
		require.NotContains(t, e, "packages:absent", "packages must not run")
		require.NotContains(t, e, "packages:present", "packages must not run")
		require.NotContains(t, e, "hooks:", "hooks must not run")
	}
}

// Section flags drop the mounts machinery too: on the mounts fixture with
// only dotfiles selected, no mount services bootstrap runs and no mount
// destination reaches the system files config. (A [bootstrap.directories]
// section, when present, holds only missing dotfile target parents —
// issues 0151/0154; the service tests pin that with temp dirs.)
func TestApply_sectionFlagsSkipMounts(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)

	cmd := &ApplyCmd{deps: &fk.deps, Profile: mountsFixture(t), State: statePath, Yes: true,
		onlySections: []string{"dotfiles"}}
	require.NoError(t, cmd.Run())

	// The fixture's system-scope unit files still converge via the system
	// dotfiles apply; mount services must not.
	requireOrder(t, *fk.events, "dotfiles apply --cd "+filepath.Join(dir, "mise", "system-edits"))
	for _, e := range *fk.events {
		require.NotContains(t, e, "services", "mounts services must not run")
	}
	cfg, err := os.ReadFile(filepath.Join(dir, "mise", "system-edits", "mise.toml"))
	require.NoError(t, err)
	require.NotContains(t, string(cfg), "/mnt/data", "mount destinations are section-gated out of the system files config")
	require.NotContains(t, string(cfg), "/mnt/backup", "mount destinations are section-gated out of the system files config")
	require.NotContains(t, string(cfg), "state = \"present\"", "no mount destination directory entries remain")
}

// DOTDRIFT_NO_HOOKS=1 suppresses hooks exactly like --no-hooks.
func TestApply_noHooksEnv(t *testing.T) {
	t.Setenv("DOTDRIFT_NO_HOOKS", "1")
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)

	cmd := &ApplyCmd{deps: &fk.deps, Profile: resolveFixture(t), State: statePath, Yes: true}
	require.NoError(t, cmd.Run())

	for _, e := range *fk.events {
		require.NotContains(t, e, "hooks:", "DOTDRIFT_NO_HOOKS=1 must not run any hook task")
	}

	_, statErr := os.Stat(statePath)
	require.True(t, os.IsNotExist(statErr), "state file must be removed after a successful apply")
}

func mountsFixture(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "testdata", "profiles", "mounts")
}

// eventIdx returns the index of the first event containing sub, or -1.
func eventIdx(events []string, sub string) int {
	for i, e := range events {
		if strings.Contains(e, sub) {
			return i
		}
	}
	return -1
}

// A plan with mount entries gains a mounts step constructed after
// dotfiles-system and before smb/hooks-post; it runs mkdir for every
// destination, one daemon-reload, then enable/disable per entry state.
func TestApply_mountsStepConditional(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)

	cmd := &ApplyCmd{deps: &fk.deps, Profile: mountsFixture(t), State: statePath, Yes: true}
	require.NoError(t, cmd.Run())

	requireOrder(t, *fk.events,
		"handover:",       // hooks:pre
		"--only packages", // packages
		"--only files",    // system files + mount destination dirs (issue 0042)
		"--only services", // mounts services
		"--only accounts", // smb accounts (+services)
		"smb:run",         // PostBootstrap testparm
		"handover:",       // hooks:post
	)

	_, statErr := os.Stat(statePath)
	require.True(t, os.IsNotExist(statErr), "state file must be removed after a successful apply")
}

// A plan with smb modules gains an smb step that activates group/users,
// validates config, and ensures the service — after mounts, before
// hooks-post. The missing-password notice goes to the command's Out writer.
func TestApply_smbStepConditional(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)

	var buf bytes.Buffer
	cmd := &ApplyCmd{deps: &fk.deps, Profile: mountsFixture(t), State: statePath, Yes: true, Out: &buf}
	require.NoError(t, cmd.Run())

	// Bootstrap handles group/user/service convergence; PostBootstrap still
	// uses the smbRunner for testparm + smbpasswd.
	requireOrder(t, *fk.events,
		"mise:run bootstrap", // mounts services
		"mise:run bootstrap", // smb accounts+services
		"smb:run",            // PostBootstrap testparm
		"handover:",          // hooks:post
	)

	joined := strings.Join(*fk.events, "\n")
	require.Contains(t, joined, "testparm -s")
	require.Contains(t, joined, "pdbedit -L")

	if eventIdx(*fk.events, "smb:run-interactive") >= 0 {
		require.Contains(t, joined, "smbpasswd -a cri")
	} else {
		require.Contains(t, buf.String(), "samba password missing for cri; run: sudo smbpasswd -a cri")
	}

	_, statErr := os.Stat(statePath)
	require.True(t, os.IsNotExist(statErr), "state file must be removed after a successful apply")
}

// Without mounts/smb aggregates no mounts/smb step is constructed: the
// recorded steps are exactly today's set (S3 byte-equal guard).
func TestApply_noMountsNoSmb_stepsAbsent(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)

	cmd := &ApplyCmd{deps: &fk.deps, Profile: resolveFixture(t), State: statePath, Yes: true}
	require.NoError(t, cmd.Run())

	for _, e := range *fk.events {
		require.NotContains(t, e, "mounts:run", "no mounts step must run for a plan without mounts")
		require.NotContains(t, e, "smb:run", "no smb step must run for a plan without smb")
	}

	_, statErr := os.Stat(statePath)
	require.True(t, os.IsNotExist(statErr), "state file must be removed after a successful apply")
}

// A positional module filter limits the apply: resolvePlan observes a profile
// whose Selected holds only the filtered ids, with excluded modules skipped
// as "module filter" (observed via the resolvePlan seam wrapper). The scope
// fixture selects demo (system) and shell (user); filtering to shell keeps
// demo out of the plan entirely.
func TestApply_moduleFilterLimitsSelection(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)

	// The resolve seam fires twice (adapter display reads + session Start),
	// so the observed selection is a set.
	selectedIDs := map[string]bool{}
	skippedReasons := map[string]string{}
	innerResolve := fk.deps.Resolve
	fk.deps.Resolve = func(p *profile.Profile, ff *facts.Facts) (*resolve.Plan, error) {
		for _, m := range p.Selected {
			selectedIDs[m.ID] = true
		}
		for _, s := range p.Skipped {
			skippedReasons[s.Module.ID] = s.Reason
		}
		return innerResolve(p, ff)
	}

	cmd := &ApplyCmd{deps: &fk.deps,
		Profile: filepath.Join("..", "testdata", "profiles", "scope"),
		State:   statePath,
		Yes:     true,
		Modules: []string{"shell"},
	}
	require.NoError(t, cmd.Run())

	requireOrder(t, *fk.events, "load", "resolve")
	require.Equal(t, map[string]bool{"shell": true}, selectedIDs)
	require.Equal(t, "module filter", skippedReasons["demo"])

	_, statErr := os.Stat(statePath)
	require.True(t, os.IsNotExist(statErr), "state file must be removed after a successful apply")
}

// An unknown module id fails after profile load and before plan resolution:
// Run returns the error and resolvePlan is never called.
func TestApply_moduleFilterUnknownErrors(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)

	cmd := &ApplyCmd{deps: &fk.deps, Profile: resolveFixture(t), State: statePath, Modules: []string{"nope"}}
	err := cmd.Run()
	require.Error(t, err)
	require.Contains(t, err.Error(), "nope")
	require.Contains(t, err.Error(), "shell", "error must list the valid module ids")
	require.NotContains(t, *fk.events, "resolve", "resolve must not run when the filter is invalid")
}

// verboseRecordingBackend records SetVerbose calls while satisfying
// packages.Backend through the embedded recording fake.
type verboseRecordingBackend struct {
	*recordingBackend
	verbose bool
}

func (b *verboseRecordingBackend) SetVerbose(v bool) { b.verbose = v }

// verboseSmbRunner records SetVerbose calls while satisfying smb.Runner
// through the embedded recording fake.
type verboseSmbRunner struct {
	*recordingSmbRunner
	verbose bool
}

func (r *verboseSmbRunner) SetVerbose(v bool) { r.verbose = v }

// stubVerboseDeps builds the session seam from verbose-recording fakes and
// returns them plus the captured mise and the deps, so tests can assert
// where --verbose landed.
func stubVerboseDeps(t *testing.T, f *facts.Facts) (miseCapture **mise.Mise, backend *verboseRecordingBackend, sr *verboseSmbRunner, deps *service.ApplyDeps) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // tools activation fragment (issue 0037)
	events := &[]string{}
	backend = &verboseRecordingBackend{recordingBackend: &recordingBackend{events: events}}
	sr = &verboseSmbRunner{recordingSmbRunner: &recordingSmbRunner{events: events}}

	var captured *mise.Mise
	deps = &service.ApplyDeps{
		Detect:       func() (*facts.Facts, error) { return f, nil },
		NewMise:      func() *mise.Mise { captured = fakeMise(events); return captured },
		PackagesFor:  func(string) packages.Backend { return backend },
		NewSmbRunner: func() smb.Runner { return sr },
	}
	recordHandover(t, events) // hook tasks always handover (0104); never fork the fake
	return &captured, backend, sr, deps
}

// --verbose threads through the session's construction seams: the mise
// bootstrapper's Verbose field is set and every interface runner receives
// SetVerbose(true).
func TestApply_verbosePropagatesToRunners(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	capturedMise, backend, sr, vd := stubVerboseDeps(t, f)

	cmd := &ApplyCmd{deps: vd, Profile: mountsFixture(t), State: statePath, Yes: true, Verbose: true}
	require.NoError(t, cmd.Run())

	require.NotNil(t, *capturedMise)
	require.True(t, (*capturedMise).Verbose, "mise must stream in verbose mode")
	require.True(t, backend.verbose, "packages backend must receive --verbose")
	require.True(t, sr.verbose, "smb runner must receive --verbose")
}

// Without --verbose every runner stays non-verbose (today's behavior).
func TestApply_nonVerboseLeavesRunnersQuiet(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	capturedMise, backend, sr, vd := stubVerboseDeps(t, f)

	cmd := &ApplyCmd{deps: vd, Profile: mountsFixture(t), State: statePath, Yes: true}
	require.NoError(t, cmd.Run())

	require.NotNil(t, *capturedMise)
	require.False(t, (*capturedMise).Verbose, "mise must stay quiet without --verbose")
	require.False(t, backend.verbose, "packages backend must stay quiet without --verbose")
	require.False(t, sr.verbose, "smb runner must stay quiet without --verbose")
}

// --- diff flag ---

func writeCopyProfile(t *testing.T, dir, targetContent, sourceContent string) string {
	t.Helper()
	target := filepath.Join(dir, "live-target")
	require.NoError(t, os.WriteFile(target, []byte(targetContent), 0o644))
	modDir := filepath.Join(dir, "modules", "demo")
	require.NoError(t, os.MkdirAll(filepath.Join(modDir, "files"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(modDir, "files", "config"), []byte(sourceContent), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(modDir, "module.toml"), []byte(`id = "demo"

[dotfiles]
"`+target+`" = { source = "files/config", mode = "copy" }
`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "dotdrift.toml"), []byte("[modules]\ndisable = []\n"), 0o644))
	return target
}

func TestApply_diffFlagShowsDiff(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)
	writeCopyProfile(t, dir, "theme = \"light\"\n", "theme = \"dark\"\n")

	var buf bytes.Buffer
	require.NoError(t, (&ApplyCmd{deps: &fk.deps, Profile: dir, State: statePath, Yes: true, Diff: "internal", Out: &buf}).Run())

	out := buf.String()
	t.Log(out)
	require.Contains(t, out, "[demo]")
	require.Contains(t, out, "---")
	require.Contains(t, out, "+++")
	require.Contains(t, out, "-theme = \"light\"")
	require.Contains(t, out, "+theme = \"dark\"")
}

func TestApply_diffFlagIdenticalFilesNoDiff(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)
	writeCopyProfile(t, dir, "same\n", "same\n")

	var buf bytes.Buffer
	require.NoError(t, (&ApplyCmd{deps: &fk.deps, Profile: dir, State: statePath, Yes: true, Diff: "internal", Out: &buf}).Run())

	out := buf.String()
	require.NotContains(t, out, "---")
	require.NotContains(t, out, "+++")
}

func TestApply_diffFlagExternalTool(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)
	target := writeCopyProfile(t, dir, "old\n", "new\n")

	var buf bytes.Buffer
	require.NoError(t, (&ApplyCmd{deps: &fk.deps, Profile: dir, State: statePath, Yes: true, Diff: "echo", Out: &buf}).Run())

	// echo prints its args (the two file paths), proving the tool was invoked
	// with target and source as arguments.
	out := buf.String()
	require.Contains(t, out, target)
	require.Contains(t, out, filepath.Join(dir, "modules", "demo", "files", "config"))
}

func TestApply_diffFlagExternalToolWithArgs(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)
	writeCopyProfile(t, dir, "old\n", "new\n")

	var buf bytes.Buffer
	// "echo --marker" → echo prints "--marker" then the two file paths,
	// proving the tool spec was split into command + user args.
	require.NoError(t, (&ApplyCmd{deps: &fk.deps, Profile: dir, State: statePath, Yes: true, Diff: "echo --marker", Out: &buf}).Run())
	out := buf.String()
	require.Contains(t, out, "--marker")
}

func TestApply_diffFlagToolNotFoundErrors(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)
	writeCopyProfile(t, dir, "old\n", "new\n")

	var buf bytes.Buffer
	err := (&ApplyCmd{deps: &fk.deps, Profile: dir, State: statePath, Yes: true, Diff: "nonexistent-diff-tool-xyz", Out: &buf}).Run()
	require.Error(t, err)
	require.Contains(t, err.Error(), "'nonexistent-diff-tool-xyz'")
}

// apply --force (issue 0046): the flag reaches the user dotfiles apply as
// --force, so a regular file sitting at a managed symlink target (app-written
// live config) is replaced by the symlink instead of aborting the whole
// pipeline with mise's "refusing to overwrite existing files".
func TestApply_forceFlagReachesDotfilesApply(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)

	cmd := &ApplyCmd{deps: &fk.deps, Profile: resolveFixture(t), State: statePath, Yes: true, Force: true}
	require.NoError(t, cmd.Run())

	var found bool
	for _, e := range *fk.events {
		if strings.Contains(e, "dotfiles apply") {
			found = true
			require.Contains(t, e, "--force", "every dotfiles apply must carry --force: %q", e)
		}
	}
	require.True(t, found, "no dotfiles apply ran: %v", *fk.events)
}

// Default (no --force): argv stays without it — refusal to clobber files mise
// does not own remains the default safety (onboard is the takeover path).
func TestApply_noForceByDefault(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)

	cmd := &ApplyCmd{deps: &fk.deps, Profile: resolveFixture(t), State: statePath, Yes: true}
	require.NoError(t, cmd.Run())

	for _, e := range *fk.events {
		if strings.Contains(e, "dotfiles apply") {
			require.NotContains(t, e, "--force", "no --force without the flag: %q", e)
		}
	}
}

// Layout invariant (issue 0053): mise --cd config discovery walks UP and
// merges any ancestor mise.toml, so no per-step config may have one below
// the state root — a parent full-plan snapshot would smuggle system-scope
// entries into the user dotfiles step (fresh-system EACCES, no sudo, since
// the elevating step never runs).
func TestApply_stepConfigsHaveNoAncestorMiseToml(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)

	cmd := &ApplyCmd{deps: &fk.deps, Profile: scopeFixture(t), State: statePath, Yes: true}
	require.NoError(t, cmd.Run())

	configRoot := filepath.Join(dir, "mise")
	var stepConfigs []string
	entries, err := os.ReadDir(configRoot)
	require.NoError(t, err)
	for _, e := range entries {
		if e.IsDir() {
			if _, err := os.Stat(filepath.Join(configRoot, e.Name(), "mise.toml")); err == nil {
				stepConfigs = append(stepConfigs, e.Name())
			}
		}
	}
	require.NotEmpty(t, stepConfigs, "expected per-step configs under %s", configRoot)
	for _, step := range stepConfigs {
		for ancestor := configRoot; ancestor != dir && ancestor != filepath.Dir(dir); ancestor = filepath.Dir(ancestor) {
			candidate := filepath.Join(ancestor, "mise.toml")
			_, err := os.Stat(candidate)
			require.True(t, os.IsNotExist(err),
				"step config %s/mise.toml must have no ancestor mise.toml, found %s (issue 0053)", step, candidate)
		}
	}
}

// Upgrade path (issue 0173): a <state>/mise/mise.toml left by an older
// dotdrift version is an ancestor of every step config. Apply must remove it.
func TestApply_removesLegacyAncestorMiseToml(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	fk := stubApplyDeps(t, f)

	legacy := filepath.Join(dir, "mise", "mise.toml")
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0o755))
	require.NoError(t, os.WriteFile(legacy, []byte("[dotfiles]\n"), 0o644))

	cmd := &ApplyCmd{deps: &fk.deps, Profile: scopeFixture(t), State: statePath, Yes: true}
	require.NoError(t, cmd.Run())

	_, err := os.Stat(legacy)
	require.True(t, os.IsNotExist(err), "legacy %s must be removed on apply", legacy)
}
