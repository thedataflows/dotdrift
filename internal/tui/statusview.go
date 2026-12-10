package tui

// T-tui-views slice 2c (issue 0108): the Status view body on the slice
// 1b frame. Left: the findings list, grouped by section with counts —
// drift/unknown/unauthorized rows only (CLI parity), an all-OK section
// shows one "ok: all N checks passed" row, and a broken module from the
// tolerant load surfaces in a load-problems block (a broken module never
// reads as "no drift"). Right: the selected finding's detail; for a
// copy-mode dotfile finding the live diff (ReadsArea.Diff data). The
// read is async: entry/r runs the probe-free plan check first — a
// system-scope dotfile/mount/smb entry gates the read behind the
// elevation modal (sudo validated before the read starts, so no prompt
// ever reaches the altscreen); declined or failed validation runs the
// read unelevated and permission-denied probes report unauthorized
// (0108). A second r during a probe is a no-op (builder's call, named in
// the spec). Slice 2d adds the row actions: enter jumps to the Modules
// view at the finding's first owning module, and P runs the one apply
// flow scoped to all of the finding's owners (beating the yank set).

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/thedataflows/dotdrift/internal/drift"
	"github.com/thedataflows/dotdrift/internal/executil"
	"github.com/thedataflows/dotdrift/internal/profile"
	"github.com/thedataflows/dotdrift/internal/resolve"
	"github.com/thedataflows/dotdrift/internal/service"
)

// statusPlanMsg carries the probe-free plan read that decides whether
// the status read needs sudo.
type statusPlanMsg struct {
	plan *resolve.Plan
	err  error
}

// statusLoadedMsg carries the landed status read and its copy-mode
// dotfile diffs (the detail pane's data).
type statusLoadedMsg struct {
	read  *service.StatusRead
	diffs []service.DiffEntry
	err   error
}

// statusModel is the Status view's state: the read, the diffs, the
// yank-scope snapshot the read ran under, the section filter, the
// cursor/scroll pair, and the detail pane's scroll offset (0111).
type statusModel struct {
	pending      bool
	loadErr      string
	read         *service.StatusRead
	diffs        []service.DiffEntry
	scope        []string // the successful read's scope; names the title
	pendingScope []string
	seq          int // staleSeq[viewStatus] when the read started (0108 fix round 1)
	listFilter   paneFilter
	detailFilter paneFilter
	cursor       int
	offset       int
	dOffset      int
}

// statusSectionOrder mirrors drift's report order (its unexported
// sectionOrder); the TUI never re-derives it.
var statusSectionOrder = []string{"packages", "tools", "dotfiles", "mounts", "smb", "services", "orphans"}

// statusRow is one rendered list line: section headers and the summary
// are not selectable; finding rows and the all-OK row are.
type statusRow struct {
	sel     bool
	header  bool // a section header: kept by the quickfilter when a kept row follows
	finding *drift.Finding
	okCount int // >0: the all-OK row of a section with this many checks
	text    string
	style   lipgloss.Style // zero = plain
}

// reloadStatus starts a status read cycle (first entry, r): the
// probe-free plan check first, the gated probing read after it lands.
// A second r during a probe is a no-op.
func (m *Compositor) reloadStatus() tea.Cmd {
	if m.area == nil || m.status.pending {
		return nil
	}
	m.status.pending = true
	m.status.loadErr = ""
	m.status.pendingScope = m.nav.yankedIDs()
	m.status.seq = m.staleSeq[viewStatus] // a mark landing after this point survives the read
	root, scope := m.root, m.status.pendingScope
	return func() tea.Msg {
		pr, err := m.area.Plan(root, scope, nil)
		if err != nil {
			return statusPlanMsg{err: err}
		}
		return statusPlanMsg{plan: pr.Plan}
	}
}

