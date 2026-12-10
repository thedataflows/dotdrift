// Package resolve merges profile layers into an execution plan.
package resolve

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/rs/zerolog/log"
	"github.com/thedataflows/dotdrift/internal/facts"
	"github.com/thedataflows/dotdrift/internal/ignore"
	"github.com/thedataflows/dotdrift/internal/profile"
)

// Plan is the resolved, side-effect-free execution plan for a profile.
type Plan struct {
	Packages PackagesStep
	Tools    ToolsStep
	Secrets  map[string]profile.Secret
	Dotfiles DotfilesStep
	Hooks    HooksStep
	Mounts   MountsStep
	Smb      SmbStep
	Systemd  SystemdStep
	Services ServicesStep
}

// PackagesStep lists packages that should be present or removed from the system.
type PackagesStep struct {
	Install []string
	Remove  []string
	// PresentModules maps each install package to the module IDs that declare
	// it present. Status attribution only; not convergence-relevant.
	PresentModules map[string][]string
	// AbsentModules maps each remove package to the module IDs that declare
	// it absent.
	AbsentModules map[string][]string
}

// ToolsStep lists required tool versions.
type ToolsStep struct {
	Versions map[string]string
	// ToolModules maps each tool name to the module IDs that declare it.
	ToolModules map[string][]string
	// ModuleTools maps each module ID to its own tools (layers merged
	// base → host → user for that module), so the tools step can write
	// one global conf.d snippet per module (issue 0137).
	ModuleTools map[string]map[string]string
}

// DotfilesStep lists managed dotfile entries.
type DotfilesStep struct {
	Entries []DotfileEntry
}

// DotfileEntry is a single resolved dotfile target.
type DotfileEntry struct {
	Target string
	Source string
	Mode   string
	// Edit-entry fields (empty for whole-file entries). See profile.Dotfile.
	Line     string
	Block    string
	Comment  string
	Template string
	// EditSource is the resolved source path of a mode = "edit" entry —
	// the file whose contents were inlined into Block at resolve time
	// (Source is cleared downstream). Kept so status can attribute the
	// authored file to this entry (orphan scan) instead of flagging it.
	EditSource string
	// Exclude lists slash-separated relative paths under a directory Source
	// skipped due to .ignore files (including .ignore files themselves).
	Exclude []string
	Module     string
	Layer      string
	Scope      string
}

// IsEdit reports whether the entry is a partial edit (line/block/template-edit)
// rather than a whole-file entry. Mirrors profile.Dotfile.IsEdit.
func (e DotfileEntry) IsEdit() bool {
	return e.Line != "" || e.Block != "" || e.Template != ""
}

// HooksStep lists the pre/post apply hook commands aggregated across all
// selected modules. Hooks are ordered sequences: per module the layers
// append base → host → user, and modules aggregate in selection order.
type HooksStep struct {
	Pre  []profile.HookCommand
	Post []profile.HookCommand
}

// appendHooks appends hook commands and sets Module on each command.
func appendHooks(dst []profile.HookCommand, module string, lists ...[]profile.HookCommand) []profile.HookCommand {
	for _, list := range lists {
		for _, c := range list {
			c.Module = module
			dst = append(dst, c)
		}
	}
	return dst
}

type layerConfig struct {
	name string
	path string
	cfg  profile.ModuleConfig
}

type dotfileWinner struct {
	layer string
	path  string
	df    profile.Dotfile
}

