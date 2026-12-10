// Package drift compares a resolved plan against the live system.
// All checks are read-only probes; nothing is installed, written, or ensured.
package drift

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/thedataflows/dotdrift/internal/executil"
	"github.com/thedataflows/dotdrift/internal/generate"
	"github.com/thedataflows/dotdrift/internal/ignore"
	"github.com/thedataflows/dotdrift/internal/mise"
	"github.com/thedataflows/dotdrift/internal/palette"
	"github.com/thedataflows/dotdrift/internal/profile"
	"github.com/thedataflows/dotdrift/internal/resolve"
)

// Status is the outcome of one drift check.
type Status int

const (
	OK Status = iota
	Drift
	// Unknown means a probe failed or the result was not decidable (e.g. mise
	// missing, an unexpected read error).
	Unknown
	// Unauthorized means a dotfiles probe failed with permission denied and
	// the elevated retry failed or was declined (issue 0108).
	Unauthorized
	// Unmanaged is information only (issue 0139): a file dotdrift does not
	// manage (a conf.d file outside the plan). It never counts as drift,
	// unknown, or unauthorized.
	Unmanaged
	// Warn is a non-drift warning (issue 0170): the declared item is
	// satisfied indirectly (e.g. a present package provided by another
	// installed package via pacman Provides). It counts as a passed check
	// and never counts as drift, unknown, or unauthorized.
	Warn
)

func (s Status) String() string {
	switch s {
	case OK:
		return "ok"
	case Drift:
		return "drift"
	case Unknown:
		return "unknown"
	case Unauthorized:
		return "unauthorized"
	case Unmanaged:
		return "unmanaged"
	case Warn:
		return "warn"
	}
	return "unknown"
}

// Finding is one checked item. Detail is empty for OK.
type Finding struct {
	Section string // "packages" | "tools" | "dotfiles" | "mounts" | "smb" | "services" | "orphans"
	Item    string // package name, tool name, target path, unit name, share name
	Status  Status
	Detail  string
	Module  string // owning module ID (empty if unknown)
	// Group is the orphans-only layer-root heading the finding renders
	// under: "base", "hosts/<hostname>", or "users/<username>". Empty for
	// every other section (they render flat).
	Group string
}

// Probes are the side-effect seams. DefaultProbes fills OS-backed defaults;
// tests override individual fields. IsInstalled and ToolCurrent have no
// generic OS default (they need a package backend / mise) and must be set by
// the caller before Check.
type Probes struct {
	IsInstalled  func(ctx context.Context, pkg string) (bool, error)
	ProvidedBy   func(ctx context.Context, pkg string) (string, error) // optional: virtual provider name
	ToolCurrent  func(ctx context.Context, tool string) (string, error) // err or "" → Unknown
	ToolIsLatest func(ctx context.Context, tool, version string) (bool, error)
	Run          func(ctx context.Context, name string, args ...string) (string, error)
	HomeDir      string
	Readlink     func(path string) (string, error)
	ReadFile     func(path string) ([]byte, error)
	StatDir      func(path string) (bool, error)     // exists and is a directory
	Stat         func(path string) (bool, error)     // exists (file or dir) — source validity
	ListDir      func(path string) ([]string, error) // direct child names — stale symlink-each scan
}

// DefaultProbes returns OS-backed probes for Run, Readlink, ReadFile, StatDir,
// Stat, ListDir, and HomeDir. IsInstalled and ToolCurrent are left nil — wire
// them to a package backend and mise before calling Check.
func DefaultProbes() Probes {
	home, _ := os.UserHomeDir()
	return Probes{
		Run:      defaultRun,
		HomeDir:  home,
		Readlink: os.Readlink,
		ReadFile: os.ReadFile,
		StatDir:  defaultStatDir,
		Stat:     defaultStat,
		ListDir:  defaultListDir,
	}
}

func defaultRun(ctx context.Context, name string, args ...string) (string, error) {
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), err
}

func defaultStatDir(path string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return info.IsDir(), nil
}

// sectionOrder is the fixed display order for report sections; orphans
// (unreferenced module content) renders last.
var sectionOrder = []string{"packages", "tools", "dotfiles", "mounts", "smb", "services", "orphans"}

// CheckOptions controls how Check runs its probes.
type CheckOptions struct {
	// Jobs bounds concurrent probe workers; <= 0 uses runtime.NumCPU().
	Jobs int
	// Verbose, when non-nil, receives one "checking <section>: <item>" line
	// per probe as it starts. Writes are serialized internally.
	Verbose io.Writer
}

// probeTask is one unit of concurrent work: a probe producing a single finding.
// section/module/item identify the probe for verbose progress and report
// attribution; run does the probe.
type probeTask struct {
	section string
	module  string
	item    string
	run     func(ctx context.Context) Finding
}

