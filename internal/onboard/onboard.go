// Package onboard materializes live paths into a module.
package onboard

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/rs/zerolog/log"
	"github.com/thedataflows/dotdrift/internal/drift"
	"github.com/thedataflows/dotdrift/internal/ignore"
	"github.com/thedataflows/dotdrift/internal/mise"
	"github.com/thedataflows/dotdrift/internal/profile"
	"github.com/thedataflows/dotdrift/internal/resolve"
	"github.com/thedataflows/dotdrift/internal/state"
	"github.com/thedataflows/dotdrift/internal/tomlsplice"
)

// Options configures the onboard operation.
type Options struct {
	// Ctx carries cancellation to mise subprocesses; nil means Background.
	Ctx         context.Context
	ProfileRoot string
	Paths       []string
	Module      string
	Mode        string
	Packages    []PackageEntry
	Tools       []string
	Host        bool
	User        bool
	DryRun      bool
	Yes         bool
	Home        string
	Hostname    string
	Username    string
}

// Onboard materializes live paths into a module and applies them.
type Onboard struct {
	Mise mise.Runner
	// Out receives adoption notices (adopted:/would adopt: lines); nil
	// discards them.
	Out io.Writer
}

// PackageEntry is one declared distro package. Description, when set, is
// rendered as a trailing "# <desc>" comment next to the package in
// module.toml — it is cosmetic only; resolve reads back just the bare
// names (the TOML parser ignores comments), so descriptions do not enter
// the data model.
type PackageEntry = profile.PackageEntry

// dotfileEntry is one managed path rendered as an inline TOML table. It is
// profile.Dotfile outright: mergeExisting decodes an existing module.toml
// straight into the data model, and the encoder is profile's. Carrying the
// edit fields (in addition to Source/Mode) means re-onboarding a module
// whose module.toml has hand-written edit entries round-trips them instead
// of dropping them.
type dotfileEntry = profile.Dotfile

// moduleConfig is the shape written to module.toml. It is rendered by
// hand (encodeModuleTOML) rather than a TOML encoder so dotfiles become
// inline tables and packages can carry description comments.
type moduleConfig struct {
	Packages packagesConfig
	Tools    map[string]string
	Dotfiles map[string]dotfileEntry
}

type packagesConfig struct {
	Present []PackageEntry
}