// statusPlanChecked routes the landed plan check: a system-scope entry
// and a wired sudo checker open the elevation gate; anything else starts
// the read unelevated.
func (m *Compositor) statusPlanChecked(msg statusPlanMsg) tea.Cmd {
	if msg.err != nil {
		return m.statusFailed(msg.err)
	}
	if needsStatusSudo(msg.plan) && m.sudoCheck != nil {
		m.modals = append(m.modals, &elevationModel{
			th:         m.th,
			reasons:    []string{"system-scope entries (dotfiles, mounts, smb) probe root-owned targets"},
			check:      m.sudoCheck,
			cancelNote: "cancel (the read runs unelevated)",
			onOK: func() {
				m.afterPop = func() tea.Cmd { return m.startStatusRead(true) }
			},
			onCancel: func(bool) {
				// Declined or aborted: the read runs unelevated; a
				// permission-denied probe reports unauthorized (0108).
				m.afterPop = func() tea.Cmd { return m.startStatusRead(false) }
			},
		})
		return nil
	}
	return m.startStatusRead(false)
}

// startStatusRead runs the probing read as a tea.Cmd — the shell keeps
// rendering while probes run (package queries, mise, system files).
// Elevated says the sudo gate passed: the probes then run under the
// fresh timestamp, as the CLI's per-probe sudo does.
func (m *Compositor) startStatusRead(elevated bool) tea.Cmd {
	root, scope := m.root, m.status.pendingScope
	return func() tea.Msg {
		r, err := m.area.Status(context.Background(), service.StatusOpts{
			ProfilePath: root,
			Modules:     scope,
			Elevated:    elevated,
		})
		if err != nil {
			return statusLoadedMsg{err: err}
		}
		// The copy-mode diffs feed the detail pane; a diff failure never
		// sinks a good read — the pane just has no diff.
		diffs, _ := m.area.Diff(r.Plan, r.ProfileRoot)
		return statusLoadedMsg{read: r, diffs: diffs}
	}
}

// statusLoaded lands the read: fresh data clears the stale mark, unless
// a mark landed after the read started (a yank change, a write, a
// finished apply) — the landed data is the old scope's and stays marked
// (fix round 1). A failure keeps the old list only with the stale mark
// (the design's anti-goal), or shows the failed state when there is no
// list.
func (m *Compositor) statusLoaded(msg statusLoadedMsg) tea.Cmd {
	if msg.err != nil {
		return m.statusFailed(msg.err)
	}
	m.status.pending = false
	m.status.loadErr = ""
	m.status.read = msg.read
	m.status.scope = m.status.pendingScope
	m.status.diffs = msg.diffs
	m.stale[viewStatus] = m.staleSeq[viewStatus] != m.status.seq
	m.status.dOffset = 0 // new data: the detail reads from the top
	m.status.clamp(m.statusRows())
	return nil
}

// statusFailed records a read failure: the old list survives under the
// stale mark; with no list the view shows the failed state.
func (m *Compositor) statusFailed(err error) tea.Cmd {
	m.status.pending = false
	m.status.loadErr = err.Error()
	m.stale[viewStatus] = m.status.read != nil
	m.message, m.msgErr = firstLineOf(err.Error()), true
	return nil
}

// needsStatusSudo reports whether the scoped plan probes root-owned
// targets: a system-scope dotfile or mount entry, or any smb entry
// (mounts and smb resolve system-scope only).
func needsStatusSudo(plan *resolve.Plan) bool {
	if plan == nil {
		return false
	}
	for _, e := range plan.Dotfiles.Entries {
		if e.Scope == profile.ScopeSystem {
			return true
		}
	}
	for _, e := range plan.Mounts.Entries {
		if e.Scope == profile.ScopeSystem {
			return true
		}
	}
	return len(plan.Smb.Modules) > 0
}