// Check runs every read-only probe for the plan concurrently (bounded by
// opts.Jobs; <= 0 → runtime.NumCPU) and returns findings in fixed section order
// (packages → tools → dotfiles → mounts → smb). Each worker writes only its own
// indexed result slot, so output order is deterministic regardless of
// completion order. opts.Verbose, when non-nil, receives one
// "checking <section>: <item>" line per probe as it starts. A nil plan returns nil.
func Check(ctx context.Context, plan *resolve.Plan, profileRoot string, pr Probes, opts CheckOptions) []Finding {
	if plan == nil {
		return nil
	}
	tasks := checkPackages(plan, pr)
	tasks = append(tasks, checkTools(plan, pr)...)
	tasks = append(tasks, checkDotfiles(plan, profileRoot, pr)...)
	tasks = append(tasks, checkMounts(plan, pr)...)
	tasks = append(tasks, checkSmb(plan, pr)...)
	tasks = append(tasks, checkServices(plan, pr)...)

	jobs := opts.Jobs
	if jobs <= 0 {
		jobs = runtime.NumCPU()
	}

	var vw *executil.LockedWriter
	if opts.Verbose != nil {
		vw = &executil.LockedWriter{W: opts.Verbose}
	}

	results := make([]Finding, len(tasks))
	work := make(chan int)
	var wg sync.WaitGroup
	for range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range work {
				t := tasks[i]
				if vw != nil {
					fmt.Fprintf(vw, "checking %s: %s\n", t.section, t.item)
				}
				f := t.run(ctx)
				f.Module = t.module
				results[i] = f
			}
		}()
	}
	for i := range tasks {
		work <- i
	}
	close(work)
	wg.Wait()
	// One classification pass: a dotfiles probe that failed with permission
	// denied (the elevated retry failed or was declined) reports
	// Unauthorized, not Unknown (issue 0108). The detail string is the only
	// carrier — probes return errors, not typed causes.
	for i := range results {
		f := &results[i]
		if f.Section == "dotfiles" && f.Status == Unknown &&
			strings.Contains(strings.ToLower(f.Detail), "permission denied") {
			f.Status = Unauthorized
		}
	}
	return results
}

func checkPackages(plan *resolve.Plan, pr Probes) []probeTask {
	var tasks []probeTask
	for _, pkg := range plan.Packages.Install {
		tasks = append(tasks, probeTask{
			section: "packages",
			module:  strings.Join(plan.Packages.PresentModules[pkg], ","),
			item:    pkg,
			run: func(ctx context.Context) Finding {
				installed, err := pr.IsInstalled(ctx, pkg)
				switch {
				case err != nil:
					return Finding{"packages", pkg, Unknown, err.Error(), "", ""}
				case installed:
					return Finding{"packages", pkg, OK, "", "", ""}
				}
				if pr.ProvidedBy != nil {
					provider, err := pr.ProvidedBy(ctx, pkg)
					if err != nil {
						return Finding{"packages", pkg, Unknown, err.Error(), "", ""}
					}
					if provider != "" {
						return Finding{"packages", pkg, Warn, "provided by " + provider, "", ""}
					}
				}
				return Finding{"packages", pkg, Drift, "missing", "", ""}
			},
		})
	}
	for _, pkg := range plan.Packages.Remove {
		tasks = append(tasks, probeTask{
			section: "packages",
			module:  strings.Join(plan.Packages.AbsentModules[pkg], ","),
			item:    pkg,
			run: func(ctx context.Context) Finding {
				installed, err := pr.IsInstalled(ctx, pkg)
				switch {
				case err != nil:
					return Finding{"packages", pkg, Unknown, err.Error(), "", ""}
				case installed:
					return Finding{"packages", pkg, Drift, "still installed", "", ""}
				default:
					return Finding{"packages", pkg, OK, "", "", ""}
				}
			},
		})
	}
	// Sort by owning module first, then package name: a module's packages
	// stay grouped in the report (install and remove entries interleave).
	sort.Slice(tasks, func(i, j int) bool {
		if tasks[i].module != tasks[j].module {
			return tasks[i].module < tasks[j].module
		}
		return tasks[i].item < tasks[j].item
	})
	return tasks
}

func checkTools(plan *resolve.Plan, pr Probes) []probeTask {
	var tasks []probeTask
	for _, name := range sortedKeys(plan.Tools.Versions) {
		want := plan.Tools.Versions[name]
		tasks = append(tasks, probeTask{
			section: "tools",
			module:  strings.Join(plan.Tools.ToolModules[name], ","),
			item:    name,
			run: func(ctx context.Context) Finding {
				got, err := pr.ToolCurrent(ctx, name)
				// Failure classification (issue 0036): every failure carries
				// its real reason — never a catch-all. Not-installed is
				// actionable drift (apply installs the tool); unavailable,
				// empty, and broken probes are unknown.
				switch {
				case err == nil && got == "":
					return Finding{"tools", name, Unknown, "mise returned no version", "", ""}
				case errors.Is(err, mise.ErrNotInstalled):
					return Finding{"tools", name, Drift, "not installed", "", ""}
				case errors.Is(err, mise.ErrUnavailable):
					return Finding{"tools", name, Unknown, "mise not available", "", ""}
				case err != nil:
					reason, _, _ := strings.Cut(err.Error(), "\n")
					return Finding{"tools", name, Unknown, "mise current failed: " + reason, "", ""}
				}
				matches := got == want || strings.HasPrefix(got, want+".")
				if want == "latest" {
					if pr.ToolIsLatest == nil {
						return Finding{"tools", name, Unknown, "mise latest probe not available", "", ""}
					}
					matches, err = pr.ToolIsLatest(ctx, name, got)
					if err != nil {
						reason, _, _ := strings.Cut(err.Error(), "\n")
						return Finding{"tools", name, Unknown, "mise latest check failed: " + reason, "", ""}
					}
				}
				if matches {
					return Finding{"tools", name, OK, "", "", ""}
				}
				return Finding{"tools", name, Drift, fmt.Sprintf("installed %s, want %s", got, want), "", ""}
			},
		})
	}
	return tasks
}