// Resolve builds a Plan by merging base, host, and user overlays for each
// selected module. Precedence is user > host > base.
func Resolve(p *profile.Profile, f *facts.Facts) (*Plan, error) {
	if p == nil {
		return nil, fmt.Errorf("profile is nil")
	}
	if f == nil {
		f = &facts.Facts{}
	}

	plan := &Plan{
		Packages: PackagesStep{},
		Tools:    ToolsStep{Versions: make(map[string]string), ModuleTools: make(map[string]map[string]string)},
		Secrets:  make(map[string]profile.Secret),
		Dotfiles: DotfilesStep{},
	}

	if len(p.Selected) > 0 {
		if f.Hostname == "" {
			return nil, fmt.Errorf("resolve: hostname fact is empty (required to locate host overlays)")
		}
		if f.Username == "" {
			return nil, fmt.Errorf("resolve: username fact is empty (required to locate user overlays)")
		}
	}

	pkgSet := make(map[string]struct{})
	presentIn := make(map[string][]string)
	absentIn := make(map[string][]string)
	toolIn := make(map[string][]string)
	for _, m := range p.Selected {
		// Layer paths derive from the profile root and the module directory
		// name, never from m.Path: for an overlay-only module (ADR-0001) the
		// representative path points into hosts/<h>/modules/<dir> or
		// users/<u>/modules/<dir>, so going up two levels would not reach the
		// profile root. Overlays key on the directory name, not the declared
		// id. An absent layer is an empty layerConfig: loadModuleConfig
		// returns a zero config for a missing module.toml.
		dir := filepath.Base(m.Path)

		// Scope comes from the representative config m.Config (base-preferred
		// by discovery order); overlay scope declarations are ignored. Scope
		// is module-level and validated for every selected module — an
		// unknown value must never pass silently, even for a module with no
		// dotfiles.
		scope := m.Config.ScopeOrDefault()
		if scope != profile.ScopeUser && scope != profile.ScopeSystem {
			return nil, fmt.Errorf("module %s: unknown scope %q (valid: user, system)", m.ID, m.Config.Scope)
		}

		basePath, hostPath, userPath := layerPaths(p.Root, f, dir)
		baseCfg, err := loadModuleConfig(basePath)
		if err != nil {
			return nil, fmt.Errorf("module %s: base layer %s: %w", m.ID, basePath, err)
		}
		base := layerConfig{name: "base", path: basePath, cfg: baseCfg}
		hostCfg, err := loadModuleConfig(hostPath)
		if err != nil {
			return nil, fmt.Errorf("module %s: host overlay %s: %w", m.ID, hostPath, err)
		}
		host := layerConfig{name: "host", path: hostPath, cfg: hostCfg}
		userCfg, err := loadModuleConfig(userPath)
		if err != nil {
			return nil, fmt.Errorf("module %s: user overlay %s: %w", m.ID, userPath, err)
		}
		user := layerConfig{name: "user", path: userPath, cfg: userCfg}

		for _, layer := range []layerConfig{base, host, user} {
			if err := validatePackages(m.ID, layer); err != nil {
				return nil, err
			}
		}
		install, remove := mergePackages(base.cfg.Packages, host.cfg.Packages, user.cfg.Packages)
		for _, pkg := range install {
			pkgSet[pkg] = struct{}{}
			presentIn[pkg] = append(presentIn[pkg], m.ID)
		}
		for _, pkg := range remove {
			absentIn[pkg] = append(absentIn[pkg], m.ID)
		}
		plan.Packages.Remove = append(plan.Packages.Remove, remove...)
		sort.Strings(plan.Packages.Remove)

		merged := mergeTools(base.cfg.Tools, host.cfg.Tools, user.cfg.Tools)
		if len(merged) > 0 {
			plan.Tools.ModuleTools[m.ID] = merged
		}
		for k, v := range merged {
			plan.Tools.Versions[k] = v
			toolIn[k] = append(toolIn[k], m.ID)
		}

		// Secrets merge like tools: unioned by logical name, nearer layer
		// (user > host > base) replacing a same-name entry (issue 0044).
		for k, v := range mergeSecrets(base.cfg.Secrets, host.cfg.Secrets, user.cfg.Secrets) {
			plan.Secrets[k] = v
		}

		entries, err := mergeDotfiles(p.Root, base, host, user, scope)
		if err != nil {
			return nil, err
		}
		plan.Dotfiles.Entries = append(plan.Dotfiles.Entries, entries...)

		plan.Hooks.Pre = appendHooks(plan.Hooks.Pre, dir, base.cfg.Hooks.Pre, host.cfg.Hooks.Pre, user.cfg.Hooks.Pre)
		plan.Hooks.Post = appendHooks(plan.Hooks.Post, dir, base.cfg.Hooks.Post, host.cfg.Hooks.Post, user.cfg.Hooks.Post)

		// Mounts and smb artifacts land in root-owned paths (systemd unit
		// dirs, /etc/samba), so they require system scope; a user-scope
		// module declaring them fails here rather than inside mise.
		if scope != profile.ScopeSystem && (len(base.cfg.Mounts)+len(host.cfg.Mounts)+len(user.cfg.Mounts) > 0 ||
			hasSmbContent(base.cfg.Smb) || hasSmbContent(host.cfg.Smb) || hasSmbContent(user.cfg.Smb)) {
			return nil, fmt.Errorf("module %s: mounts/smb require scope = \"system\" (got %q)", m.ID, scope)
		}

		mounts, err := mergeMounts(base, host, user, dir, scope)
		if err != nil {
			return nil, err
		}
		plan.Mounts.Entries = append(plan.Mounts.Entries, mounts...)

		smb, contributed, err := mergeSmb(base, host, user, dir)
		if err != nil {
			return nil, err
		}
		if contributed {
			plan.Smb.Modules = append(plan.Smb.Modules, SmbModuleSpec{Module: dir, Spec: smb})
		}

		units, err := mergeSystemd(base, host, user, m.ID, scope)
		if err != nil {
			return nil, err
		}
		plan.Systemd.Units = append(plan.Systemd.Units, units...)

		svcs, err := mergeServices(base, host, user, m.ID, scope)
		if err != nil {
			return nil, err
		}
		plan.Services.Entries = append(plan.Services.Entries, svcs...)
	}

	if err := checkPackageConflicts(presentIn, absentIn); err != nil {
		return nil, err
	}

	if err := checkDotfileConflicts(plan.Dotfiles.Entries); err != nil {
		return nil, err
	}

	if err := checkAbsoluteSources(plan.Dotfiles.Entries); err != nil {
		return nil, err
	}

	for pkg := range pkgSet {
		plan.Packages.Install = append(plan.Packages.Install, pkg)
	}
	sort.Strings(plan.Packages.Install)
	sortEntries(plan.Dotfiles.Entries)
	sortMountEntries(plan.Mounts.Entries)
	sortSmbModules(plan.Smb.Modules)
	sortSystemdUnits(plan.Systemd.Units)
	sortServiceEntries(plan.Services.Entries)
	if err := checkServiceSystemdConflicts(plan.Services.Entries, plan.Systemd.Units); err != nil {
		return nil, err
	}

	// Module attribution for status/drift display (not convergence-relevant).
	plan.Packages.PresentModules = presentIn
	plan.Packages.AbsentModules = absentIn
	plan.Tools.ToolModules = toolIn

	return plan, nil
}