// brokenModules lists the tolerant load's broken modules (the nav greys
// the same rows): the Status view surfaces them so a broken module never
// reads as "no drift".
func brokenModules(p *profile.Profile) []profile.Skip {
	if p == nil {
		return nil
	}
	var out []profile.Skip
	for _, s := range p.Skipped {
		if strings.HasPrefix(s.Reason, "invalid module.toml") {
			out = append(out, s)
		}
	}
	return out
}

// statusCounts renders the named per-section counts ("" when all OK).
func statusCounts(driftN, unkN, unauthN int) string {
	var parts []string
	if driftN > 0 {
		parts = append(parts, fmt.Sprintf("%d drift", driftN))
	}
	if unkN > 0 {
		parts = append(parts, fmt.Sprintf("%d unknown", unkN))
	}
	if unauthN > 0 {
		parts = append(parts, fmt.Sprintf("%d unauthorized", unauthN))
	}
	return strings.Join(parts, ", ")
}

// statusRows builds the flat row list: the load-problems block, then per
// section (fixed order, filtered when set) a header with counts and its
// finding rows or the all-OK row, then the summary.
func (m *Compositor) statusRows() []statusRow {
	r := m.status.read
	if r == nil {
		return nil
	}
	var rows []statusRow
	broken := brokenModules(r.Profile)
	if len(broken) > 0 {
		rows = append(rows, statusRow{header: true, text: " load problems:", style: m.th.sectionLabel})
		for _, s := range broken {
			rows = append(rows, statusRow{text: "  " + s.Module.ID + ": " + s.Reason, style: m.th.errorMark})
		}
		rows = append(rows, statusRow{})
	}
	totalDrift, totalUnknown, totalUnauth := 0, 0, 0
	for _, sec := range statusSectionOrder {
		var driftN, unkN, unauthN, n, unmN int
		for i := range r.Findings {
			f := &r.Findings[i]
			if f.Section != sec {
				continue
			}
			n++
			switch f.Status {
			case drift.Drift:
				driftN++
			case drift.Unknown:
				unkN++
			case drift.Unauthorized:
				unauthN++
			case drift.Unmanaged:
				unmN++ // information, not a check (issue 0139)
			}
		}
		if n == 0 {
			continue
		}
		totalDrift += driftN
		totalUnknown += unkN
		totalUnauth += unauthN
		header := " " + sec + ":"
		if counts := statusCounts(driftN, unkN, unauthN); counts != "" {
			header += " " + counts
		}
		rows = append(rows, statusRow{header: true, text: header, style: m.th.sectionLabel})
		if driftN+unkN+unauthN == 0 && n-unmN > 0 {
			rows = append(rows, statusRow{sel: true, okCount: n - unmN, style: m.th.successMark,
				text: "  ✓ ok: all " + strconv.Itoa(n-unmN) + " checks passed"})
		}
		for i := range r.Findings {
			f := &r.Findings[i]
			if f.Section != sec || f.Status == drift.OK {
				continue
			}
			rows = append(rows, statusRow{sel: true, finding: f,
				text: m.statusFindingLine(f), style: statusFindingStyle(m.th, f)})
		}
	}
	// The summary (the CLI's wording): broken modules suppress the
	// "no drift" claim — what resolved may be a subset.
	switch {
	case totalDrift == 0 && totalUnknown == 0 && totalUnauth == 0:
		if len(broken) == 0 {
			rows = append(rows, statusRow{}, statusRow{text: " ✓ no drift", style: m.th.successMark})
		}
	default:
		word := "items"
		if totalDrift == 1 {
			word = "item"
		}
		summary := fmt.Sprintf(" drift: %d %s", totalDrift, word)
		if totalUnknown > 0 {
			summary += fmt.Sprintf(", %d unknown", totalUnknown)
		}
		if totalUnauth > 0 {
			summary += fmt.Sprintf(", %d unauthorized", totalUnauth)
		}
		rows = append(rows, statusRow{}, statusRow{text: summary})
	}
	if q := m.status.listFilter.query.String(); q != "" {
		rows = filterStatusRows(rows, q)
	}
	return rows
}

