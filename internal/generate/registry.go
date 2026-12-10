package generate

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/BurntSushi/toml"
)

//go:embed registry.toml
var embeddedRegistry []byte

// OverrideEnvVar overrides the user registry path; used by tests.
const OverrideEnvVar = "DOTDRIFT_GENERATE_REGISTRY"

// Entry is one filesystem preset from the registry.
type Entry struct {
	// Type is the filesystem type key (e.g. "nfs", "ntfs3").
	Type string `toml:"-"`
	// Kind is KindVolume or KindNetwork.
	Kind string `toml:"kind"`
	// Family groups alternative drivers (e.g. "ntfs" for ntfs3/ntfs-3g);
	// empty means the type is its own family. When non-empty it is also
	// the Type= the rendered .mount unit announces — the kernel/mount
	// helper selects the driver at mount time, so the unit names the
	// generic type instead of pinning a driver.
	Family string `toml:"family"`
	// Options is the mount-option preset. The bare tokens "uid" and "gid"
	// are placeholders substituted at render time.
	Options []string `toml:"options"`
	// After lists systemd unit dependencies for the generated mount unit.
	After []string `toml:"after"`
	// Packages are the distro packages the filesystem type needs.
	Packages []string `toml:"packages"`
	// Absent lists distro packages to remove when the type is used (e.g.
	// the ntfs3 preset removes ntfs-3g on kernel >= 7.2, mirroring the
	// legacy script's cleanup).
	Absent []string `toml:"absent"`
}

// Registry is the merged filesystem preset registry: the embedded presets
// plus any user override entries.
type Registry struct {
	entries map[string]Entry
}

// Entry returns the preset for a filesystem type.
func (r *Registry) Entry(typ string) (Entry, bool) {
	e, ok := r.entries[typ]
	return e, ok
}

// Entries returns all presets, sorted by type for deterministic output.
func (r *Registry) Entries() []Entry {
	out := make([]Entry, 0, len(r.entries))
	for _, typ := range slices.Sorted(maps.Keys(r.entries)) {
		out = append(out, r.entries[typ])
	}
	return out
}

// Load loads the embedded registry and merges the user override file
// whole-entry by filesystem type. pathOverride, when given, wins over the
// DOTDRIFT_GENERATE_REGISTRY env var, which wins over the default
// ~/.config/dotdrift/generate.toml. A missing override file is not an
// error; a malformed one is, and the error names its path.
func Load(pathOverride ...string) (*Registry, error) {
	entries, err := parseRegistry(embeddedRegistry, "embedded registry.toml")
	if err != nil {
		return nil, err
	}
	path := overridePath(pathOverride)
	if path == "" {
		return &Registry{entries: entries}, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &Registry{entries: entries}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read registry override %s: %w", path, err)
	}
	over, err := parseRegistry(data, path)
	if err != nil {
		return nil, err
	}
	maps.Copy(entries, over)
	return &Registry{entries: entries}, nil
}

// overridePath resolves the user override file path: explicit argument,
// then the env var, then the XDG config default.
func overridePath(pathOverride []string) string {
	if len(pathOverride) > 0 && pathOverride[0] != "" {
		return pathOverride[0]
	}
	if p := os.Getenv(OverrideEnvVar); p != "" {
		return p
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "dotdrift", "generate.toml")
}

type registryFile struct {
	Filesystems map[string]Entry `toml:"filesystems"`
}

// parseRegistry decodes one registry TOML document; source identifies the
// file (or the embedded blob) in error messages.
func parseRegistry(data []byte, source string) (map[string]Entry, error) {
	var f registryFile
	if err := toml.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse filesystem registry %s: %w", source, err)
	}
	entries := make(map[string]Entry, len(f.Filesystems))
	for typ, e := range f.Filesystems {
		if e.Kind != KindVolume && e.Kind != KindNetwork {
			return nil, fmt.Errorf("parse filesystem registry %s: filesystem %q: kind must be %q or %q, got %q",
				source, typ, KindVolume, KindNetwork, e.Kind)
		}
		e.Type = typ
		entries[typ] = e
	}
	return entries, nil
}