// layerPaths returns the base, host overlay, and user overlay directories of
// the module directory dir. An overlay path is "" when f lacks the hostname
// or username that locates it.
func layerPaths(root string, f *facts.Facts, dir string) (base, host, user string) {
	base = filepath.Join(root, "modules", dir)
	if f != nil && f.Hostname != "" {
		host = filepath.Join(root, "hosts", f.Hostname, "modules", dir)
	}
	if f != nil && f.Username != "" {
		user = filepath.Join(root, "users", f.Username, "modules", dir)
	}
	return base, host, user
}

// FilteredToolModules returns the IDs of filtered-out modules whose base,
// host, or user layer declares tools. Filtered-out modules are still active,
// so status keeps their conf.d snippets managed. Best effort: a layer that
// cannot be read or decoded is skipped (issue 0167).
func FilteredToolModules(p *profile.Profile, f *facts.Facts) []string {
	if p == nil || p.Root == "" {
		return nil
	}
	var out []string
	for _, s := range p.Skipped {
		if s.Reason != profile.FilterReason {
			continue
		}
		base, host, user := layerPaths(p.Root, f, filepath.Base(s.Module.Path))
		for _, layer := range []string{base, host, user} {
			if layer == "" {
				continue
			}
			cfg, err := loadModuleConfig(layer)
			if err == nil && len(cfg.Tools) > 0 {
				out = append(out, s.Module.ID)
				break
			}
		}
	}
	return out
}

// Fingerprint returns a stable, human-readable string that identifies the
// current selection and the facts that produced it.
func Fingerprint(p *profile.Profile, f *facts.Facts) string {
	if p == nil {
		return ""
	}
	if f == nil {
		f = &facts.Facts{}
	}

	var b strings.Builder

	ids := make([]string, len(p.Selected))
	for i, m := range p.Selected {
		ids[i] = m.ID
	}
	sort.Strings(ids)
	fmt.Fprintf(&b, "selected=%s\n", strings.Join(ids, ","))

	disable := append([]string{}, p.Config.Modules.Disable...)
	sort.Strings(disable)
	fmt.Fprintf(&b, "disable=%s\n", strings.Join(disable, ","))

	fmt.Fprintf(&b, "hostname=%s\n", f.Hostname)
	fmt.Fprintf(&b, "username=%s\n", f.Username)
	fmt.Fprintf(&b, "os=%s\n", f.OS)
	fmt.Fprintf(&b, "kernel=%s\n", f.Kernel)
	fmt.Fprintf(&b, "gpu=%s\n", f.GPU)
	fmt.Fprintf(&b, "backend=%s\n", f.Backend)

	return b.String()
}