// filterStatusRows narrows the built rows to a quickfilter query
// (0148): a selectable row keeps when its text or its finding's
// section matches; a section header keeps when a kept row follows
// it; blank rows and the summary drop out.
func filterStatusRows(rows []statusRow, q string) []statusRow {
	var out []statusRow
	var header *statusRow
	for i := range rows {
		r := rows[i]
		if r.header {
			h := r
			header = &h
			continue
		}
		if !r.sel {
			continue
		}
		if !matchText(q, r.text) && (r.finding == nil || !matchText(q, r.finding.Section)) {
			continue
		}
		if header != nil {
			out = append(out, *header)
			header = nil
		}
		out = append(out, r)
	}
	return out
}

// statusFindingLine renders one finding row with the CLI's wording:
// "module: item - detail", unknown marked (?), unauthorized marked
// (unauthorized), unmanaged marked (unmanaged).
func (m *Compositor) statusFindingLine(f *drift.Finding) string {
	mod := f.Module
	if mod == "" {
		mod = "?"
	}
	suffix := ""
	switch f.Status {
	case drift.Unknown:
		suffix = " (?)"
	case drift.Unauthorized:
		suffix = " (unauthorized)"
	case drift.Unmanaged:
		suffix = " (unmanaged)"
	case drift.Warn:
		suffix = " (warn)"
	}
	return fmt.Sprintf("  %s: %s - %s%s", mod, executil.ShortenHome(f.Item), f.Detail, suffix)
}

// statusFindingStyle picks the row hue: drift and unauthorized carry the
// error mark, unknown and warn the reason mark, unmanaged a light gray
// (information only; the dim gray read too dark on dark terminals).
func statusFindingStyle(th theme, f *drift.Finding) lipgloss.Style {
	if f.Status == drift.Unmanaged {
		return th.meta
	}
	if f.Status == drift.Unknown || f.Status == drift.Warn {
		return th.reasonMark
	}
	return th.errorMark
}

// clamp lands the cursor on a selectable row after data or filter
// changes.
func (s *statusModel) clamp(rows []statusRow) {
	if len(rows) == 0 {
		s.cursor, s.offset = 0, 0
		return
	}
	if s.cursor >= len(rows) {
		s.cursor = len(rows) - 1
	}
	if s.cursor < 0 {
		s.cursor = 0
	}
	if rows[s.cursor].sel {
		return
	}
	for i := s.cursor; i < len(rows); i++ {
		if rows[i].sel {
			s.cursor = i
			return
		}
	}
	for i := s.cursor; i >= 0; i-- {
		if rows[i].sel {
			s.cursor = i
			return
		}
	}
}

// statusMove steps the cursor d selectable rows (headers and blank rows
// are not selectable). A cursor move resets the detail pane's scroll
// (0111): the new finding reads from the top.
func (m *Compositor) statusMove(d int) {
	rows := m.statusRows()
	s := &m.status
	step := 1
	if d < 0 {
		step = -1
	}
	for n := 0; n < d*step; n++ {
		i := s.cursor + step
		for i >= 0 && i < len(rows) && !rows[i].sel {
			i += step
		}
		if i < 0 || i >= len(rows) {
			return
		}
		s.cursor = i
	}
	s.dOffset = 0
}

// statusHome/statusEnd jump to the first/last selectable row.
func (m *Compositor) statusHome() {
	rows := m.statusRows()
	for i := range rows {
		if rows[i].sel {
			m.status.cursor = i
			m.status.dOffset = 0
			return
		}
	}
}

func (m *Compositor) statusEnd() {
	rows := m.statusRows()
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].sel {
			m.status.cursor = i
			m.status.dOffset = 0
			return
		}
	}
}