// Run copies the live paths into the module, writes module.toml, and applies.
func (o *Onboard) Run(opts Options) error {
	if len(opts.Paths) == 0 {
		return fmt.Errorf("no paths provided")
	}

	home := opts.Home
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("home dir: %w", err)
		}
	}

	expanded := make([]string, len(opts.Paths))
	for i, p := range opts.Paths {
		expanded[i] = expandPath(p, home)
	}
	profRoot, err := filepath.Abs(opts.ProfileRoot)
	if err != nil {
		profRoot = opts.ProfileRoot
	}

	// onboard brings EXTERNAL live paths into the profile. A path already
	// inside a module layer of the profile is rejected (issue 0056,
	// amending 0017): registering it is a hand-edit of that module.toml,
	// or it rides the orphan sweep of any live-path onboard. No silent
	// --module/--host/--user override — the flags always mean what they say.
	var live []string
	for _, p := range expanded {
		if layerDir, _, ok := moduleLayerPath(profRoot, p); ok {
			return fmt.Errorf("onboard: %s is already inside module %q (%s) — onboard adopts live paths only; declare it in that module.toml directly", p, filepath.Base(layerDir), layerLabel(profRoot, layerDir))
		}
		if containsPath(profRoot, p) {
			return fmt.Errorf("onboard: %s is inside the profile but not a module file under modules/<module>[/hosts|users]/home|system; onboard takes live paths", p)
		}
		live = append(live, p)
	}

	// --module is mandatory (issue 0055): the module name is always
	// explicit, never inferred from a path.
	module := opts.Module
	if module == "" {
		return fmt.Errorf("onboard: --module is required (module directory name)")
	}

	mode := opts.Mode
	if mode == "" {
		mode = "symlink"
	}

	// Target layers: which module directories this run writes. No flag
	// means base; --host/--user select their overlay(s); both together
	// onboard into BOTH layers.
	var targets []string
	switch {
	case opts.Host && opts.User:
		if opts.Hostname == "" {
			return fmt.Errorf("hostname required for host overlay")
		}
		if opts.Username == "" {
			return fmt.Errorf("username required for user overlay")
		}
		targets = []string{
			filepath.Join(profRoot, "hosts", opts.Hostname, "modules", module),
			filepath.Join(profRoot, "users", opts.Username, "modules", module),
		}
	case opts.Host:
		if opts.Hostname == "" {
			return fmt.Errorf("hostname required for host overlay")
		}
		targets = []string{filepath.Join(profRoot, "hosts", opts.Hostname, "modules", module)}
	case opts.User:
		if opts.Username == "" {
			return fmt.Errorf("username required for user overlay")
		}
		targets = []string{filepath.Join(profRoot, "users", opts.Username, "modules", module)}
	default:
		targets = []string{filepath.Join(profRoot, "modules", module)}
	}

	// Claims: every [dotfiles] target the module already declares in any
	// of its layers (base, this host, this user) bounds the adoption
	// chain — a base symlink-each entry keeps a stray overlay file from
	// collapsing into a giant ancestor unit (issue 0017).
	moduleLayers := []drift.ModuleLayer{
		{Dir: module, Layer: "base", Path: filepath.Join(profRoot, "modules", module)},
	}
	if opts.Hostname != "" {
		moduleLayers = append(moduleLayers, drift.ModuleLayer{
			Dir: module, Layer: "host", Owner: opts.Hostname, Path: filepath.Join(profRoot, "hosts", opts.Hostname, "modules", module),
		})
	}
	if opts.Username != "" {
		moduleLayers = append(moduleLayers, drift.ModuleLayer{
			Dir: module, Layer: "user", Owner: opts.Username, Path: filepath.Join(profRoot, "users", opts.Username, "modules", module),
		})
	}
	declared := map[string]bool{}
	for _, layer := range moduleLayers {
		for t := range readExistingDotfiles(layer.Path) {
			declared[t] = true
		}
	}

	out := o.Out
	if out == nil {
		out = io.Discard
	}
	notice := func(dry bool, a adoption, label string) string {
		if dry {
			return fmt.Sprintf("would adopt: %s (%s) [%s]", a.Target, a.Rel, label)
		}
		return fmt.Sprintf("adopted: %s (%s) [%s]", a.Target, a.Rel, label)
	}

	// Process each target layer: copy the live paths, run the adoption
	// sweep, merge module.toml. entries are layer-local (sources are
	// relative to that layer's dir); the LAST target (highest
	// precedence) feeds the mise config below.
	var lastEntries map[string]dotfileEntry
	var lastDir string
	for _, moduleDir := range targets {
		label := layerLabel(profRoot, moduleDir)
		entries := make(map[string]dotfileEntry)
		for _, p := range live {
			target, source, err := mapPath(p, home, moduleDir)
			if err != nil {
				return err
			}
			if !opts.DryRun {
				// Re-onboarding refreshes the module copy from the live path: a
				// directory is replaced wholesale so deleted files disappear, a
				// file is overwritten in place. There is no conflict error —
				// onboard snapshots live state, so updating is the default.
				if _, err := os.Stat(source); err == nil {
					if err := os.RemoveAll(source); err != nil {
						return fmt.Errorf("replace %s: %w", source, err)
					}
				}
				if err := copyPath(p, source); err != nil {
					return fmt.Errorf("copy %s: %w", p, err)
				}
			}
			relSource, _ := filepath.Rel(moduleDir, source)
			entries[target] = dotfileEntry{Source: filepath.ToSlash(relSource), Mode: mode}
		}

		// References: the same declaration-based set status orphans use,
		// plus this run's copies in THIS layer.
		refs := drift.ReferencedPaths(moduleLayers)
		// A run entry overriding a declared target strands the old source
		// in every view: un-reference it so the orphan scan adopts it.
		for _, layer := range moduleLayers {
			layerDeclared := readExistingDotfiles(layer.Path)
			for target, e := range entries {
				old, ok := layerDeclared[target]
				if !ok || old.Source == "" || old.Source == e.Source {
					continue
				}
				unmarkTree(filepath.Join(layer.Path, filepath.FromSlash(old.Source)), refs)
			}
		}
		for _, e := range entries {
			markSourceTree(filepath.Join(moduleDir, filepath.FromSlash(e.Source)), refs)
		}

		// Then the orphan scan of the module dir.
		claims := map[string]bool{}
		for t := range declared {
			claims[t] = true
		}
		for t := range entries {
			claims[t] = true
		}
		adoptions := planAdoptions(profRoot, moduleDir, refs, claims)
		if opts.DryRun {
			for _, a := range adoptions {
				fmt.Fprintln(out, notice(true, a, label))
			}
			continue
		}
		for _, a := range adoptions {
			// The live counterpart, when present, wins over the stale module
			// copy: onboard snapshots live state, so the forced takeover apply
			// below stays lossless. A live path resolving to the module source
			// itself (already-deployed symlink) is skipped, not copied onto
			// itself. Unreadable live paths (e.g. root-owned system files)
			// drop just this adoption with a warning, not the whole run.
			src := filepath.Join(moduleDir, filepath.FromSlash(a.Rel))
			if livePath := liveTargetPath(a.Target, home); livePath != "" {
				if err := snapshotLive(livePath, src); err != nil {
					log.Warn().Err(err).Str("orphan", a.Rel).Msg("onboard: skip orphan adoption")
					continue
				}
			}
			entries[a.Target] = dotfileEntry{Source: a.Rel, Mode: mode}
			fmt.Fprintln(out, notice(false, a, label))
		}

		cfg := moduleConfig{
			Packages: packagesConfig{Present: opts.Packages},
			Tools:    toolsMap(opts.Tools),
			Dotfiles: entries,
		}
		if err := mergeModuleTOML(moduleDir, cfg); err != nil {
			return err
		}
		lastEntries = entries
		lastDir = moduleDir
	}
	if opts.DryRun {
		return nil
	}

	if o.Mise == nil {
		return fmt.Errorf("no mise runner configured")
	}

	configPath, err := writeMiseConfig(opts.ProfileRoot, lastDir, lastEntries)
	if err != nil {
		return err
	}
	ctx := opts.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if err := o.Mise.EnsureAndInstall(ctx, configPath); err != nil {
		return fmt.Errorf("mise install: %w", err)
	}
	// Onboard just copied the live paths into the module, so takeover is
	// lossless and forced: mise otherwise refuses to overwrite the
	// still-present live files.
	if err := o.Mise.DotfilesApply(ctx, configPath, opts.Yes, true); err != nil {
		return fmt.Errorf("mise dotfiles apply: %w", err)
	}
	return nil
}