func checkDotfiles(plan *resolve.Plan, profileRoot string, pr Probes) []probeTask {
	var tasks []probeTask
	for _, e := range plan.Dotfiles.Entries {
		// Edit entries (line/block/template) bypass ResolveBootstrapFiles,
		// which assumes an on-disk source and whole-file semantics.
		if e.IsEdit() {
			tasks = append(tasks, probeTask{
				section: "dotfiles",
				module:  e.Module,
				item:    executil.ShortenHomeWith(e.Target, pr.HomeDir),
				run:     func(ctx context.Context) Finding { return checkDotfileEdit(e, pr) },
			})
			continue
		}
		files, err := mise.ResolveBootstrapFiles([]resolve.DotfileEntry{e}, profileRoot, pr.HomeDir)
		if err != nil {
			target := executil.ShortenHomeWith(e.Target, pr.HomeDir)
			errMsg := err.Error()
			tasks = append(tasks, probeTask{
				section: "dotfiles",
				module:  e.Module,
				item:    target,
				run: func(ctx context.Context) Finding {
					return Finding{"dotfiles", target, Unknown, errMsg, "", ""}
				},
			})
			continue
		}
		for _, f := range files {
			tasks = append(tasks, probeTask{
				section: "dotfiles",
				module:  e.Module,
				item:    executil.ShortenHomeWith(f.Target, pr.HomeDir),
				run: func(ctx context.Context) Finding {
					return checkDotfileFile(f, pr)
				},
			})
		}
		// symlink-each also scans the TARGET directory for stale children:
		// symlinks pointing into the source dir whose source file was
		// removed. Expansion probes only live source children, so a removed
		// source would otherwise silence its leftover target link entirely.
		// The scan is eager (like ResolveBootstrapFiles' dir listing) and
		// emits one finding per stale child — a clean directory adds none.
		if e.Mode == "symlink-each" && pr.ListDir != nil {
			tgtDir := expandHome(e.Target, pr.HomeDir)
			srcDir := e.Source
			if !filepath.IsAbs(srcDir) {
				srcDir = filepath.Join(profileRoot, srcDir)
			}
			for _, f := range staleChildren(tgtDir, srcDir, pr) {
				finding := f
				tasks = append(tasks, probeTask{
					section: "dotfiles",
					module:  e.Module,
					item:    finding.Item,
					run: func(ctx context.Context) Finding {
						return finding
					},
				})
			}
		}
	}
	return tasks
}

// staleChildren returns a finding for each target-dir symlink that points
// into srcDir at a source path that no longer exists. Links elsewhere (user
// files, other modules) are not this module's. A clean directory returns
// nil.
func staleChildren(tgtDir, srcDir string, pr Probes) []Finding {
	children, err := pr.ListDir(tgtDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // missing dir already reported per child
		}
		return []Finding{{"dotfiles", executil.ShortenHomeWith(tgtDir, pr.HomeDir), Unknown, err.Error(), "", ""}}
	}
	prefix := srcDir + string(filepath.Separator)
	var stale []Finding
	for _, name := range children {
		child := filepath.Join(tgtDir, name)
		link, err := pr.Readlink(child)
		if err != nil {
			continue // not a symlink — not module-managed
		}
		if !strings.HasPrefix(link, prefix) {
			continue // points outside our source dir
		}
		if pr.Stat == nil {
			continue
		}
		item := executil.ShortenHomeWith(child, pr.HomeDir)
		exists, err := pr.Stat(link)
		if err != nil {
			stale = append(stale, Finding{"dotfiles", item, Unknown, err.Error(), "", ""})
			continue
		}
		if !exists {
			stale = append(stale, Finding{"dotfiles", item, Drift, "stale link: source removed", "", ""})
		}
	}
	return stale
}