// statusFindingAt returns the finding under the cursor, nil for the
// all-OK row (headers and the summary are not selectable).
func (m *Compositor) statusFindingAt() *drift.Finding {
	rows := m.statusRows()
	if m.status.cursor >= len(rows) {
		return nil
	}
	return rows[m.status.cursor].finding
}

// statusOwnerIDs lists the finding's owning module ids in the finding's
// own order (the first owner is enter's jump target). Finding.Module is
// comma-joined for a multi-owner finding; an orphan's owner is its
// layer-dir basename, resolved to the module id that owns the dir —
// module.toml's id can differ from the dir name.
func (m *Compositor) statusOwnerIDs(f *drift.Finding) []string {
	owners := splitComma(f.Module)
	if f.Section != "orphans" {
		return owners
	}
	for i, dir := range owners {
		owners[i] = m.moduleIDForDir(dir)
	}
	return owners
}

// moduleIDForDir resolves a layer-dir basename to its module id through
// the nav's layers; the basename itself is the fallback (the id defaults
// to the dir name when module.toml has none).
func (m *Compositor) moduleIDForDir(dir string) string {
	for _, mod := range m.nav.modules {
		for _, l := range mod.layers {
			if filepath.Base(l.dir) == dir {
				return mod.id
			}
		}
	}
	return dir
}

// statusJumpToOwner is enter on a finding row (slice 2d): the Modules
// view opens with the nav cursor on the first owning module — the
// palette jump's idiom (focus to the workspace, the workspace follows).
func (m *Compositor) statusJumpToOwner(f *drift.Finding) tea.Cmd {
	owners := m.statusOwnerIDs(f)
	if len(owners) == 0 {
		return nil
	}
	m.switchView(viewModules)
	layer := "base"
	if f.Section == "orphans" {
		if strings.HasPrefix(f.Group, "users/") {
			layer = "user"
		}
		if strings.HasPrefix(f.Group, "hosts/") {
			layer = "host"
		}
	}
	if m.status.read != nil && m.status.read.Plan != nil {
		plan := m.status.read.Plan
		switch f.Section {
		case "dotfiles":
			home, _ := os.UserHomeDir()
			for _, e := range plan.Dotfiles.Entries {
				if e.Module == owners[0] && e.Layer != "" && (e.Target == f.Item || expandHome(e.Target, home) == f.Item || executil.ShortenHomeWith(e.Target, home) == f.Item) {
					layer = e.Layer
					break
				}
			}
		case "mounts":
			home, _ := os.UserHomeDir()
			for _, e := range plan.Mounts.Entries {
				if e.Module == owners[0] && e.Layer != "" && (e.Spec.Destination == f.Item || executil.ShortenHomeWith(e.Spec.Destination, home) == f.Item) {
					layer = e.Layer
					break
				}
			}
		}
	}
	m.jumpToModule(owners[0], layer)
	m.focus = focusWork
	return m.syncWorkspace()
}

// statusApplyOwners is P's scope override on the Status view (slice 2d):
// the selected finding's owners beat the yank snapshot. Nil off the
// Status view or on a row without a finding — the yank snapshot stands.
func (m *Compositor) statusApplyOwners() []string {
	if m.view != viewStatus {
		return nil
	}
	if f := m.statusFindingAt(); f != nil {
		return m.statusOwnerIDs(f)
	}
	return nil
}