// adoption is one orphan claimed as a [dotfiles] entry: Rel is the
// module-dir-relative source (slash-separated), Target the live path it
// manages.
type adoption struct {
	Rel    string
	Target string
}

// planAdoptions finds the orphans of a module dir — files nothing
// references (module.toml excluded) — and maps each to the entry it
// should become. A directory whose entire content is orphaned collapses
// to ONE whole-dir entry (what onboarding that directory would produce);
// the candidate chain walks from the topmost fully-orphan ancestor down.
// A DIR unit never claims a target occupied by (or nesting with) a
// declared claim and never claims a shared namespace root — claims merge
// across ALL of the module's layers, so a base symlink-each entry keeps
// a stray overlay file from collapsing into ~/.config (issue 0017). A
// FILE unit is blocked only by an exact target duplicate: a stray file
// under another entry's subtree is still adoptable under its own path.
// Only home/ and system/ paths invert back to a live target; module-root
// files (hook scripts, notes) have none and are left for status to
// report. Targets are claimed incrementally so adopted units never
// duplicate or nest each other; ponytail: a target another MODULE
// already claims is not checked here — resolve fails loudly on
// cross-module target conflicts instead.
func planAdoptions(profileRoot, moduleDir string, referenced, claimed map[string]bool) []adoption {
	// ponytail: shared namespace roots a dir unit must never claim, even
	// with no declarations bounding the chain; upgrade path is
	// configurability if real profiles ever need it.
	blockedDirs := map[string]bool{
		"~": true, "~/.config": true, "~/.local": true, "~/.cache": true,
		"/": true, "/etc": true, "/usr": true, "/var": true, "/opt": true,
	}

	type counts struct{ total, orph int }
	dirs := map[string]*counts{}
	var orphans []string
	ign := ignore.New(profileRoot)
	_ = filepath.WalkDir(moduleDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // absent/unreadable module dir: nothing to adopt
		}
		if d.IsDir() {
			if path != moduleDir && ign.Match(path, true) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == "module.toml" || ignore.IsIgnoreFile(d.Name()) || ign.Match(path, false) {
			return nil
		}
		rel, rerr := filepath.Rel(moduleDir, path)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		orphan := !referenced[path]
		parts := strings.Split(rel, "/")
		for i := 1; i < len(parts); i++ {
			dir := strings.Join(parts[:i], "/")
			c := dirs[dir]
			if c == nil {
				c = &counts{}
				dirs[dir] = c
			}
			c.total++
			if orphan {
				c.orph++
			}
		}
		if orphan {
			orphans = append(orphans, rel)
		}
		return nil
	})
	sort.Strings(orphans)

	nests := func(target string) bool {
		for t := range claimed {
			if t == target || strings.HasPrefix(t, target+"/") || strings.HasPrefix(target, t+"/") {
				return true
			}
		}
		return false
	}
	claimDir := func(rel string) (adoption, bool) {
		target, ok := invertTarget(rel)
		if !ok || blockedDirs[target] || nests(target) {
			return adoption{}, false
		}
		claimed[target] = true
		return adoption{Rel: rel, Target: target}, true
	}
	claimFile := func(rel string) (adoption, bool) {
		target, ok := invertTarget(rel)
		if !ok || claimed[target] {
			return adoption{}, false
		}
		claimed[target] = true
		return adoption{Rel: rel, Target: target}, true
	}

	var list []adoption
	seen := map[string]bool{}
	for _, f := range orphans {
		parts := strings.Split(f, "/")
		handled := false
		for i := 1; i < len(parts); i++ {
			dir := strings.Join(parts[:i], "/")
			if seen[dir] {
				handled = true // covered by an earlier dir unit
				break
			}
			if c := dirs[dir]; c != nil && c.total == c.orph {
				if u, ok := claimDir(dir); ok {
					list = append(list, u)
					seen[dir] = true
					handled = true
					break
				}
			}
		}
		if !handled {
			if u, ok := claimFile(f); ok {
				list = append(list, u)
				seen[f] = true
			}
		}
	}
	return list
}