func checkDotfileFile(f mise.BootstrapFile, pr Probes) Finding {
	item := executil.ShortenHomeWith(f.Target, pr.HomeDir)
	switch f.Mode {
	case "symlink", "symlink-each":
		target, err := pr.Readlink(f.Target)
		if err != nil {
			if os.IsNotExist(err) {
				return Finding{"dotfiles", item, Drift, "missing", "", ""}
			}
			return Finding{"dotfiles", item, Drift, "not a symlink", "", ""}
		}
		if target != f.Source {
			return Finding{"dotfiles", item, Drift, fmt.Sprintf("points to %s", executil.ShortenHomeWith(target, pr.HomeDir)), "", ""}
		}
		// The link points at the right path — validate the source still
		// exists: a deleted source leaves a dangling link that would
		// otherwise report OK.
		if pr.Stat != nil {
			exists, err := pr.Stat(f.Source)
			if err != nil {
				return Finding{"dotfiles", item, Unknown, err.Error(), "", ""}
			}
			if !exists {
				return Finding{"dotfiles", item, Drift, "source missing (dangling link)", "", ""}
			}
		}
		return Finding{"dotfiles", item, OK, "", "", ""}
	case "copy":
		// A directory source copies a whole tree (issue 0035): compare every
		// source file against its target counterpart instead of reading the
		// source as a single file (which fails with "is a directory").
		if pr.StatDir != nil {
			if isDir, err := pr.StatDir(f.Source); err != nil {
				return Finding{"dotfiles", item, Unknown, err.Error(), "", ""}
			} else if isDir {
				return checkCopyDir(f, pr)
			}
		}
		src, err := pr.ReadFile(f.Source)
		if err != nil {
			return Finding{"dotfiles", item, Unknown, err.Error(), "", ""}
		}
		tgt, err := pr.ReadFile(f.Target)
		if err != nil {
			if os.IsNotExist(err) {
				return Finding{"dotfiles", item, Drift, "missing", "", ""}
			}
			return Finding{"dotfiles", item, Unknown, err.Error(), "", ""}
		}
		if bytes.Equal(src, tgt) {
			return Finding{"dotfiles", item, OK, "", "", ""}
		}
		return Finding{"dotfiles", item, Drift, "content differs", "", ""}
	case "template":
		if _, err := pr.ReadFile(f.Target); err != nil {
			if os.IsNotExist(err) {
				return Finding{"dotfiles", item, Drift, "missing", "", ""}
			}
			return Finding{"dotfiles", item, Unknown, err.Error(), "", ""}
		}
		return Finding{"dotfiles", item, OK, "", "", ""}
	}
	return Finding{"dotfiles", item, Unknown, fmt.Sprintf("unrecognized mode %q", f.Mode), "", ""}
}

// checkCopyDir probes a whole-directory copy target: every file in the
// source tree must exist at the target with identical content. The source
// tree is profile-side (always readable by the invoking user); target files
// read through the (possibly elevated) ReadFile probe. Extra target-only
// files are not drift — copy never deletes.
func checkCopyDir(f mise.BootstrapFile, pr Probes) Finding {
	item := executil.ShortenHomeWith(f.Target, pr.HomeDir)
	isDir, err := pr.StatDir(f.Target)
	if err != nil {
		return Finding{"dotfiles", item, Unknown, err.Error(), "", ""}
	}
	if !isDir {
		return Finding{"dotfiles", item, Drift, "missing", "", ""}
	}
	var missing, differ int
	ign := ignore.New(f.Source)
	walkErr := filepath.WalkDir(f.Source, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != f.Source {
			rel, rerr := filepath.Rel(f.Source, path)
			if rerr != nil {
				return rerr
			}
			relSlash := filepath.ToSlash(rel)
			if ignore.IsIgnoreFile(d.Name()) || ignore.IsExcluded(relSlash, f.Exclude) || ign.Match(path, d.IsDir()) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(f.Source, path)
		if err != nil {
			return err
		}
		src, err := pr.ReadFile(path)
		if err != nil {
			return err
		}
		tgt, err := pr.ReadFile(filepath.Join(f.Target, rel))
		if err != nil {
			if os.IsNotExist(err) {
				missing++
				return nil
			}
			return err
		}
		if !bytes.Equal(src, tgt) {
			differ++
		}
		return nil
	})
	if walkErr != nil {
		return Finding{"dotfiles", item, Unknown, walkErr.Error(), "", ""}
	}
	if missing == 0 && differ == 0 {
		return Finding{"dotfiles", item, OK, "", "", ""}
	}
	var parts []string
	if missing > 0 {
		parts = append(parts, fmt.Sprintf("%d file(s) missing", missing))
	}
	if differ > 0 {
		parts = append(parts, fmt.Sprintf("%d file(s) differ", differ))
	}
	return Finding{"dotfiles", item, Drift, strings.Join(parts, ", "), "", ""}
}

