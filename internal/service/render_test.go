package service

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/thedataflows/dotdrift/internal/drift"
	"github.com/thedataflows/dotdrift/internal/facts"
	"github.com/thedataflows/dotdrift/internal/profile"
	"github.com/thedataflows/dotdrift/internal/state"
)

// Canonical renderer goldens (T-tui-reads): the bytes the cmd renderers
// produced before the move, pinned under testdata/golden and reproduced
// byte for byte by the service renderers (0061-D5/D7).

func TestRender_planReport_golden(t *testing.T) {
	profileDir, err := filepath.Abs(filepath.Join("..", "..", "testdata", "profiles", "resolve"))
	require.NoError(t, err)
	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux"}
	area := NewReadsArea(ReadsDeps{}.WithDefaults())
	r, err := area.Plan(profileDir, nil, f)
	require.NoError(t, err)

	var buf bytes.Buffer
	require.NoError(t, RenderPlanReport(&buf, r, nil))
	requireGoldenSub(t, "plan-report.golden", buf.String(), map[string]string{profileDir: "$PROFILE"})
}

func TestRender_planReport_golden_repoUnderHome(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	t.Setenv("HOME", filepath.Dir(repoRoot))
	TestRender_planReport_golden(t)
}

func TestRender_diff_golden(t *testing.T) {
	dir, plan := diffFixture(t)
	area := NewReadsArea(ReadsDeps{}.WithDefaults())
	entries, err := area.Diff(plan, dir)
	require.NoError(t, err)
	require.NotEmpty(t, entries)

	var buf bytes.Buffer
	require.NoError(t, RenderDiff(&buf, entries, "internal", false))
	requireGoldenSub(t, "diff.golden", buf.String(), map[string]string{dir: "$PROFILE"})
}

func TestRender_statusSummary_golden(t *testing.T) {
	dir := statusFixture(t)
	statePath := filepath.Join(dir, "state.json")
	require.NoError(t, state.NewFileStore(statePath).Save(&state.State{
		LastCompleted: "packages",
		InputHash:     inputHashFor(t, dir),
	}))

	probesFor := func(*facts.Facts) drift.Probes {
		pr := drift.DefaultProbes()
		pr.IsInstalled = func(ctx context.Context, pkg string) (bool, error) { return false, nil }
		pr.ToolCurrent = func(ctx context.Context, tool string) (string, error) { return "", errors.New("no mise") }
		return pr
	}

	area := NewReadsArea(ReadsDeps{
		Detect: func() (*facts.Facts, error) { return testFacts(), nil },
		OtherAccounts: func(string, *facts.Facts) ([]profile.Account, error) {
			return []profile.Account{
				{Name: "alice", Uid: "1000", Home: "/home/alice"},
				{Name: "root", Uid: "0", Home: "/root"},
			}, nil
		},
	}.WithDefaults())
	r, err := area.Status(t.Context(), StatusOpts{ProfilePath: dir, StatePath: statePath, ProbesFor: probesFor})
	require.NoError(t, err)

	var buf bytes.Buffer
	require.NoError(t, RenderStatusHeader(&buf, r))
	RenderStatusNote(&buf, r)
	requireGoldenSub(t, "status-summary.golden", buf.String(), map[string]string{dir: "$PROFILE"})
}

// Issue 0169: canonical text renderers display ~/... for paths under HOME.
func TestRender_shortensHomePaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")

	profDir := filepath.Join(home, "dotfiles")
	statePath := filepath.Join(home, ".local", "state", "dotdrift", "state.json")
	require.NoError(t, os.MkdirAll(filepath.Join(profDir, "modules", "demo"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(profDir, "modules", "demo", "rc"), []byte("new\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(profDir, "modules", "demo", "module.toml"), []byte(
		"id = \"demo\"\n\n[dotfiles]\n\"~/.demorc\" = { source = \"rc\", mode = \"copy\" }\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".demorc"), []byte("old\n"), 0o644))

	f := &facts.Facts{Hostname: "myhost", Username: "cri", OS: "linux", Backend: "paru"}
	area := NewReadsArea(ReadsDeps{
		Detect:        func() (*facts.Facts, error) { return f, nil },
		OtherAccounts: func(string, *facts.Facts) ([]profile.Account, error) { return nil, nil },
	}.WithDefaults())

	pr, err := area.Plan(profDir, nil, f)
	require.NoError(t, err)
	var planBuf bytes.Buffer
	require.NoError(t, RenderPlanReport(&planBuf, pr, nil))
	require.Contains(t, planBuf.String(), "source: ~/dotfiles/modules/demo/rc")
	require.NotContains(t, planBuf.String(), home)

	entries, err := area.Diff(pr.Plan, profDir)
	require.NoError(t, err)
	var diffBuf bytes.Buffer
	require.NoError(t, RenderDiff(&diffBuf, entries, "internal", false))
	require.Contains(t, diffBuf.String(), "[demo] ~/.demorc")
	require.Contains(t, diffBuf.String(), "--- ~/.demorc")
	require.Contains(t, diffBuf.String(), "+++ ~/dotfiles/modules/demo/rc")
	require.NotContains(t, diffBuf.String(), home)

	sr, err := area.Status(t.Context(), StatusOpts{
		ProfilePath: profDir,
		StatePath:   statePath,
		ProbesFor: func(*facts.Facts) drift.Probes {
			p := drift.DefaultProbes()
			p.HomeDir = home
			return p
		},
	})
	require.NoError(t, err)
	var statusBuf bytes.Buffer
	require.NoError(t, RenderStatusHeader(&statusBuf, sr))
	require.Contains(t, statusBuf.String(), "profile: ~/dotfiles")
	require.Contains(t, statusBuf.String(), "state: ~/.local/state/dotdrift/state.json")
	require.Contains(t, statusBuf.String(), "demo: ~/.demorc - content differs")
	require.NotContains(t, statusBuf.String(), home)
}