// moduleLayerPath reports whether p is a file inside a module layer
// directory of the profile (modules/<module>/...,
// hosts/<h>/modules/<module>/..., users/<u>/modules/<module>/...),
// returning that layer directory and the
// path relative to it (slash-separated, possibly empty for the module
// dir itself).
func moduleLayerPath(profRoot, p string) (layerDir, rel string, ok bool) {
	r, err := filepath.Rel(profRoot, p)
	if err != nil || r == "." || strings.HasPrefix(r, "..") {
		return "", "", false
	}
	parts := strings.Split(filepath.ToSlash(r), "/")
	switch {
	case len(parts) >= 2 && parts[0] == "modules":
		return filepath.Join(profRoot, "modules", parts[1]), strings.Join(parts[2:], "/"), true
	case len(parts) >= 4 && (parts[0] == "hosts" || parts[0] == "users") && parts[2] == "modules":
		return filepath.Join(profRoot, filepath.FromSlash(strings.Join(parts[:4], "/"))), strings.Join(parts[4:], "/"), true
	default:
		return "", "", false
	}
}

// layerLabel names which module.toml a module directory belongs to:
// "base", "hosts/<hostname>", or "users/<username>" — the same headings
// the status orphans section groups by.
func layerLabel(profRoot, moduleDir string) string {
	r, err := filepath.Rel(profRoot, moduleDir)
	if err != nil {
		return "base"
	}
	parts := strings.Split(filepath.ToSlash(r), "/")
	if len(parts) >= 2 && (parts[0] == "hosts" || parts[0] == "users") {
		return parts[0] + "/" + parts[1]
	}
	return "base"
}