// checkDotfileEdit probes an edit entry (line/block/template) against the live
// file it targets. It bypasses ResolveBootstrapFiles (which needs an on-disk
// source and whole-file semantics): edit entries are partial edits to a file
// something else owns, so the probe reads the target file directly.
//
//   - Symlink target → Drift ("target is a symlink"): mise refuses edits
//     through managed symlinks; resolve should have caught a whole-file
//     collision, but a hand-managed symlink surfaces here.
//   - Missing file → Drift ("missing").
//   - line edit → exact-match scan of the file's lines; OK if present.
//   - block edit → comment-prefix-independent marker scan on mise's documented
//     delimiters (`>>> mise:<id> >>>` / `<<< mise:<id> <<<`); content between
//     markers is compared byte-for-byte.
//   - template edit → marker presence only (rendering needs mise's tera engine;
//     consistent with the whole-file template existence-only check).
func checkDotfileEdit(e resolve.DotfileEntry, pr Probes) Finding {
	item := executil.ShortenHomeWith(e.Target, pr.HomeDir)
	file, id := resolve.SplitEditTarget(e.Target)
	file = expandHome(file, pr.HomeDir)

	// Symlink refusal: Readlink succeeds only for a symlink.
	if _, err := pr.Readlink(file); err == nil {
		return Finding{"dotfiles", item, Drift, "target is a symlink", "", ""}
	}

	content, err := pr.ReadFile(file)
	if err != nil {
		if os.IsNotExist(err) {
			return Finding{"dotfiles", item, Drift, "missing", "", ""}
		}
		return Finding{"dotfiles", item, Unknown, err.Error(), "", ""}
	}
	lines := strings.Split(string(content), "\n")

	if e.Line != "" {
		for _, l := range lines {
			if l == e.Line {
				return Finding{"dotfiles", item, OK, "", "", ""}
			}
		}
		return Finding{"dotfiles", item, Drift, "missing", "", ""}
	}

	// Block / template-edit: marker scan (comment-prefix independent).
	open, close := ">>> mise:"+id+" >>>", "<<< mise:"+id+" <<<"
	oi, ci := -1, -1
	for i, l := range lines {
		if oi < 0 && strings.Contains(l, open) {
			oi = i
		}
		if ci < 0 && strings.Contains(l, close) {
			ci = i
		}
	}
	switch {
	case oi < 0 && ci < 0:
		return Finding{"dotfiles", item, Drift, "missing", "", ""}
	case oi >= 0 && ci > oi:
		// markers OK
	default:
		return Finding{"dotfiles", item, Drift, "corrupted markers", "", ""}
	}
	// Template edit: marker presence is enough.
	if e.Template != "" {
		return Finding{"dotfiles", item, OK, "", "", ""}
	}
	// Inline block: compare content between markers.
	got := strings.Join(lines[oi+1:ci], "\n")
	if got == strings.TrimRight(e.Block, "\n") {
		return Finding{"dotfiles", item, OK, "", "", ""}
	}
	return Finding{"dotfiles", item, Drift, "content differs", "", ""}
}

// expandHome replaces a leading ~ with homeDir. Local copy of mise's
// unexported helper (tied to bootstrap file resolution there); kept local so
// one caller does not widen another package's API.
func expandHome(path, home string) string {
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	if path == "~" {
		return home
	}
	return path
}

func checkMounts(plan *resolve.Plan, pr Probes) []probeTask {
	var tasks []probeTask
	for _, e := range plan.Mounts.Entries {
		tasks = append(tasks, probeTask{
			section: "mounts",
			module:  e.Module,
			item:    executil.ShortenHomeWith(e.Spec.Destination, pr.HomeDir),
			run: func(ctx context.Context) Finding {
				return checkMount(ctx, e, pr)
			},
		})
	}
	return tasks
}

func checkMount(ctx context.Context, e resolve.MountEntry, pr Probes) Finding {
	const section = "mounts"
	item := executil.ShortenHomeWith(e.Spec.Destination, pr.HomeDir)
	unit := generate.EscapePath(e.Spec.Destination) + ".mount"

	if ok, err := pr.StatDir(e.Spec.Destination); err != nil {
		return Finding{section, item, Unknown, err.Error(), "", ""}
	} else if !ok {
		return Finding{section, item, Drift, "destination missing", "", ""}
	}

	enabled, st, detail := enabledState(ctx, pr, unit)
	if st == Unknown {
		return Finding{section, item, Unknown, detail, "", ""}
	}
	if st == Drift {
		return Finding{section, item, Drift, detail, "", ""}
	}
	if e.Spec.State == "disabled" {
		if enabled {
			return Finding{section, item, Drift, "enabled but declared disabled", "", ""}
		}
		return Finding{section, item, OK, "", "", ""}
	}
	if !enabled {
		return Finding{section, item, Drift, "not enabled", "", ""}
	}
	activeOut, err := pr.Run(ctx, "systemctl", "is-active", unit)
	if err != nil || strings.TrimSpace(activeOut) != "active" {
		return Finding{section, item, Drift, "not active", "", ""}
	}
	return Finding{section, item, OK, "", "", ""}
}

