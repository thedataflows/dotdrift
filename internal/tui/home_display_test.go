package tui

import (
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"
	"github.com/thedataflows/dotdrift/internal/drift"
	"github.com/thedataflows/dotdrift/internal/service"
)

// Issue 0169: TUI views shorten paths under HOME to ~/... in headers,
// Profile rows, Status detail diffs, Restore dialog rows, and file picker.
func TestTUI_shortensHomePaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	profRoot := filepath.Join(home, "dotfiles")
	statePath := filepath.Join(home, ".local", "state", "dotdrift", "state.json")
	zshrc := filepath.Join(home, ".zshrc")
	zshSrc := filepath.Join(profRoot, "modules", "shell", "zshrc")

	c := NewCompositor(&stubReads{}, profRoot, nil)
	c, _ = cstep(c, tea.WindowSizeMsg{Width: 120, Height: 30})

	// Header shortens the profile root.
	hdr := ansiRe.ReplaceAllString(c.headerView(), "")
	require.Contains(t, hdr, "~/dotfiles")
	require.NotContains(t, hdr, home)

	// Profile view shortens profile and state paths.
	c.switchView(viewProfile)
	c.profile.pending = false
	c.profile.read = &service.ProfileRead{
		ProfilePath: profRoot,
		StatePath:   statePath,
	}
	profFrame := ansiRe.ReplaceAllString(c.profileBody(100), "")
	require.Contains(t, profFrame, "~/dotfiles")
	require.Contains(t, profFrame, "~/.local/state/dotdrift/state.json")
	require.NotContains(t, profFrame, home)

	// Status detail matches tilde finding item against expanded DiffEntry.Target
	// and renders tilde diff headers.
	c.switchView(viewStatus)
	c.status.pending = false
	c.status.read = &service.StatusRead{
		ProfilePath: profRoot,
		ProfileRoot: profRoot,
		Findings: []drift.Finding{
			{Section: "dotfiles", Item: "~/.zshrc", Status: drift.Drift, Detail: "content differs", Module: "shell"},
		},
	}
	c.status.diffs = []service.DiffEntry{
		{Module: "shell", Target: zshrc, Source: zshSrc, TargetContent: "old\n", SourceContent: "new\n"},
	}
	c.status.clamp(c.statusRows())
	detail := ansiRe.ReplaceAllString(c.statusDetail(80, 20), "")
	require.Contains(t, detail, "[shell] ~/.zshrc")
	require.Contains(t, detail, "+++ ~/dotfiles/modules/shell/zshrc")
	require.NotContains(t, detail, home)

	// Restore dialog shortens target display.
	rd := newRestoreDialog(nil, profRoot, nil)
	rd.gens = map[string][]string{zshrc: {"g1"}}
	label := rd.pickLabel(service.RestorePlanItem{Target: zshrc, Label: "modules/shell/backups/g1", Gen: "g1"}, true)
	require.Contains(t, label, "~/.zshrc")
	require.NotContains(t, label, home)

	// File picker cwd header shortens home paths.
	sub := filepath.Join(home, "sub")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	p := newFilePicker(newTheme(false), kindDirs, sub, func(string) string { return "" })
	p.cd(sub)
	pv := ansiRe.ReplaceAllString(p.view(80, 24), "")
	require.Contains(t, pv, "~/sub")
	require.NotContains(t, pv, home)
}