// containsPath reports whether path is under dir.
func containsPath(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// unmarkTree drops src, or every file in its subtree, from the reference
// set (an overridden declaration's old source is stranded).
func unmarkTree(src string, referenced map[string]bool) {
	if !isDirPath(src) {
		delete(referenced, src)
		return
	}
	_ = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			delete(referenced, path)
		}
		return nil
	})
}

func isDirPath(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// markSourceTree marks src, or — when src is a directory — every file in
// its subtree, as referenced.
func markSourceTree(src string, referenced map[string]bool) {
	info, err := os.Stat(src)
	if err != nil || !info.IsDir() {
		referenced[src] = true // missing/plain file: the exact path is the reference
		return
	}
	_ = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			referenced[path] = true
		}
		return nil
	})
}

// invertTarget maps a module-dir-relative source back to the live path it
// manages — the inverse of mapPath. Only home/ and system/ are invertible.
func invertTarget(rel string) (string, bool) {
	switch {
	case rel == "home":
		return "~", true
	case strings.HasPrefix(rel, "home/"):
		return "~/" + strings.TrimPrefix(rel, "home/"), true
	case rel == "system":
		return "/", true
	case strings.HasPrefix(rel, "system/"):
		return "/" + strings.TrimPrefix(rel, "system/"), true
	default:
		return "", false
	}
}

// liveTargetPath expands an entry target to its live filesystem path.
func liveTargetPath(target, home string) string {
	switch {
	case target == "~":
		return home
	case strings.HasPrefix(target, "~/"):
		return filepath.Join(home, strings.TrimPrefix(target, "~/"))
	case strings.HasPrefix(target, "/"):
		return target
	default:
		return ""
	}
}

// snapshotLive refreshes the module source from its live counterpart. No
// counterpart: the module copy stands. A counterpart resolving to the
// source itself (an already-deployed symlink): skipped, never copied onto
// itself.
func snapshotLive(live, src string) error {
	ls, lerr := os.Stat(live) // follows symlinks
	if lerr != nil {
		return nil
	}
	if ss, serr := os.Stat(src); serr == nil && os.SameFile(ls, ss) {
		return nil
	}
	if err := os.RemoveAll(src); err != nil {
		return err
	}
	return copyPath(live, src)
}

// readExistingDotfiles decodes the module's current module.toml entries.
// A missing or undecodable file yields nil — mergeModuleTOML re-decodes
// and surfaces decode errors loudly.
func readExistingDotfiles(moduleDir string) map[string]dotfileEntry {
	path := filepath.Join(moduleDir, "module.toml")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var pc profile.ModuleConfig
	if err := profile.DecodeModuleTOML(path, data, &pc); err != nil {
		return nil
	}
	out := make(map[string]dotfileEntry, len(pc.Dotfiles))
	for k, v := range pc.Dotfiles {
		out[k] = v
	}
	return out
}

// expandPath resolves an onboard path to an absolute filesystem path. "~"
// and "~/..." are home-relative, and so is any bare relative path: ".bashrc"
// means the same as "~/.bashrc" (matching the convention hand-authored
// modules use), which keeps the materialized module.toml source relative
// (home/...) instead of leaking an absolute CWD path under system/.
func expandPath(p, home string) string {
	switch {
	case p == "~":
		return home
	case strings.HasPrefix(p, "~/"):
		return filepath.Join(home, p[2:])
	case filepath.IsAbs(p):
		return p
	default:
		return filepath.Join(home, p)
	}
}

func mapPath(p, home, moduleDir string) (target, source string, err error) {
	rel, err := filepath.Rel(home, p)
	if err == nil && !strings.HasPrefix(rel, "..") {
		target = "~" + string(os.PathSeparator) + rel
		source = filepath.Join(moduleDir, "home", rel)
		return target, source, nil
	}
	if !filepath.IsAbs(p) {
		p, err = filepath.Abs(p)
		if err != nil {
			return "", "", err
		}
	}
	target = p
	source = filepath.Join(moduleDir, "system", strings.TrimPrefix(p, string(os.PathSeparator)))
	return target, source, nil
}

