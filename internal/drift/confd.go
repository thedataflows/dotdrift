package drift

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/thedataflows/dotdrift/internal/mise"
	"github.com/thedataflows/dotdrift/internal/resolve"
)

// CheckConfD lists the files in dir (mise's global conf.d) that the plan
// does not manage, for information (issue 0139). A file is managed when it
// is <id>.toml for a module with tools in the plan, or for an active module
// that the module filter excluded (extraManaged, issue 0167). Everything
// else is Unmanaged — a user file, or a dotdrift snippet whose module is
// not active. Apply never deletes in conf.d (issue 0138), so this list is
// how stale snippets surface. Finding items use ~/... under the current
// user's home directory, or the full absolute path otherwise (issue 0168).
// A missing or unreadable directory lists nothing.
func CheckConfD(plan *resolve.Plan, dir string, extraManaged []string) []Finding {
	if plan == nil || dir == "" {
		return nil
	}
	managed := make(map[string]bool)
	for mod, tools := range plan.Tools.ModuleTools {
		if len(tools) > 0 {
			managed[filepath.Base(mod)+".toml"] = true
		}
	}
	for _, mod := range extraManaged {
		managed[filepath.Base(mod)+".toml"] = true
	}
	entries, err := os.ReadDir(dir) // sorted by file name
	if err != nil {
		return nil
	}
	home, _ := os.UserHomeDir()
	var out []Finding
	for _, e := range entries {
		if e.IsDir() || managed[e.Name()] {
			continue
		}
		full := filepath.Join(dir, e.Name())
		f := Finding{Section: "tools", Item: formatConfDPath(full, home), Status: Unmanaged,
			Detail: "not written by dotdrift"}
		if b, err := os.ReadFile(full); err == nil && mise.HasGeneratedMarker(b) {
			f.Module = strings.TrimSuffix(e.Name(), ".toml")
			f.Detail = "dotdrift snippet, but its module declares no tools in this plan — delete the file to stop its tools from resolving"
		}
		out = append(out, f)
	}
	return out
}

// formatConfDPath displays path as ~/... when it lives inside home, and as a
// clean absolute path otherwise (issue 0168).
func formatConfDPath(path, home string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	} else {
		path = filepath.Clean(path)
	}
	if home == "" {
		return path
	}
	home = filepath.Clean(home)
	sep := string(filepath.Separator)
	if home == sep {
		return path
	}
	if rel, ok := strings.CutPrefix(path, home+sep); ok {
		return "~/" + filepath.ToSlash(rel)
	}
	return path
}
