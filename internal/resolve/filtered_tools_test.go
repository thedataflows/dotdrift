package resolve_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/thedataflows/dotdrift/internal/facts"
	"github.com/thedataflows/dotdrift/internal/profile"
	"github.com/thedataflows/dotdrift/internal/resolve"
)

// Filtered tool modules (issue 0167): a module-filtered plan resolves tools
// only for the selected modules. FilteredToolModules names the filtered-out
// modules that still declare tools, so status keeps their conf.d snippets
// managed. Layers merge like Resolve: base, host overlay, user overlay.

var filteredToolsFacts = &facts.Facts{Hostname: "myhost", Username: "cri"}

// skippedProfile builds a profile whose Skipped list holds one module per
// (dir, reason) pair. Module paths point into the base layer.
func skippedProfile(root string, skips ...[2]string) *profile.Profile {
	p := &profile.Profile{Root: root}
	for _, s := range skips {
		p.Skipped = append(p.Skipped, profile.Skip{
			Module: profile.Module{ID: s[0], Path: filepath.Join(root, "modules", s[0])},
			Reason: s[1],
		})
	}
	return p
}

func TestFilteredToolModules_baseTools(t *testing.T) {
	root := t.TempDir()
	writeModule(t, root, "dev", "[tools]\nnode = \"22\"\n")

	got := resolve.FilteredToolModules(skippedProfile(root, [2]string{"dev", profile.FilterReason}), filteredToolsFacts)

	require.Equal(t, []string{"dev"}, got)
}

func TestFilteredToolModules_overlayTools(t *testing.T) {
	root := t.TempDir()
	writeModule(t, root, "hostdev", "")
	writeOverlayModule(t, root, "hosts", "myhost", "hostdev", "[tools]\ngo = \"1.25\"\n")
	writeModule(t, root, "userdev", "")
	writeOverlayModule(t, root, "users", "cri", "userdev", "[tools]\npython = \"3.12\"\n")

	got := resolve.FilteredToolModules(skippedProfile(root,
		[2]string{"hostdev", profile.FilterReason},
		[2]string{"userdev", profile.FilterReason},
	), filteredToolsFacts)

	require.Equal(t, []string{"hostdev", "userdev"}, got, "tools in a host or user overlay count")
}

func TestFilteredToolModules_toollessModuleIsNotListed(t *testing.T) {
	root := t.TempDir()
	writeModule(t, root, "toolless", "id = \"toolless\"\n")

	got := resolve.FilteredToolModules(skippedProfile(root, [2]string{"toolless", profile.FilterReason}), filteredToolsFacts)

	require.Empty(t, got)
}

func TestFilteredToolModules_nonFilterSkipIsNotListed(t *testing.T) {
	root := t.TempDir()
	writeModule(t, root, "offmod", "[tools]\npython = \"3.12\"\n")

	got := resolve.FilteredToolModules(skippedProfile(root, [2]string{"offmod", "disabled"}), filteredToolsFacts)

	require.Empty(t, got, "a disabled module is not active, so the filter does not own its snippet")
}

func TestFilteredToolModules_nilProfile(t *testing.T) {
	require.Empty(t, resolve.FilteredToolModules(nil, filteredToolsFacts))
}

func TestFilteredToolModules_dirNameDiffersFromID(t *testing.T) {
	root := t.TempDir()
	writeModule(t, root, "devdir", "id = \"dev\"\n")
	writeOverlayModule(t, root, "hosts", "myhost", "devdir", "[tools]\ngo = \"1.25\"\n")
	p := &profile.Profile{Root: root, Skipped: []profile.Skip{{
		Module: profile.Module{ID: "dev", Path: filepath.Join(root, "modules", "devdir")},
		Reason: profile.FilterReason,
	}}}

	got := resolve.FilteredToolModules(p, filteredToolsFacts)

	require.Equal(t, []string{"dev"}, got, "layers key on the directory name; the result carries the module ID")
}

func TestFilteredToolModules_brokenLayerIsSkipped(t *testing.T) {
	root := t.TempDir()
	writeModule(t, root, "withbase", "[tools]\nnode = \"22\"\n")
	writeOverlayModule(t, root, "hosts", "myhost", "withbase", "this is [not valid toml")
	writeModule(t, root, "brokenonly", "")
	writeOverlayModule(t, root, "hosts", "myhost", "brokenonly", "this is [not valid toml")

	got := resolve.FilteredToolModules(skippedProfile(root,
		[2]string{"withbase", profile.FilterReason},
		[2]string{"brokenonly", profile.FilterReason},
	), filteredToolsFacts)

	require.Equal(t, []string{"withbase"}, got, "a broken overlay is ignored; valid base tools still count")
}

func TestFilteredToolModules_nilFactsChecksBaseOnly(t *testing.T) {
	root := t.TempDir()
	writeModule(t, root, "dev", "[tools]\nnode = \"22\"\n")
	writeModule(t, root, "hostonly", "")
	writeOverlayModule(t, root, "hosts", "myhost", "hostonly", "[tools]\ngo = \"1.25\"\n")

	got := resolve.FilteredToolModules(skippedProfile(root,
		[2]string{"dev", profile.FilterReason},
		[2]string{"hostonly", profile.FilterReason},
	), nil)

	require.Equal(t, []string{"dev"}, got, "without facts only the base layer is checked")
}