// InputHash identifies the exact input one apply run converges: the
// selection fingerprint, the resolved plan, and the bytes of every
// dotfile source file (issue 0106). A resume cursor stored with one hash
// is invalid under another. An unreadable source hashes as its error
// text, so a fault can cause a full re-run, never a wrong skip.
func InputHash(p *profile.Profile, f *facts.Facts, plan *Plan) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\n", Fingerprint(p, f))
	if plan != nil {
		if data, err := json.Marshal(plan); err == nil {
			h.Write(data)
		}
		entries := append([]DotfileEntry{}, plan.Dotfiles.Entries...)
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].Target != entries[j].Target {
				return entries[i].Target < entries[j].Target
			}
			return entries[i].Source < entries[j].Source
		})
		for _, e := range entries {
			for _, src := range []string{e.Source, e.EditSource} {
				if src != "" {
					hashSource(h, src, e.Exclude)
				}
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// hashSource folds one source file (or directory tree, walked in name
// order) into h.
func hashSource(h hash.Hash, src string, exclude []string) {
	info, err := os.Stat(src)
	if err != nil {
		fmt.Fprintf(h, "\n%s: %v", src, err)
		return
	}
	if !info.IsDir() {
		hashFile(h, src)
		return
	}
	_ = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path != src {
			if rel, rerr := filepath.Rel(src, path); rerr == nil {
				relSlash := filepath.ToSlash(rel)
				if ignore.IsIgnoreFile(d.Name()) || ignore.IsExcluded(relSlash, exclude) {
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
			}
		}
		if !d.IsDir() {
			hashFile(h, path)
		}
		return nil
	})
}

func hashFile(h hash.Hash, path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(h, "\n%s: %v", path, err)
		return
	}
	fmt.Fprintf(h, "\n%s:", path)
	h.Write(data)
}