// copyPath copies src to dst preserving file modes. Ownership is not
// preserved: copied files are owned by the current user.
func copyPath(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return copyDir(src, dst, info.Mode())
	}
	return copyFile(src, dst, info.Mode())
}

func copyDir(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(dst, mode); err != nil {
		return err
	}
	// MkdirAll applies mode only to newly created dirs; enforce it.
	if err := os.Chmod(dst, mode); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		s := filepath.Join(src, e.Name())
		d := filepath.Join(dst, e.Name())
		if e.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(s)
			if err != nil {
				return err
			}
			if err := os.Symlink(target, d); err != nil {
				return err
			}
			continue
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if info.IsDir() {
			if err := copyDir(s, d, info.Mode()); err != nil {
				return err
			}
			continue
		}
		if err := copyFile(s, d, info.Mode()); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	// umask may have stripped bits at creation; enforce the source mode.
	return os.Chmod(dst, mode)
}

// mergeModuleTOML writes cfg into the module's module.toml, merging with an
// existing file instead of overwriting it. The managed sections ([packages],
// [tools], [dotfiles]) are regenerated from merged values; every other
// section (scope, when, hooks, mounts, smb, id) passes through verbatim.
// [packages]/[tools] are regenerated only when this run declares new ones, so
// an existing package's description comment survives a re-onboard that only
// adds a path.
func mergeModuleTOML(moduleDir string, cfg moduleConfig) error {
	if err := os.MkdirAll(moduleDir, 0o755); err != nil {
		return fmt.Errorf("create module dir: %w", err)
	}
	path := filepath.Join(moduleDir, "module.toml")
	existing, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		return os.WriteFile(path, []byte(encodeModuleTOML(cfg)), 0o644)
	}
	out, err := mergeExisting(path, string(existing), cfg)
	if err != nil {
		return err
	}
	// The splice keeps a missing final newline; the write boundary adds it (0176).
	if out != "" && !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	return os.WriteFile(path, []byte(out), 0o644)
}

// mergeExisting folds cfg into an existing module.toml's text. It decodes the
// existing managed values (for union), then splices the regenerated managed
// families back into the file through tomlsplice — untouched sections keep
// their exact bytes (0065-D1; the splicer generalized out of onboard).
func mergeExisting(path, existing string, cfg moduleConfig) (string, error) {
	var pc profile.ModuleConfig
	if err := profile.DecodeModuleTOML(path, []byte(existing), &pc); err != nil {
		return "", err
	}

	// Dotfiles: union; this run's entries override source/mode. All fields
	// (including edit-entry line/block/comment/template) are copied so
	// hand-written edit entries round-trip a re-onboard instead of being
	// silently dropped to zero values.
	dotfiles := make(map[string]dotfileEntry, len(pc.Dotfiles)+len(cfg.Dotfiles))
	for k, v := range pc.Dotfiles {
		dotfiles[k] = v
	}
	for k, v := range cfg.Dotfiles {
		dotfiles[k] = v
	}

	repl := map[string]string{
		profile.FamilyDotfiles: profile.EncodeDotfilesSection(dotfiles),
	}
	// Packages/tools: regenerate only when this run declares new ones.
	if len(cfg.Packages.Present) > 0 {
		repl[profile.FamilyPackages] = profile.EncodePackagesSection(
			mergePackages(pc.Packages.Present, cfg.Packages.Present), pc.Packages.Absent)
	}
	if len(cfg.Tools) > 0 {
		repl[profile.FamilyTools] = profile.EncodeToolsSection(mergeTools(pc.Tools, cfg.Tools))
	}
	return tomlsplice.Splice(existing, repl), nil
}

// encodeModuleTOML renders a fresh module config (no existing file) as the
// managed sections, via profile's per-section encoders. Package order is
// preserved.
func encodeModuleTOML(cfg moduleConfig) string {
	var blocks []string
	if len(cfg.Packages.Present) > 0 {
		blocks = append(blocks, profile.EncodePackagesSection(cfg.Packages.Present, nil))
	}
	if len(cfg.Tools) > 0 {
		blocks = append(blocks, profile.EncodeToolsSection(cfg.Tools))
	}
	if len(cfg.Dotfiles) > 0 {
		blocks = append(blocks, profile.EncodeDotfilesSection(cfg.Dotfiles))
	}
	// Each block already ends with a newline; a single extra newline
	// separates them (the established blank-line style).
	return strings.Join(blocks, "\n")
}