// enabledState runs `systemctl is-enabled <unit>` and classifies the output.
// Returns the enabled flag plus a Status for the probe itself: OK when the
// output was a decidable enabled/disabled/static/indirect value; Drift with
// detail "unit not found" when the command errored; Unknown with an
// "unexpected is-enabled output ..." detail otherwise.
func enabledState(ctx context.Context, pr Probes, unit string) (enabled bool, status Status, detail string) {
	out, err := pr.Run(ctx, "systemctl", "is-enabled", unit)
	if err != nil {
		return false, Drift, "unit not found"
	}
	trimmed := strings.TrimSpace(out)
	switch trimmed {
	case "enabled":
		return true, OK, ""
	case "disabled", "static", "indirect":
		return false, OK, ""
	}
	return false, Unknown, fmt.Sprintf("unexpected is-enabled output %s", trimmed)
}

func checkSmb(plan *resolve.Plan, pr Probes) []probeTask {
	var tasks []probeTask
	for _, mod := range plan.Smb.Modules {
		tasks = append(tasks, checkSmbModule(mod, pr)...)
	}
	return tasks
}

func checkSmbModule(mod resolve.SmbModuleSpec, pr Probes) []probeTask {
	const section = "smb"
	var tasks []probeTask

	group := mod.Spec.Group
	if group == "" {
		group = "smb"
	}

	tasks = append(tasks, probeTask{
		section: section,
		module:  mod.Module,
		item:    group,
		run: func(ctx context.Context) Finding {
			if _, err := pr.Run(ctx, "getent", "group", group); err != nil {
				return Finding{section, group, Drift, fmt.Sprintf("group %s missing", group), "", ""}
			}
			return Finding{section, group, OK, "", "", ""}
		},
	})

	for _, u := range mod.Spec.Users {
		tasks = append(tasks, probeTask{
			section: section,
			module:  mod.Module,
			item:    u,
			run: func(ctx context.Context) Finding {
				got, err := pr.Run(ctx, "id", "-Gn", u)
				if err != nil {
					return Finding{section, u, Drift, fmt.Sprintf("user %s missing", u), "", ""}
				}
				if !containsField(got, group) {
					return Finding{section, u, Drift, fmt.Sprintf("user %s not in group %s", u, group), "", ""}
				}
				return Finding{section, u, OK, "", "", ""}
			},
		})
	}

	tasks = append(tasks, probeTask{
		section: section,
		module:  mod.Module,
		item:    "smb",
		run: func(ctx context.Context) Finding {
			return checkService(ctx, section, "smb", pr)
		},
	})
	if mod.Spec.Avahi == nil || *mod.Spec.Avahi {
		tasks = append(tasks, probeTask{
			section: section,
			module:  mod.Module,
			item:    "avahi-daemon",
			run: func(ctx context.Context) Finding {
				return checkService(ctx, section, "avahi-daemon", pr)
			},
		})
	}

	// ponytail: each share calls testparm -s itself (was one call per module);
	// O(shares × testparm) — testparm is a fast local read, so the duplication
	// buys uniform one-finding-per-task granularity. If a profile with many
	// shares shows probe cost, memoize the output per module.
	if len(mod.Spec.Shares) > 0 {
		names := make([]string, 0, len(mod.Spec.Shares))
		for name := range mod.Spec.Shares {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			tasks = append(tasks, probeTask{
				section: section,
				module:  mod.Module,
				item:    name,
				run: func(ctx context.Context) Finding {
					tp, err := pr.Run(ctx, "testparm", "-s")
					switch {
					case err != nil:
						return Finding{section, name, Unknown, "testparm failed", "", ""}
					case strings.Contains(tp, "["+name+"]"):
						return Finding{section, name, OK, "", "", ""}
					default:
						return Finding{section, name, Drift, fmt.Sprintf("share %s not in smb config", name), "", ""}
					}
				},
			})
		}
	}
	return tasks
}

// checkService verifies a systemd service is enabled and active (the enabled
// expectation). One finding per service.
func checkService(ctx context.Context, section, name string, pr Probes) Finding {
	enabled, st, detail := enabledState(ctx, pr, name)
	if st == Unknown {
		return Finding{section, name, Unknown, detail, "", ""}
	}
	if st == Drift {
		return Finding{section, name, Drift, detail, "", ""}
	}
	if !enabled {
		return Finding{section, name, Drift, "not enabled", "", ""}
	}
	activeOut, err := pr.Run(ctx, "systemctl", "is-active", name)
	if err != nil || strings.TrimSpace(activeOut) != "active" {
		return Finding{section, name, Drift, "not active", "", ""}
	}
	return Finding{section, name, OK, "", "", ""}
}

// checkServices probes each declared service (issue 0159). A command
// service addresses the unit mise writes, dev.mise.<name>.service; an
// existing-unit entry addresses the unit itself, with .service as the
// default suffix. User services probe the user manager.
func checkServices(plan *resolve.Plan, pr Probes) []probeTask {
	var tasks []probeTask
	for _, e := range plan.Services.Entries {
		entry := e
		tasks = append(tasks, probeTask{
			section: "services",
			module:  entry.Module,
			item:    entry.Name,
			run: func(ctx context.Context) Finding {
				return checkDeclaredService(ctx, entry, pr)
			},
		})
	}
	return tasks
}