func loadModuleConfig(modulePath string) (profile.ModuleConfig, error) {
	var cfg profile.ModuleConfig
	path := filepath.Join(modulePath, "module.toml")
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	if err := profile.DecodeModuleTOMLFile(path, &cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// validatePackages rejects a package entry that is not one word. A
// multi-word entry (a description pasted where a name belongs) otherwise
// reaches mise verbatim and fails there as an opaque package-hook error
// with no pointer to the config that declared it (issue 0152).
func validatePackages(moduleID string, layer layerConfig) error {
	for _, list := range [][]string{layer.cfg.Packages.Present, layer.cfg.Packages.Absent} {
		for _, pkg := range list {
			if len(strings.Fields(pkg)) != 1 {
				return fmt.Errorf("module %s: %s layer %s: invalid package name %q: a package name is one word, with no spaces", moduleID, layer.name, filepath.Join(layer.path, "module.toml"), pkg)
			}
		}
	}
	return nil
}

func mergePackages(base, host, user profile.Packages) (present []string, absent []string) {
	// pkgState records the final declaration for each package: true = present, false = absent.
	// Higher layers win because they are applied last.
	pkgState := make(map[string]bool)
	for _, p := range []profile.Packages{base, host, user} {
		for _, pkg := range p.Present {
			pkgState[pkg] = true
		}
		for _, pkg := range p.Absent {
			pkgState[pkg] = false
		}
	}

	for pkg, isPresent := range pkgState {
		if isPresent {
			present = append(present, pkg)
		} else {
			absent = append(absent, pkg)
		}
	}
	sort.Strings(present)
	sort.Strings(absent)
	return present, absent
}

func mergeTools(base, host, user map[string]string) map[string]string {
	result := make(map[string]string)
	for k, v := range base {
		result[k] = v
	}
	for k, v := range host {
		result[k] = v
	}
	for k, v := range user {
		result[k] = v
	}
	return result
}

// mergeSecrets unions secret declarations across layers with the same
// nearer-wins-per-name semantics as tools (issue 0044).
func mergeSecrets(base, host, user map[string]profile.Secret) map[string]profile.Secret {
	result := make(map[string]profile.Secret)
	for k, v := range base {
		result[k] = v
	}
	for k, v := range host {
		result[k] = v
	}
	for k, v := range user {
		result[k] = v
	}
	return result
}

// validDotfileModes is dotdrift's dotfile mode vocabulary (see
// docs/product/profile-layout.md) — exactly mise's mode vocabulary, so modes
// pass through to the generated mise.toml unchanged. Unknown or empty modes
// are resolve-time errors: mise silently ignores entries whose mode it does
// not recognize (exit 0, no file created), so anything outside this set would
// no-op without a loud failure.
var validDotfileModes = map[string]bool{
	"symlink":      true,
	"symlink-each": true,
	"copy":         true,
	"template":     true,
}

// SplitEditTarget splits an edit-entry key into file path and edit id at the
// last slash: "~/.zshrc/activate" → ("~/.zshrc", "activate"). No slash →
// ("", key); validation reports it. The map key for an edit entry is the full
// "<file-path>/<edit-id>" string, so per-key winner merging is already by
// (file, id) — this helper is for validation and drift, not for merging.
func SplitEditTarget(key string) (file, id string) {
	if i := strings.LastIndex(key, "/"); i >= 0 {
		return key[:i], key[i+1:]
	}
	return "", key
}

// editIDRe bounds the edit-id segment of an edit-entry key. mise's marker
// delimiters embed the id verbatim, so a narrow charset avoids ambiguous or
// injective markers.
var editIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// validateEditEntry checks an edit entry's fields and target shape, in order.
// Errors use the existing "module %s: dotfile %q: …" style. The target must
// already be the full "<file-path>/<edit-id>" key.
func validateEditEntry(moduleID, target string, df profile.Dotfile) error {
	file, id := SplitEditTarget(target)
	switch {
	case df.Mode != "":
		return fmt.Errorf("module %s: dotfile %q: edit entry must not set mode (line/block/template already make it an edit)", moduleID, target)
	case df.Line != "" && df.Block != "":
		return fmt.Errorf("module %s: dotfile %q: set only one of line or block", moduleID, target)
	case df.Template != "" && df.Source == "":
		return fmt.Errorf("module %s: dotfile %q: template edit requires source", moduleID, target)
	case df.Template != "" && (df.Line != "" || df.Block != ""):
		return fmt.Errorf("module %s: dotfile %q: template edit must not set line or block", moduleID, target)
	case df.Comment != "" && df.Block == "":
		return fmt.Errorf("module %s: dotfile %q: comment only applies to block edits", moduleID, target)
	case file == "" || file == "~" || file == "/":
		return fmt.Errorf("module %s: dotfile %q: edit target must be <file-path>/<edit-id> (e.g. \"~/.zshrc/activate\")", moduleID, target)
	case !editIDRe.MatchString(id):
		return fmt.Errorf("module %s: dotfile %q: edit id %q must match [A-Za-z0-9._-]+", moduleID, target, id)
	}
	return nil
}

// checkEditTargetNotDir catches the common mistake of using the file path
// directly as the edit-entry key: the last slash consumes the filename, so the
// "file" part is the parent directory. If that directory exists on disk, mise
// would fail with an opaque read error; fail here naming the cause and the fix.
// The check is best-effort: targets that don't exist yet (first apply) skip it.
func checkEditTargetNotDir(moduleID, target string) error {
	file, _ := SplitEditTarget(target)
	expanded := file
	if strings.HasPrefix(file, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			expanded = filepath.Join(home, file[2:])
		}
	} else if file == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			expanded = home
		}
	}
	info, err := os.Stat(expanded)
	if err != nil || !info.IsDir() {
		return nil // not a directory (or doesn't exist yet) — not our problem
	}
	return fmt.Errorf("module %s: dotfile %q: edit target file %q is a directory — the key splits at the last slash (<file-path>/<edit-id>), so the filename became the edit-id; append an edit-id suffix, e.g. %q",
		moduleID, target, expanded, target+"/<edit-id>")
}

func mergeDotfiles(profileRoot string, base, host, user layerConfig, scope string) ([]DotfileEntry, error) {
	moduleID := filepath.Base(base.path)
	for _, target := range sortedDotfileKeys(base.cfg.Dotfiles) {
		df := base.cfg.Dotfiles[target]
		if df.Defaults != nil {
			if *df.Defaults {
				return nil, fmt.Errorf("module %s: dotfile %q: defaults = true applies only to host or user layers, not base", moduleID, target)
			}
			log.Warn().Str("module", moduleID).Str("target", target).Msg("defaults = false has no effect in a base module")
		}
	}

	chains := make(map[string][]dotfileWinner)
	for target, df := range base.cfg.Dotfiles {
		chains[target] = []dotfileWinner{{layer: "base", path: base.path, df: df}}
	}
	for target, df := range host.cfg.Dotfiles {
		w := dotfileWinner{layer: "host", path: host.path, df: df}
		if df.Defaults != nil && *df.Defaults {
			chains[target] = append(chains[target], w)
		} else {
			chains[target] = []dotfileWinner{w}
		}
	}
	for target, df := range user.cfg.Dotfiles {
		w := dotfileWinner{layer: "user", path: user.path, df: df}
		if df.Defaults != nil && *df.Defaults {
			chains[target] = append(chains[target], w)
		} else {
			chains[target] = []dotfileWinner{w}
		}
	}

	entries := make([]DotfileEntry, 0, len(chains))
	ign := ignore.New(profileRoot)
	for target, chain := range chains {
		if len(chain) == 1 {
			e, err := resolveDotfileWinner(target, chain[0], moduleID, base, host, user, scope, false)
			if err != nil {
				return nil, err
			}
			if !e.IsEdit() && e.Source != "" {
				if info, serr := os.Stat(e.Source); serr == nil && info.IsDir() {
					excl, xerr := ignore.CollectExcludes(profileRoot, e.Source)
					if xerr != nil {
						return nil, fmt.Errorf("module %s: dotfile %q: scan ignore rules for %q: %w", moduleID, target, e.Source, xerr)
					}
					e.Exclude = excl
				}
			}
			entries = append(entries, e)
			continue
		}
		layered := make([]DotfileEntry, 0, len(chain))
		for _, w := range chain {
			e, err := resolveDotfileWinner(target, w, moduleID, base, host, user, scope, true)
			if err != nil {
				return nil, err
			}
			layered = append(layered, e)
		}
		merged, err := expandLayeredDotfiles(ign, moduleID, target, layered)
		if err != nil {
			return nil, err
		}
		entries = append(entries, merged...)
	}
	return entries, nil
}