// mergePackages unions this run's package entries with the existing
// declarations: existing names keep their position, this run's entry
// (with its description) overrides.
func mergePackages(existing []string, new []PackageEntry) []PackageEntry {
	idx := make(map[string]int)
	var out []PackageEntry
	for _, name := range existing {
		if _, ok := idx[name]; ok {
			continue
		}
		idx[name] = len(out)
		out = append(out, PackageEntry{Name: name})
	}
	for _, p := range new {
		if i, ok := idx[p.Name]; ok {
			out[i] = p // override description, keep existing position
		} else {
			idx[p.Name] = len(out)
			out = append(out, p)
		}
	}
	return out
}

func mergeTools(existing, new map[string]string) map[string]string {
	out := make(map[string]string, len(existing)+len(new))
	for k, v := range existing {
		out[k] = v
	}
	for k, v := range new {
		out[k] = v
	}
	return out
}

// writeMiseConfig generates the onboard mise config under the profile's XDG
// state directory (alongside apply's config) so the profile directory stays
// free of runtime state. Dotfile sources are absolute because mise resolves
// them against the config's directory.
func writeMiseConfig(profileRoot, moduleDir string, entries map[string]dotfileEntry) (string, error) {
	absModule, err := filepath.Abs(moduleDir)
	if err != nil {
		absModule = moduleDir
	}

	targets := make([]string, 0, len(entries))
	for target := range entries {
		targets = append(targets, target)
	}
	sort.Strings(targets)

	plan := &resolve.Plan{
		Dotfiles: resolve.DotfilesStep{Entries: make([]resolve.DotfileEntry, 0, len(entries))},
	}
	for _, target := range targets {
		e := entries[target]
		plan.Dotfiles.Entries = append(plan.Dotfiles.Entries, resolve.DotfileEntry{
			Target: target,
			Source: filepath.Join(absModule, e.Source),
			Mode:   e.Mode,
		})
	}
	cfg, err := mise.GenerateConfig(plan)
	if err != nil {
		return "", err
	}

	configPath := filepath.Join(filepath.Dir(state.ProfileStatePath(profileRoot)), "onboard", "mise.toml")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(configPath, []byte(cfg), 0o644); err != nil {
		return "", err
	}
	return configPath, nil
}

func toolsMap(tools []string) map[string]string {
	if len(tools) == 0 {
		return nil
	}
	out := make(map[string]string, len(tools))
	for _, t := range tools {
		parts := strings.SplitN(t, "=", 2)
		if len(parts) == 2 {
			out[parts[0]] = parts[1]
		} else {
			out[t] = "latest"
		}
	}
	return out
}

// ParsePackages parses --packages values into entries. kong splits the flag
// value on commas (its default), so each element is already one entry by
// the time it reaches here; an entry is either a bare package name
// ("ripgrep", "aur/foo") or name="description". Because kong splits on
// commas unconditionally, a description must not itself contain a comma —
// use a comma-free wording. (Hand-authored module.toml files are not so
// constrained, since their descriptions sit inside the quoted array entry.)
func ParsePackages(values []string) ([]PackageEntry, error) {
	var out []PackageEntry
	for _, v := range values {
		entry, ok, err := parsePackageEntry(v)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, entry)
		}
	}
	return out, nil
}

func parsePackageEntry(s string) (PackageEntry, bool, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return PackageEntry{}, false, nil
	}
	name, rest, hasDesc := strings.Cut(s, "=")
	name = strings.TrimSpace(name)
	if name == "" {
		return PackageEntry{}, false, fmt.Errorf("empty package name in %q", s)
	}
	if !hasDesc {
		return PackageEntry{Name: name}, true, nil
	}
	desc := strings.TrimSpace(rest)
	if len(desc) >= 2 && desc[0] == '"' && desc[len(desc)-1] == '"' {
		desc = desc[1 : len(desc)-1]
	}
	return PackageEntry{Name: name, Description: desc}, true, nil
}