func checkDeclaredService(ctx context.Context, e resolve.ServiceEntry, pr Probes) Finding {
	const section = "services"
	unit := e.Name
	if e.Spec.Command != "" {
		unit = "dev.mise." + unit + ".service"
	} else if !hasUnitSuffix(unit) {
		unit += ".service"
	}
	args := []string{"systemctl"}
	if e.Scope == profile.ScopeUser {
		args = append(args, "--user")
	}
	ctl := func(verb string) (string, error) {
		return pr.Run(ctx, args[0], append(append([]string{}, args[1:]...), verb, unit)...)
	}
	if e.Spec.State == "absent" {
		if _, err := ctl("is-enabled"); err != nil {
			return Finding{section, e.Name, OK, "", "", ""}
		}
		return Finding{section, e.Name, Drift, "present but declared absent", "", ""}
	}
	enabledOut, err := ctl("is-enabled")
	if err != nil {
		return Finding{section, e.Name, Drift, "unit not found", "", ""}
	}
	enabled := strings.TrimSpace(enabledOut) == "enabled"
	wantEnabled := e.Spec.Enabled != nil && *e.Spec.Enabled
	if enabled != wantEnabled {
		if wantEnabled {
			return Finding{section, e.Name, Drift, "not enabled", "", ""}
		}
		return Finding{section, e.Name, Drift, "enabled but declared disabled", "", ""}
	}
	activeOut, _ := ctl("is-active")
	active := strings.TrimSpace(activeOut) == "active"
	if e.Spec.State == "running" && !active {
		return Finding{section, e.Name, Drift, "not active", "", ""}
	}
	if e.Spec.State == "stopped" && active {
		return Finding{section, e.Name, Drift, "active but declared stopped", "", ""}
	}
	return Finding{section, e.Name, OK, "", "", ""}
}

func hasUnitSuffix(unit string) bool {
	for _, suf := range []string{".service", ".timer", ".socket", ".mount", ".automount", ".target", ".path", ".slice", ".scope"} {
		if strings.HasSuffix(unit, suf) {
			return true
		}
	}
	return false
}

// Render writes the drift report. Sections appear in fixed order and only when
// they have ≥1 finding. Non-OK findings print as `  <module>: <item> - <detail>`;
// the owning module replaces the status prefix (drift is implied for listed
// items; unknown items get a (?) suffix). A section whose findings are all OK
// prints `  ok: all N checks passed`. The orphans section groups its findings
// under layer-root headings (`  base:` / `  hosts/<hostname>:` /
// `  users/<username>:`), one `    <module>: <file> - <detail>` line each.
// On a TTY, finding lines are colored by issue type: orange (missing/version
// drift), red (not-a-symlink/unknown), yellow (content differs), and magenta
// (orphans). The final line is `no drift` when nothing drifted,
// otherwise `drift: N item(s)` with `, K unknown` appended when there are
// unknowns and `, U unauthorized` when there are unauthorized findings.
func Render(w io.Writer, findings []Finding, renderOptions ...RenderOption) {
	driftCount, unknownCount, unauthCount := 0, 0, 0
	for _, f := range findings {
		switch f.Status {
		case Drift:
			driftCount++
		case Unknown:
			unknownCount++
		case Unauthorized:
			unauthCount++
		}
	}

	color := executil.ColorEnabled(w)
	opts := renderOpts{pal: palette.Default()}
	for _, o := range renderOptions {
		o(&opts)
	}

	wroteSection := false
	for _, sec := range sectionOrder {
		secFindings := findingsOfSection(findings, sec)
		if len(secFindings) == 0 {
			continue
		}
		wroteSection = true
		fmt.Fprintf(w, "%s:\n", sec)
		if sec == "orphans" {
			renderOrphans(w, secFindings, color, opts.pal)
			continue
		}
		allOK := true
		checks := 0
		var notes []Finding
		for _, f := range secFindings {
			switch f.Status {
			case OK:
				checks++
			case Warn:
				checks++
				notes = append(notes, f) // warning, still satisfies the check
			case Unmanaged:
				notes = append(notes, f) // information, not a check
			default:
				allOK = false
				checks++
				renderFinding(w, f, color, opts.pal)
			}
		}
		if allOK && checks > 0 {
			line := fmt.Sprintf("  ok: all %d checks passed", checks)
			if color {
				line = seq(opts.pal.Seq(palette.OK)) + line + ansiReset
			}
			fmt.Fprintln(w, line)
		}
		for _, f := range notes {
			renderFinding(w, f, color, opts.pal)
		}
	}

	if wroteSection {
		fmt.Fprintln(w)
	}
	if driftCount == 0 && unknownCount == 0 && unauthCount == 0 {
		line := "no drift"
		if color {
			line = seq(opts.pal.Seq(palette.OK)) + line + ansiReset
		}
		fmt.Fprintln(w, line)
		return
	}
	itemWord := "items"
	if driftCount == 1 {
		itemWord = "item"
	}
	summary := fmt.Sprintf("drift: %d %s", driftCount, itemWord)
	if unknownCount > 0 {
		summary += fmt.Sprintf(", %d unknown", unknownCount)
	}
	if unauthCount > 0 {
		summary += fmt.Sprintf(", %d unauthorized", unauthCount)
	}
	fmt.Fprintln(w, summary)
}