func sortedDotfileKeys(m map[string]profile.Dotfile) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func resolveDotfileWinner(target string, winner dotfileWinner, moduleID string, base, host, user layerConfig, scope string, ownLayerOnly bool) (DotfileEntry, error) {
	df := winner.df
	// mode = "edit" is a dotdrift convenience: read the source file's raw
	// contents and use them as an inline block (no template rendering).
	// Translated away here so everything downstream — validate, emit, drift,
	// plan — sees a normal block edit. Unlike source+template (which mise
	// renders at apply time), this reads at resolve time because mise has no
	// raw-source block form — source alone is a whole-file entry.
	// editSource keeps the resolved path of a mode = "edit" entry's
	// source (contents inlined into Block below).
	var editSource string
	if df.Mode == "edit" {
		if df.Source == "" {
			return DotfileEntry{}, fmt.Errorf("module %s: dotfile %q: mode = \"edit\" requires source", moduleID, target)
		}
		if df.Line != "" || df.Block != "" || df.Template != "" {
			return DotfileEntry{}, fmt.Errorf("module %s: dotfile %q: mode = \"edit\" is exclusive with line/block/template", moduleID, target)
		}
		editSrc, err := resolveSource(winner, moduleID, base, host, user, ownLayerOnly)
		if err != nil {
			return DotfileEntry{}, err
		}
		data, err := os.ReadFile(editSrc)
		if err != nil {
			return DotfileEntry{}, fmt.Errorf("module %s: dotfile %q: read edit source %q: %w", moduleID, target, editSrc, err)
		}
		df.Block = string(data)
		df.Source = ""
		df.Mode = ""
		editSource = editSrc
	}
	if df.IsEdit() {
		if err := validateEditEntry(moduleID, target, df); err != nil {
			return DotfileEntry{}, err
		}
		// Guard against the common mistake of using the file path directly
		// as the key: the last slash consumes the filename, leaving a
		// directory as the file part. mise would fail with an opaque
		// read error; fail here naming the cause and the fix.
		if err := checkEditTargetNotDir(moduleID, target); err != nil {
			return DotfileEntry{}, err
		}
	} else {
		if !validDotfileModes[df.Mode] {
			return DotfileEntry{}, fmt.Errorf("module %s: dotfile %q: unknown mode %q (valid: symlink, symlink-each, copy, template)", moduleID, target, df.Mode)
		}
		if df.Source == "" {
			return DotfileEntry{}, fmt.Errorf("module %s: dotfile %q: whole-file entry requires source", moduleID, target)
		}
	}
	// Source is resolved for whole-file entries and template edits; inline
	// line/block edits have no on-disk source. A mode = "edit" entry keeps
	// its consumed source path in EditSource for attribution (orphan scan).
	var source string
	if df.Source != "" {
		var err error
		source, err = resolveSource(winner, moduleID, base, host, user, ownLayerOnly)
		if err != nil {
			return DotfileEntry{}, err
		}
	}
	return DotfileEntry{
		Target:     target,
		Source:     source,
		Mode:       df.Mode,
		Line:       df.Line,
		Block:      df.Block,
		Comment:    df.Comment,
		Template:   df.Template,
		EditSource: editSource,
		Module:     moduleID,
		Layer:      winner.layer,
		Scope:      scope,
	}, nil
}