// statusKey is the Status view's viewHook: the pane movement keys (they
// live in the one binding table) drive the findings cursor, and enter on
// a finding jumps to its first owning module on the Modules view. With
// the detail pane focused the same keys scroll the detail instead
// (0111). P is a "both" binding: it never reaches this hook — its
// Status-view scope override lives in startApply (statusApplyOwners),
// keeping the one apply path.
func (m *Compositor) statusKey(s string) (tea.Cmd, bool) {
	page := m.h - 8 // pane content height (layout: 6 chrome lines + 2 border)
	if s == "/" {
		return m.openQuickFilter(), true // 0148: the focused panel's quickfilter
	}
	if m.focus == focusWork {
		return m.statusDetailKey(s, page)
	}
	switch s {
	case "j", "down":
		m.statusMove(1)
	case "k", "up":
		m.statusMove(-1)
	case "pgdown":
		m.statusMove(page)
	case "pgup":
		m.statusMove(-page)
	case "home":
		m.statusHome()
	case "end":
		m.statusEnd()
	case "enter":
		if f := m.statusFindingAt(); f != nil {
			return m.statusJumpToOwner(f), true
		}
	default:
		return nil, false
	}
	return nil, true
}

// statusDetailKey scrolls the focused detail pane (0111): the movement
// keys walk the detail's own offset — the list panes' windowing idiom,
// without a cursor. The render clamps the offset against the content.
func (m *Compositor) statusDetailKey(s string, page int) (tea.Cmd, bool) {
	d := &m.status.dOffset
	switch s {
	case "j", "down":
		*d++
	case "k", "up":
		*d--
	case "pgdown":
		*d += page
	case "pgup":
		*d -= page
	case "home":
		*d = 0
	case "end":
		*d = len(m.statusDetailLines(m.w)) // overshoots; the render clamps
	default:
		return nil, false
	}
	if *d < 0 {
		*d = 0
	}
	return nil, true
}

// statusList renders the left pane: the findings list in its current
// state (not loaded / probing / loaded / failed).
func (m *Compositor) statusList(w, h int) string {
	s := &m.status
	switch {
	case s.read == nil && s.pending:
		return m.th.loading.Render(" probing…")
	case s.read == nil && s.loadErr != "":
		return m.th.errorMark.Render(" status read failed: " + firstLineOf(s.loadErr))
	case s.read == nil:
		return m.th.loading.Render(" not loaded")
	}
	var head []string
	if s.pending {
		head = append(head, m.th.loading.Render(" probing…"))
	}
	resume := "clean - next apply starts from the beginning"
	if s.read.State != nil && s.read.State.LastCompleted != "" {
		resume = fmt.Sprintf("last completed %q - next apply resumes after it", s.read.State.LastCompleted)
	}
	head = append(head, ansi.Truncate(m.th.meta.Render(" resume: "+resume), w, "…"))
	if len(s.scope) > 0 {
		head = append(head, m.th.meta.Render(" scope: "+strings.Join(s.scope, ", ")))
	}
	rows := m.statusRows()
	s.clamp(rows)
	avail := h - len(head)
	if s.listFilter.active() {
		avail-- // the query line takes the pane's last line (0148)
	}
	if avail < 1 {
		avail = 1
	}
	if s.cursor < s.offset {
		s.offset = s.cursor
	}
	if s.cursor >= s.offset+avail {
		s.offset = s.cursor - avail + 1
	}
	lines := head
	for i := s.offset; i < len(rows) && len(lines) < h; i++ {
		var line string
		if i == s.cursor && rows[i].sel {
			// The cursor bar replaces the row's leading space (the nav
			// idiom); the row's own hue survives inside it.
			line = m.th.cursorLine(rows[i].style.Render(strings.TrimPrefix(rows[i].text, " ")), w)
		} else {
			line = rows[i].style.Render(rows[i].text)
		}
		lines = append(lines, ansi.Truncate(line, w, ""))
	}
	if len(rows) == 0 && len(s.listFilter.query.buf) > 0 {
		lines = append(lines, m.th.disabledMark.MaxWidth(w).Render("  no findings match «"+s.listFilter.query.String()+"»"))
	}
	if s.listFilter.active() {
		lines = append(lines, s.listFilter.view(m.th, w))
	}
	return strings.Join(lines, "\n")
}