// ANSI wrappers for TTY output; applied only when color is true. Hues come
// from the active palette (see WithPalette), not fixed constants.
const (
	ansiReset = "\033[0m"
	ansiBold  = "\033[1m"
	ansiFaint = "\033[2m"
)

// seq wraps raw SGR params ("31") in the ESC/CSI wrapper.
func seq(sgr string) string {
	return "\033[" + sgr + "m"
}

// RenderOption configures one Render call.
type RenderOption func(*renderOpts)

type renderOpts struct {
	pal *palette.Palette
}

// WithPalette selects the color palette for the report (per-role
// overrides from dotdrift.toml [colors]); nil falls back to the default.
func WithPalette(p *palette.Palette) RenderOption {
	return func(o *renderOpts) {
		if p != nil {
			o.pal = p
		}
	}
}

// renderFinding writes one drift/unknown finding line. The owning module
// replaces the redundant status prefix; unknown items get a (?) suffix,
// unauthorized items an (unauthorized) suffix. With
// color on, the finding hue splits into two shades — faint for the module,
// bold for the item — so the grouped owner and the item read as distinct
// columns of the same color; the detail rides the plain hue.
func renderFinding(w io.Writer, f Finding, color bool, pal *palette.Palette) {
	mod := f.Module
	if mod == "" {
		mod = "?"
	}
	suffix := ""
	switch f.Status {
	case Unknown:
		suffix = " (?)"
	case Unauthorized:
		suffix = " (unauthorized)"
	case Unmanaged:
		suffix = " (unmanaged)"
	case Warn:
		suffix = " (warn)"
	}
	if color {
		hue := seq(pal.Seq(findingRole(f, pal)))
		fmt.Fprintf(w, "  %s%s%s%s: %s%s%s%s%s - %s%s\n",
			ansiFaint, hue, mod, ansiReset,
			ansiBold, hue, f.Item, ansiReset,
			hue, f.Detail+suffix, ansiReset)
		return
	}
	line := fmt.Sprintf("  %s: %s - %s%s", mod, f.Item, f.Detail, suffix)
	fmt.Fprintln(w, line)
}

// renderOrphans writes the orphans section: findings grouped under
// layer-root headings (base, hosts/<hostname>, users/<username> — already
// ordered by CheckOrphans), one `    <module>: <file> - <detail>` line per
// orphan. Same two-shade color scheme as flat findings, in the orphan hue.
func renderOrphans(w io.Writer, findings []Finding, color bool, pal *palette.Palette) {
	hue := seq(pal.Seq(palette.Orphan))
	lastGroup := ""
	for _, f := range findings {
		if f.Group != lastGroup {
			lastGroup = f.Group
			heading := "  " + f.Group + ":"
			if color {
				heading = ansiBold + hue + heading + ansiReset
			}
			fmt.Fprintln(w, heading)
		}
		mod := f.Module
		if mod == "" {
			mod = "?"
		}
		if color {
			fmt.Fprintf(w, "    %s%s%s%s: %s%s%s%s%s - %s%s\n",
				ansiFaint, hue, mod, ansiReset,
				ansiBold, hue, f.Item, ansiReset,
				hue, f.Detail, ansiReset)
			continue
		}
		fmt.Fprintf(w, "    %s: %s - %s\n", mod, f.Item, f.Detail)
	}
}

// findingRole maps a finding to its palette role: error (red) for
// not-a-symlink and unknown (permissions/structural), warn (yellow) for
// content-differs and version mismatch (exists but doesn't match desired
// state), missing (light red) for everything else (missing, not enabled,
// still installed, ...) — gone items read as the strongest drift signal,
// one step below hard failures. Orphans keep their own role.
func findingRole(f Finding, _ *palette.Palette) palette.Role {
	if f.Section == "orphans" {
		return palette.Orphan
	}
	if f.Status == Unmanaged {
		return palette.Dim
	}
	if f.Status == Warn {
		return palette.Warn
	}
	if f.Status == Unknown || f.Status == Unauthorized || strings.Contains(f.Detail, "not a symlink") {
		return palette.Error
	}
	if f.Detail == "content differs" || strings.HasPrefix(f.Detail, "installed ") {
		return palette.Warn
	}
	return palette.Missing
}

func findingsOfSection(findings []Finding, section string) []Finding {
	var out []Finding
	for _, f := range findings {
		if f.Section == section {
			out = append(out, f)
		}
	}
	return out
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// containsField reports whether any space-separated field of s equals target.
func containsField(s, target string) bool {
	for _, f := range strings.Fields(s) {
		if f == target {
			return true
		}
	}
	return false
}