// expandLayeredDotfiles merges a defaults = true chain (lower layer first,
// higher layer on top). Directory entries expand per relative file path so
// lower-layer files survive while higher-layer files override matching paths.
func expandLayeredDotfiles(ign *ignore.Matcher, moduleID, target string, layered []DotfileEntry) ([]DotfileEntry, error) {
	var dirCount int
	for _, e := range layered {
		if e.IsEdit() || e.Source == "" {
			continue
		}
		info, err := os.Stat(e.Source)
		if err == nil && info.IsDir() {
			dirCount++
		}
	}
	if dirCount == 0 {
		return []DotfileEntry{layered[len(layered)-1]}, nil
	}
	if dirCount != len(layered) {
		return nil, fmt.Errorf("module %s: dotfile %q: defaults = true cannot merge directory and non-directory sources", moduleID, target)
	}
	byRel := make(map[string]DotfileEntry)
	baseTarget := strings.TrimRight(target, "/")
	for _, e := range layered {
		if e.Mode == "symlink" {
			return nil, fmt.Errorf("module %s: dotfile %q: defaults = true cannot merge whole-directory mode \"symlink\"; use \"symlink-each\", \"copy\", or \"template\"", moduleID, target)
		}
		fileMode := e.Mode
		if fileMode == "symlink-each" {
			fileMode = "symlink"
		}
		err := filepath.WalkDir(e.Source, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if path != e.Source {
				if ignore.IsIgnoreFile(d.Name()) {
					return nil
				}
				if ign.Match(path, d.IsDir()) {
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
			}
			if d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(e.Source, path)
			if err != nil {
				return err
			}
			relSlash := filepath.ToSlash(rel)
			byRel[relSlash] = DotfileEntry{
				Target: baseTarget + "/" + relSlash,
				Source: path,
				Mode:   fileMode,
				Module: e.Module,
				Layer:  e.Layer,
				Scope:  e.Scope,
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("module %s: dotfile %q: walk source %q: %w", moduleID, target, e.Source, err)
		}
	}
	rels := make([]string, 0, len(byRel))
	for r := range byRel {
		rels = append(rels, r)
	}
	sort.Strings(rels)
	out := make([]DotfileEntry, 0, len(rels))
	for _, r := range rels {
		out = append(out, byRel[r])
	}
	return out, nil
}

// resolveSource locates a dotfile source. An absolute source is used as-is,
// and verified by checkAbsoluteSources once the full plan is known (so
// chained entries whose source is another entry's target still resolve).
// A relative source must not escape the module directory (including ..
// segments that step out and back in). A host or user declaration searches
// only its own layer (and user over host) and never falls back to base; a
// broken symlink or permission-denied error stops immediately.
func resolveSource(winner dotfileWinner, moduleID string, base, host, user layerConfig, ownLayerOnly bool) (string, error) {
	rel := winner.df.Source
	if filepath.IsAbs(rel) {
		return rel, nil
	}
	if escapesModuleDir(rel) {
		return "", fmt.Errorf("module %s: dotfile source %q escapes the module directory", moduleID, rel)
	}
	var search []layerConfig
	if ownLayerOnly {
		switch winner.layer {
		case "user":
			search = []layerConfig{user}
		case "host":
			search = []layerConfig{host}
		default:
			search = []layerConfig{base}
		}
	} else {
		switch winner.layer {
		case "user":
			search = []layerConfig{user}
		case "host":
			search = []layerConfig{user, host}
		default:
			search = []layerConfig{user, host, base}
		}
	}
	for _, layer := range search {
		if layer.path == "" {
			continue
		}
		abs := filepath.Join(layer.path, rel)
		contained, err := filepath.Rel(layer.path, abs)
		if err != nil || contained == ".." || strings.HasPrefix(contained, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("module %s: dotfile source %q escapes the module directory", moduleID, rel)
		}
		if _, lerr := os.Lstat(abs); lerr != nil {
			if os.IsNotExist(lerr) {
				continue
			}
			return "", fmt.Errorf("module %s: dotfile source %q in %s layer (%s): %w", moduleID, rel, layer.name, abs, lerr)
		}
		if err := checkSourceAccessible(abs, true); err != nil {
			return "", fmt.Errorf("module %s: dotfile source %q in %s layer (%s): %w", moduleID, rel, layer.name, abs, err)
		}
		return abs, nil
	}
	if winner.layer == "host" || winner.layer == "user" {
		return "", fmt.Errorf("module %s: dotfile source %q not found in %s layer", moduleID, rel, winner.layer)
	}
	return "", fmt.Errorf("module %s: dotfile source %q not found in any layer", moduleID, rel)
}

// escapesModuleDir reports whether any .. segment in rel steps above the
// module root, even if later segments descend back into the same directory.
func escapesModuleDir(rel string) bool {
	depth := 0
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		switch part {
		case "", ".":
		case "..":
			depth--
			if depth < 0 {
				return true
			}
		default:
			depth++
		}
	}
	return false
}

func checkSourceAccessible(path string, checkRead bool) error {
	if _, err := os.Stat(path); err != nil {
		return err
	}
	if checkRead {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_ = f.Close()
	}
	return nil
}

// checkAbsoluteSources verifies every entry's on-disk source exists and is
// accessible unless another whole-file entry in the plan produces that path
// (chained system files, issue 0158).
func checkAbsoluteSources(entries []DotfileEntry) error {
	home, _ := os.UserHomeDir()
	expand := func(t string) string {
		if strings.HasPrefix(t, "~/") && home != "" {
			return filepath.Join(home, t[2:])
		}
		return t
	}
	type tgt struct{ raw, exp string }
	var targets []tgt
	for _, e := range entries {
		if !e.IsEdit() {
			targets = append(targets, tgt{raw: e.Target, exp: strings.TrimRight(expand(e.Target), "/")})
		}
	}
	for _, e := range entries {
		if e.Source == "" || !filepath.IsAbs(e.Source) {
			continue
		}
		produced := false
		for _, tg := range targets {
			if tg.raw == e.Target {
				continue
			}
			if e.Source == tg.exp || strings.HasPrefix(e.Source, tg.exp+"/") {
				produced = true
				break
			}
		}
		if produced {
			continue
		}
		if err := checkSourceAccessible(e.Source, e.Scope != profile.ScopeSystem); err != nil {
			return fmt.Errorf("module %s: dotfile %q: source %q: %w", e.Module, e.Target, e.Source, err)
		}
	}
	return nil
}

// checkDotfileConflicts rejects a dotfile target claimed by more than one
// module. Two modules writing the same target would emit a duplicate-key
// mise.toml that mise refuses to parse; failing here names both modules and
// the target instead of letting mise surface an opaque parse error.
func checkDotfileConflicts(entries []DotfileEntry) error {
	claimants := make(map[string][]string)
	for _, e := range entries {
		claimants[e.Target] = append(claimants[e.Target], e.Module)
	}
	var conflicts []string
	for target, mods := range claimants {
		if len(mods) < 2 {
			continue
		}
		sort.Strings(mods)
		conflicts = append(conflicts, fmt.Sprintf("%q claimed by modules [%s]",
			target, strings.Join(mods, ", ")))
	}
	// An edit entry (line/block/template) on a file that another module also
	// claims as a whole-file target is a conflict: mise refuses to edit
	// through a managed symlink at apply. Fail at resolve naming both modules.
	whole := make(map[string]string) // whole-file target → module
	for _, e := range entries {
		if !e.IsEdit() {
			whole[e.Target] = e.Module
		}
	}
	for _, e := range entries {
		if !e.IsEdit() {
			continue
		}
		file, _ := SplitEditTarget(e.Target)
		if mod, ok := whole[file]; ok {
			conflicts = append(conflicts, fmt.Sprintf("edit %q (module %s) targets file %q claimed as whole-file by module %s",
				e.Target, e.Module, file, mod))
		}
	}
	if len(conflicts) == 0 {
		return nil
	}
	sort.Strings(conflicts)
	return fmt.Errorf("dotfile target conflict across modules: %s", strings.Join(conflicts, "; "))
}

// checkPackageConflicts rejects packages that are present in at least one
// module and absent in at least one other; install+remove would be ambiguous.
func checkPackageConflicts(presentIn, absentIn map[string][]string) error {
	var conflicts []string
	for pkg, presentMods := range presentIn {
		absentMods, ok := absentIn[pkg]
		if !ok {
			continue
		}
		sort.Strings(presentMods)
		sort.Strings(absentMods)
		conflicts = append(conflicts, fmt.Sprintf("%q present in module(s) [%s] but absent in module(s) [%s]",
			pkg, strings.Join(presentMods, ", "), strings.Join(absentMods, ", ")))
	}
	if len(conflicts) == 0 {
		return nil
	}
	sort.Strings(conflicts)
	return fmt.Errorf("package conflict across modules: %s", strings.Join(conflicts, "; "))
}

func sortEntries(entries []DotfileEntry) {
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Module != entries[j].Module {
			return entries[i].Module < entries[j].Module
		}
		return entries[i].Target < entries[j].Target
	})
}