// statusPill renders a finding's state as a filled pill (0113): the
// state word on its role background, readable before the detail text.
func (m *Compositor) statusPill(f *drift.Finding) string {
	switch f.Status {
	case drift.OK:
		return m.th.pillOK.Render("ok")
	case drift.Unknown:
		return m.th.pillUnknown.Render("unknown")
	case drift.Unauthorized:
		return m.th.pillUnauthorized.Render("unauthorized")
	case drift.Unmanaged:
		return m.th.pillUnmanaged.Render("unmanaged")
	case drift.Warn:
		return m.th.pillWarn.Render("warn")
	default:
		return m.th.pillDrift.Render("drift")
	}
}

// diffLine colors one rendered diff line (0113): added lines green,
// removed lines red, headers and context plain. The +++ and --- file
// headers keep the plain treatment.
func diffLine(th theme, line string) string {
	switch {
	case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
		return th.successMark.Render(line)
	case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
		return th.errorMark.Render(line)
	}
	return line
}

// statusDetail renders the right pane: the selected finding's detail
// lines windowed to the pane height (0111) — the offset scrolls, a
// clipped side carries the overflow mark.
func (m *Compositor) statusDetail(w, h int) string {
	lines := m.statusDetailLines(w)
	s := &m.status
	if len(lines) == 0 {
		if len(s.detailFilter.query.buf) > 0 {
			lines = []string{m.th.disabledMark.MaxWidth(w).Render("  no lines match «" + s.detailFilter.query.String() + "»")}
		} else {
			return ""
		}
	}
	if s.detailFilter.active() {
		h-- // the query line takes the pane's last line (0148)
	}
	if top := len(lines) - h; s.dOffset > top {
		s.dOffset = max(0, top)
	}
	out := strings.Join(detailWindow(m.th, lines, s.dOffset, h), "\n")
	if s.detailFilter.active() {
		out += "\n" + s.detailFilter.view(m.th, w)
	}
	return out
}

// statusDetailLines builds the detail pane's lines: the selected
// finding's module, item, state, and detail; for a copy-mode dotfile
// finding the live diff. The all-OK row shows its count.
func (m *Compositor) statusDetailLines(w int) []string {
	s := &m.status
	if s.read == nil {
		return nil
	}
	rows := m.statusRows()
	if s.cursor >= len(rows) {
		return nil
	}
	row := rows[s.cursor]
	var lines []string
	kv := func(k, v string) {
		if v == "" {
			return
		}
		lines = append(lines, ansi.Truncate(m.th.rowKey.Render(fmt.Sprintf(" %-8s", k+":"))+" "+m.th.rowText.Render(v), w, ""))
	}
	if row.okCount > 0 {
		lines = append(lines, m.th.detailLine("ok", w))
		lines = append(lines, m.th.pillOK.Render("ok")+" "+m.th.rowText.Render("all "+strconv.Itoa(row.okCount)+" checks passed"))
		return filterLines(lines, s.detailFilter.query.String())
	}
	f := row.finding
	if f == nil {
		return nil
	}
	// The detail pane opens with a header strip and a status pill
	// (0113): the section and item name the finding before its fields.
	item := executil.ShortenHome(f.Item)
	lines = append(lines, m.th.detailLine(f.Section+" · "+item, w))
	lines = append(lines, m.statusPill(f))
	kv("module", f.Module)
	kv("item", item)
	kv("state", f.Status.String())
	kv("detail", f.Detail)
	if f.Section == "dotfiles" {
		for _, e := range s.diffs {
			if e.Target != f.Item && executil.ShortenHome(e.Target) != item {
				continue
			}
			var db strings.Builder
			if err := service.RenderDiff(&db, []service.DiffEntry{e}, "internal", false); err == nil {
				for _, line := range strings.Split(strings.TrimRight(db.String(), "\n"), "\n") {
					lines = append(lines, ansi.Truncate(diffLine(m.th, line), w, ""))
				}
			}
			break
		}
	}
	return filterLines(lines, s.detailFilter.query.String())
}
