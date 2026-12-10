package tui

// The compositor (issue 0073): one full-screen base shell — header,
// nav, workspace, footer — plus a stack of modal layers over it. The top
// layer owns all input while open; the base keeps rendering underneath,
// dimmed. esc is owned here, not by individual views: it pops the top
// layer — modal first, then edit mode, then focus back to the nav. This
// kills the per-view input fallthrough class of bug by construction.

import (
	"errors"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/thedataflows/dotdrift/internal/executil"
	"github.com/thedataflows/dotdrift/internal/facts"
	"github.com/thedataflows/dotdrift/internal/service"
)

// paneFocus names the base panes; exactly one is focused at a time.
type paneFocus int

const (
	focusNav paneFocus = iota
	focusWork
)

// modal is one layer over the base. The compositor owns esc (pop); every
// other message goes to the top modal's update.
type modal interface {
	view(w, h int) string
	update(msg tea.Msg) tea.Cmd
}

// Footer chrome messages: any operation over ~200ms announces itself with
// opStartedMsg and reports with opFinishedMsg — the note carries the op's
// end mark, ✓ on success and ✗ on failure (0111). A success note fades
// after msgFadeAfter; a failure persists until the next user action.
type opStartedMsg struct{ name string }
type opFinishedMsg struct {
	note string
	err  error
}
type msgFadeMsg struct{ token int }
type spinTickMsg struct{}

// filterSettleMsg is the nav filter's debounce tick (0101): a query
// change moves the cursor on every keystroke, but syncing the workspace
// per keystroke would read a layer file per character — the last tick
// wins and syncs once typing settles.
type filterSettleMsg struct{ seq int }

const (
	msgFadeAfter      = 4 * time.Second
	spinInterval      = 100 * time.Millisecond
	filterSettleAfter = 300 * time.Millisecond
)

var spinFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

var stripANSIRe = regexp.MustCompile(`\x1b\[[0-9;:?]*[a-zA-Z]`)

// navLoadedMsg carries the modules read (T-tui-nav).
type navLoadedMsg struct {
	read *service.ModulesRead
	err  error
}

// Compositor is the M15 shell model.
type Compositor struct {
	th     theme
	isDark bool
	w, h   int

	area Reads

	nav   navModel
	ws    workspaceModel
	focus paneFocus

	// view is the active base view on the view row (0107); stale marks
	// the views whose data a write or apply outlived (markStale);
	// profile is the Profile view's read state (slice 1c), status the
	// Status view's (0108 slice 2c), planv the Plan view's (0109
	// slice 3).
	view     viewKind
	stale    [viewCount]bool
	staleSeq [viewCount]int // bumps on every markStale: a read started before a mark must not clear it (0108 fix)
	profile  profileModel
	status   statusModel
	planv    planViewModel

	modals []modal

	// afterPop is set by a modal's answer and runs after the modal pops
	// (conflict reload, gated apply start). Deferred as a func: pushing
	// the next modal must not happen before the pop.
	afterPop func() tea.Cmd

	// Apply wiring (T-tui-modals): the launcher and the sudo checker are
	// injected seams (no real sudo near tests); send is the program's
	// Send, set by Run, for the handover bridge.
	applyFor      func(*facts.Facts) ApplyLauncher
	sudoCheck     func(pw []byte) error
	send          func(tea.Msg)
	applyGating   bool // serializes the options, preview, and start chain
	apply         *applyRunState
	applyPreviews []service.StepPreview
	applyModules  []string          // the scope P pressed with: the yank set (0093), or a Status finding's owners (0108 2d)
	applyOpts     service.ApplyOpts // the options gate's snapshot (0110): Force, Backup, Sections
	pumpNoBlock   bool              // tests: the event pump never blocks a settle loop

	// paletteRecents: the palette's last-8 selections, session-only.
	paletteRecents []string

	// writesFor builds the writes area (T-tui-keymap's w menu);
	// modulesRead keeps the last modules read for the restore index.
	writesFor   func(*facts.Facts) Writes
	modulesRead *service.ModulesRead

	// lastClick tracks the workspace double-click (edit) gesture.
	lastClickRow int
	lastClickAt  time.Time

	// pendTab is the layer dir a just-finished override (O, 0082) wants
	// the workspace on; the nav reload that reveals it consumes it.
	pendTab string

	// Layer reads (T-tui-workspace): layerFor builds the 0065 config seam
	// once facts land; reader is the cached instance.
	layerFor func(*facts.Facts) LayerReader
	reader   LayerReader
	facts    *facts.Facts

	// Header chrome.
	root     string
	host     string
	user     string
	applying bool

	// store is the 0065 file-scoped draft ledger: layer dir → draft.
	store map[string]*wsDraft

	// Footer chrome.
	op       string
	spinIdx  int
	message  string
	msgErr   bool
	msgToken int

	// filterSeq sequences the nav filter's settle ticks (0101): only the
	// latest tick syncs the workspace.
	filterSeq int

	help help.Model
}

// NewCompositor builds the shell over a profile root. layerFor builds
// the workspace's layer reader once facts land (nil: the workspace shows
// identity placeholder text only).
func NewCompositor(area Reads, root string, layerFor func(*facts.Facts) LayerReader) *Compositor {
	return &Compositor{
		th:       newTheme(true), // corrected by BackgroundColorMsg
		area:     area,
		root:     root,
		layerFor: layerFor,
		help:     help.New(),
		isDark:   true,
		nav:      navModel{pending: true},
		store:    map[string]*wsDraft{},
	}
}

// SetWrites wires the writes-area seam for the w menu (the adapter in
// cmd; tests set the field directly).
func (m *Compositor) SetWrites(writesFor func(*facts.Facts) Writes) {
	m.writesFor = writesFor
}

// SetApply wires the apply launcher and sudo checker seams (the adapter
// in cmd; tests set the fields directly).
func (m *Compositor) SetApply(applyFor func(*facts.Facts) ApplyLauncher, sudoCheck func([]byte) error) {
	m.applyFor = applyFor
	m.sudoCheck = sudoCheck
}

// Run starts the program full-screen (altscreen is set on every View).
func (m *Compositor) Run() error {
	p := tea.NewProgram(m)
	m.send = p.Send
	_, err := p.Run()
	return err
}

func (m *Compositor) Init() tea.Cmd {
	return m.reloadNav()
}

// reloadNav re-runs the startup profile read (0082): manage writes
// return it so the nav tree shows the new directory without a restart.
func (m *Compositor) reloadNav() tea.Cmd {
	if m.area == nil {
		return nil
	}
	return func() tea.Msg {
		r, err := m.area.Modules(m.root, nil)
		return navLoadedMsg{read: r, err: err}
	}
}

func (m *Compositor) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		// The footer hints truncate to the frame (0107 fix round 1): an
		// unset help width renders every binding, and JoinVertical then
		// pads the whole frame to the footer's length. footerView
		// prepends one space.
		m.help.SetWidth(msg.Width - 1)
		_, _, paneH := m.layout()
		m.nav.bodyH, m.ws.bodyH = paneH-2, paneH-2 // the panes' content height
		return m, nil
	case tea.BackgroundColorMsg:
		m.isDark = msg.IsDark()
		m.th = newTheme(m.isDark)
		return m, nil
	case navLoadedMsg:
		sel := m.nav.selected()
		m.nav.pending = false
		if msg.err != nil {
			m.nav.loadErr = msg.err.Error()
		} else {
			m.nav.modules = navModules(msg.read)
			m.nav.loadErr = ""
			m.nav.pruneYanked() // 0093: a deleted module loses its yank
			if f := msg.read.Facts; f != nil {
				m.host, m.user = f.Hostname, f.Username
				m.facts = f
			}
		}
		m.modulesRead = msg.read
		m.stale[viewModules] = false // the fresh nav read clears the mark
		m.nav.restore(sel)
		if dir := m.pendTab; dir != "" && sel.moduleID != "" {
			// An override just landed (O, 0082): refresh the module's
			// tabs from the fresh read, sit on the new layer, and pull
			// the nav cursor onto its child row.
			m.pendTab = ""
			for i := range m.nav.modules {
				if m.nav.modules[i].id == sel.moduleID {
					m.ws.tabs = m.nav.modules[i].layers
				}
			}
			for i, t := range m.ws.tabs {
				if t.dir == dir {
					m.ws.active = i
				}
			}
			m.syncNavToActiveLayer()
		}
		return m, m.syncWorkspace()
	case profileLoadedMsg:
		// 0107 slice 1c: the Profile view's light read landed — the
		// fresh data clears the view's stale mark either way.
		m.profile.pending = false
		if msg.err != nil {
			m.profile.loadErr = msg.err.Error()
		} else {
			m.profile.read = msg.read
			m.profile.loadErr = ""
		}
		m.stale[viewProfile] = msg.err != nil || m.staleSeq[viewProfile] != m.profile.seq
		return m, nil
	case writeFinishedMsg:
		if msg.err == nil {
			m.markReadViewsStale()
		}
		for _, modal := range m.modals {
			if d, ok := modal.(*dialogModal); ok {
				return m, d.update(msg)
			}
		}
		if msg.err == nil {
			return m, m.reloadNav()
		}
		return m, nil
	case statusPlanMsg:
		// 0108 slice 2c: the Status view's plan check landed — the
		// elevation gate or the read follows.
		return m, m.statusPlanChecked(msg)
	case statusLoadedMsg:
		return m, m.statusLoaded(msg)
	case planLoadedMsg:
		// 0109 slice 3: the Plan view's read landed.
		return m, m.planLoaded(msg)
	case layerLoadedMsg:
		if msg.dir != m.ws.activeDir() {
			return m, nil // stale: the cursor moved on
		}
		m.ws.pending = false
		var se *service.SchemaError
		switch {
		case errors.As(msg.err, &se):
			m.ws.setSchemaError(msg.err)
		case msg.err != nil:
			m.ws.loadErr = msg.err.Error()
		default:
			m.ws.loadErr = ""
			m.ws.setRead(msg.read)
		}
		m.attachDraft()
		return m, nil
	case saveFinishedMsg:
		return m, m.saveFinished(msg)
	case opStartedMsg:
		m.op = msg.name
		m.message, m.msgErr = "", false
		m.msgToken++
		return m, m.spinTick()
	case opFinishedMsg:
		m.op = ""
		mark := "✓ "
		if msg.err != nil {
			mark = "✗ "
		}
		m.message, m.msgErr = mark+msg.note, msg.err != nil
		m.msgToken++
		if m.msgErr {
			return m, nil
		}
		tok := m.msgToken
		return m, tea.Tick(msgFadeAfter, func(time.Time) tea.Msg { return msgFadeMsg{tok} })
	case msgFadeMsg:
		if msg.token == m.msgToken && !m.msgErr {
			m.message = ""
		}
		return m, nil
	case spinTickMsg:
		if m.op == "" {
			return m, nil
		}
		m.spinIdx++
		return m, m.spinTick()
	case filterSettleMsg:
		if msg.seq != m.filterSeq {
			return m, nil // superseded by a newer keystroke
		}
		return m, m.syncWorkspace()
	}

	// Apply session messages are compositor-level, not modal input: they
	// flow while the detail inspector (or any modal) is open.
	switch msg := msg.(type) {
	case applyPreviewMsg:
		return m, m.applyPreview(msg)
	case applyStartedMsg:
		return m, m.applyStarted(msg)
	case applyEventMsg:
		return m, m.applyEvent(msg)
	case applyTickMsg:
		if m.applying {
			return m, m.waitApplyEvent()
		}
		return m, nil
	case applyDrainedMsg:
		return m, m.applyDrained()
	case applyWaitedMsg:
		return m, m.applyWaited(msg)
	case planPreviewMsg:
		m.modals = append(m.modals, &planModel{th: m.th, previews: msg.previews, err: msg.err, scoped: msg.scoped})
		return m, nil
	case applyHandoverMsg:
		return m, tea.ExecProcess(msg.cmd, func(err error) tea.Msg {
			msg.done <- err
			return applyHandoverDoneMsg{}
		})
	}

	// The modal stack owns all other input; esc pops the top layer. A
	// modal reporting finished() pops itself after its answer.
	if len(m.modals) > 0 {
		if k, ok := msg.(tea.KeyPressMsg); ok && k.String() == "esc" {
			top := m.modals[len(m.modals)-1]
			// 0094: a modal with an inner state to back out of (the
			// picker's filter or location bar) handles the first esc
			// itself; only an unhandled esc pops.
			if eh, ok := top.(interface{ onEsc() bool }); ok && eh.onEsc() {
				return m, nil
			}
			if cm, ok := top.(interface{ cancel() }); ok {
				cm.cancel() // the elevation prompt's esc aborts the gated op
			}
			m.modals = m.modals[:len(m.modals)-1]
			// A cancel may schedule a follow-up like an answer does
			// (0108: the declined status gate runs the read unelevated).
			if m.afterPop != nil {
				fn := m.afterPop
				m.afterPop = nil
				return m, fn()
			}
			return m, nil
		}
		// ? opens help even over a modal — except where ? is content:
		// the elevation prompt (a password character) and modals that
		// own a text input right now (0094: the multi-line editor,
		// the picker's filter and location bar).
		if k, ok := msg.(tea.KeyPressMsg); ok && k.String() == "?" {
			top := m.modals[len(m.modals)-1]
			_, isElevation := top.(*elevationModel)
			owns := false
			if to, ok := top.(interface{ ownsText() bool }); ok {
				owns = to.ownsText()
			}
			if !isElevation && !owns {
				m.openHelp()
				return m, nil
			}
		}
		top := m.modals[len(m.modals)-1]
		cmd := top.update(msg)
		if fm, ok := top.(interface{ finished() bool }); ok && fm.finished() {
			m.modals = m.modals[:len(m.modals)-1]
			if m.afterPop != nil {
				fn := m.afterPop
				m.afterPop = nil
				return m, fn()
			}
		}
		return m, cmd
	}

	// Edit mode owns all keys while a field input is active (? still
	// opens help).
	if m.ws.editing != nil {
		if p, ok := msg.(tea.PasteMsg); ok {
			m.pasteEdit(p.Content) // 0091: bracketed paste is a message, not keys
			return m, nil
		}
		if k, ok := msg.(tea.KeyPressMsg); ok {
			if k.String() == "?" {
				m.openHelp()
				return m, nil
			}
			if k.String() == "ctrl+c" {
				return m, m.quit() // 0146: quit, like at the base level
			}
			return m, m.editKey(k)
		}
		return m, nil
	}

	// The nav filter's typing mode owns key input while active (0081):
	// ? is a query character there, like in the palette. Other messages
	// (mouse) fall through to the base handlers.
	if m.nav.filtering {
		if p, ok := msg.(tea.PasteMsg); ok {
			// 0091: paste extends the query like typed text.
			want := m.nav.selected().moduleID
			m.nav.query.insertRunes(pasteRunes(p.Content))
			m.nav.refilter(want)
			return m, m.debouncedSyncWorkspace()
		}
		if k, ok := msg.(tea.KeyPressMsg); ok {
			if k.String() == "ctrl+c" {
				return m, m.quit() // 0146: quit, like at the base level
			}
			return m, m.navFilterKey(k)
		}
	}

	// A read view's quickfilter typing mode owns key input while
	// active (0148), on the nav filter's pattern.
	if f := m.typingFilter(); f != nil {
		if p, ok := msg.(tea.PasteMsg); ok {
			f.query.insertRunes(pasteRunes(p.Content))
			m.afterFilterChange(f)
			return m, nil
		}
		if k, ok := msg.(tea.KeyPressMsg); ok {
			if k.String() == "ctrl+c" {
				return m, m.quit() // 0146: quit, like at the base level
			}
			return m, m.quickFilterKey(k)
		}
	}

	// Mouse on the base panes.
	switch msg.(type) {
	case tea.MouseWheelMsg, tea.MouseClickMsg:
		return m, m.baseMouse(msg)
	}

	if k, ok := msg.(tea.KeyPressMsg); ok {
		return m.handleKey(k)
	}
	return m, nil
}

func (m *Compositor) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	// Any user action clears a persistent failure message.
	if m.msgErr {
		m.message, m.msgErr = "", false
	}
	if msg.String() == "esc" {
		// The compositor's base esc rule: an applied nav filter clears
		// first (0081), then focus returns to the nav.
		if len(m.nav.query.buf) > 0 {
			m.nav.clearFilter()
			return m, m.syncWorkspace()
		}
		// An applied quickfilter in the focused read-view panel clears
		// the same way (0148).
		if f := m.paneFilterFor(m.focus); f != nil && len(f.query.buf) > 0 {
			f.clear()
			m.afterFilterChange(f)
			return m, nil
		}
		if m.focus != focusNav {
			m.focus = focusNav
		}
		return m, nil
	}
	if cmd, ok := m.dispatchKey(msg.String()); ok {
		return m, cmd
	}
	return m, nil
}

// cycleLayer advances the active layer tab (base → user → host, wrapping)
// and pulls the nav cursor along — the two never disagree.
func (m *Compositor) cycleLayer() tea.Cmd {
	if len(m.ws.tabs) == 0 {
		return nil
	}
	m.ws.active = (m.ws.active + 1) % len(m.ws.tabs)
	m.syncNavToActiveLayer()
	return m.loadLayer()
}

// syncNavToActiveLayer moves the nav cursor onto the active layer tab's
// child row, expanding the module when needed.
func (m *Compositor) syncNavToActiveLayer() {
	if m.ws.moduleID == "" || m.ws.active >= len(m.ws.tabs) {
		return
	}
	if m.nav.expanded == nil {
		m.nav.expanded = map[string]bool{}
	}
	m.nav.expanded[m.ws.moduleID] = true
	want := m.ws.tabs[m.ws.active]
	for i, r := range m.nav.rows() {
		if r.moduleID == m.ws.moduleID && r.layer == want.layer && r.dir == want.dir {
			m.nav.cursor = i
			return
		}
	}
}

// debouncedSyncWorkspace schedules the workspace sync for when the nav
// filter's query settles (0101): typing moves the cursor per keystroke,
// but a per-keystroke layer read is waste. The last tick wins.
func (m *Compositor) debouncedSyncWorkspace() tea.Cmd {
	m.filterSeq++
	seq := m.filterSeq
	return tea.Tick(filterSettleAfter, func(time.Time) tea.Msg { return filterSettleMsg{seq} })
}

// syncWorkspace points the workspace at the nav selection — the two never
// disagree — and schedules the layer read when the target file changed.
func (m *Compositor) syncWorkspace() tea.Cmd {
	sel := m.nav.selected()
	if sel.moduleID == "" {
		m.ws = workspaceModel{}
		return nil
	}
	if sel.moduleID != m.ws.moduleID {
		m.ws = workspaceModel{moduleID: sel.moduleID, placeholder: sel.moduleID, bodyH: m.ws.bodyH}
		for i := range m.nav.modules {
			mod := &m.nav.modules[i]
			if mod.id != sel.moduleID {
				continue
			}
			m.ws.tabs = mod.layers
			for _, l := range mod.layers {
				if l.super {
					m.ws.needsRoot = true
				}
			}
		}
	}
	if sel.layer != "" {
		m.ws.placeholder = sel.moduleID + " · " + sel.label
		for i, t := range m.ws.tabs {
			if t.layer == sel.layer && t.dir == sel.dir {
				m.ws.active = i
			}
		}
	} else {
		m.ws.placeholder = sel.moduleID
		m.ws.active = 0
	}
	m.attachDraft()
	return m.loadLayer()
}

// attachDraft points the workspace at the active layer's draft (if any)
// and re-renders from it — drafts survive navigation and layer switches
// because the store is keyed by file, not by selection.
func (m *Compositor) attachDraft() {
	d := m.store[m.ws.activeDir()]
	m.ws.draft = d
	m.ws.editing = nil
	switch {
	case d == nil:
		// Rows already reflect the landed read (or the placeholder).
	case d.cfg != nil:
		m.ws.schemaErr = nil
		m.ws.rows = wsRows(d.cfg, m.ws.needsRoot)
	default: // raw-mode draft: the file is still broken
		m.ws.rows = rawRows(d.raw)
	}
	if m.ws.cursor >= len(m.ws.rows) {
		m.ws.cursor = max(0, len(m.ws.rows)-1)
	}
}

// dirtyDrafts counts the store's drafts that hold staged changes.
func (m *Compositor) dirtyDrafts() int {
	n := 0
	for _, d := range m.store {
		if d.dirty() {
			n++
		}
	}
	return n
}

// draftMarks derives the nav/header dirty marker set from the store.
// A fully undone draft is clean — it holds only a redo stack.
func (m *Compositor) draftMarks() map[string]bool {
	if len(m.store) == 0 {
		return nil
	}
	marks := make(map[string]bool, len(m.store))
	for dir, d := range m.store {
		if d.dirty() {
			marks[dir] = true
		}
	}
	return marks
}

// loadLayer schedules a read of the active layer file through the 0065
// seam. No reader (nil layerFor): the workspace keeps its placeholder.
func (m *Compositor) loadLayer() tea.Cmd {
	dir := m.ws.activeDir()
	if m.layerFor == nil || dir == "" {
		return nil
	}
	if dir == m.ws.loadedDir {
		return nil // already showing this file
	}
	m.ws.pending = true
	return func() tea.Msg {
		if m.reader == nil {
			m.reader = m.layerFor(m.facts)
		}
		r, err := m.reader.ReadModuleLayer(dir)
		return layerLoadedMsg{dir: dir, read: r, err: err}
	}
}

// quit implements q: a dirty draft ledger asks first; a clean shell
// quits directly. During an apply the footer redirects to the detail
// modal's ctrl+c (quitting mid-run is the cancel flow, not a shortcut).
func (m *Compositor) quit() tea.Cmd {
	if m.applying {
		m.message, m.msgErr = "apply running — a opens the detail, ctrl+c cancels", false
		return nil
	}
	if m.dirtyDrafts() == 0 {
		return tea.Quit
	}
	m.modals = append(m.modals, &confirmModel{
		th:    m.th,
		title: "quit with unsaved drafts?",
		body: []string{
			strconv.Itoa(m.dirtyDrafts()) + " file(s) with unsaved changes",
			"drafts live in memory only — quitting loses them",
		},
		onAnswer: func(ok bool) {
			if ok {
				m.afterPop = func() tea.Cmd { return tea.Quit }
			}
		},
	})
	return nil
}

func (m *Compositor) spinTick() tea.Cmd {
	return tea.Tick(spinInterval, func(time.Time) tea.Msg { return spinTickMsg{} })
}

// ShortHelp implements help.KeyMap: the hints render from the binding
// table, so the footer cannot drift. The focused pane shows its primary
// verbs (resolved through the table, never a second copy of the help
// text) plus the shared escapes; the full table stays under ?. Scrolling
// yields the footer to the verbs — arrows are universally known, enter
// and a were not (0078).
func (m *Compositor) ShortHelp() []key.Binding {
	if m.ws.editing != nil {
		return []key.Binding{
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "commit")),
			key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
			key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "help")),
		}
	}
	pane := "nav"
	primary := []string{"enter"}
	if m.focus == focusWork {
		pane = "work"
		primary = []string{"enter", "a", "d", "ctrl+s"}
		if m.ws.draft.dirty() {
			primary = append(primary, "ctrl+z")
		}
	}
	byKey := map[string]keyTableEntry{}
	for _, b := range keyTable(m) {
		if b.pane == pane || b.pane == "both" || b.pane == "read" {
			if _, ok := byKey[b.key]; !ok {
				byKey[b.key] = b
			}
		}
	}
	var out []key.Binding
	add := func(k, h string) {
		out = append(out, key.NewBinding(key.WithKeys(k), key.WithHelp(k, h)))
	}
	if m.view != viewModules {
		// Off the Modules view only the "both" bindings live (0107):
		// hint the view keys and the shared verbs, all resolved from
		// the table — a dead pane verb never reaches the footer. The
		// number jumps stay in ? — the full list runs past the frame
		// width, and truncation must not eat p/P/?/q (fix round 1).
		for _, k := range []string{"enter", "tab", "r", "p", "P", "?", "q"} {
			if b, ok := byKey[k]; ok {
				add(b.key, b.help)
			}
		}
		return out
	}
	for _, k := range primary {
		if b, ok := byKey[k]; ok {
			add(b.key, b.help)
		}
	}
	// "/" is pane-scoped (nav filter, work palette, 0081): its help
	// resolves from the table like every other verb's.
	if b, ok := byKey["/"]; ok {
		add(b.key, b.help)
	}
	for _, k := range []struct{ key, help string }{{"?", "help"}, {"q", "quit"}} {
		add(k.key, k.help)
	}
	return out
}

// FullHelp implements help.KeyMap.
func (m *Compositor) FullHelp() [][]key.Binding { return [][]key.Binding{m.ShortHelp()} }

func (m *Compositor) View() tea.View {
	var content string
	if m.w < minWidth || m.h < minHeight {
		content = m.th.viewTitle.Render(" terminal too small for the shell (need 60x12)")
	} else if len(m.modals) > 0 {
		content = m.compositedFrame()
	} else {
		content = m.baseFrame()
	}
	v := tea.NewView(content)
	v.AltScreen = true
	return v
}

// compositedFrame renders the dimmed base with the top modal centered over
// it — the golden-pinned final frame.
func (m *Compositor) compositedFrame() string {
	dimmed := m.th.dimBase.Render(stripANSIRe.ReplaceAllString(m.baseFrame(), ""))
	box := m.modals[len(m.modals)-1].view(m.w, m.h)
	x := max((m.w-lipgloss.Width(box))/2, 0)
	y := max((m.h-lipgloss.Height(box))/2, 0)
	canvas := lipgloss.NewCanvas(max(m.w, 1), max(m.h, 1))
	canvas.Compose(lipgloss.NewCompositor(
		lipgloss.NewLayer(dimmed),
		lipgloss.NewLayer(box).X(x).Y(y),
	))
	return canvas.Render()
}

// baseFrame is header + view row + body + footer at the current size.
// The Modules body is the two panes, untouched; another view renders
// its own body. In lipgloss v2 a style's Width/Height include the
// border, so pane content gets the outer dimensions minus two — a view
// handed the outer size overflows the box (the workspace-all golden
// caught this).
func (m *Compositor) baseFrame() string {
	navW, workW, paneH := m.layout()
	var body string
	if m.view == viewModules {
		// Each pane fills its slot and the content the pane's full
		// inner width (slot minus border): no right padding (0145).
		left := m.pane(m.focus == focusNav, navW, paneH, m.nav.view(navW-2, paneH-2, m.th, m.draftMarks()))
		right := m.pane(m.focus == focusWork, workW, paneH, m.ws.view(workW-2, paneH-2, m.th))
		body = lipgloss.JoinHorizontal(lipgloss.Top, left, right)
	} else {
		body = m.viewBody(paneH)
	}
	return lipgloss.JoinVertical(lipgloss.Left,
		ansi.Truncate(m.headerView(), m.w, "…"),
		"", // one empty line above the tabs (issue 0147)
		m.viewRow(),
		body,
		m.footerView(),
	)
}

// layout returns the nav and workspace total widths and the pane content
// height: header 1 line, tab bar 2 lines (tabs + rule), footer 2 lines,
// pane borders 2 rows.
func (m *Compositor) layout() (navW, workW, paneH int) {
	navW = m.w * 3 / 10
	navW = min(max(navW, 22), 44)
	// h-8: header, the blank line above the tabs (0147), the tab
	// bar and its rule, the footer, and the frame's spare lines.
	return navW, m.w - navW, m.h - 8
}

func (m *Compositor) pane(focused bool, w, h int, content string) string {
	st := m.th.unfocusedBorder
	if focused {
		st = m.th.focusedBorder
	}
	return st.Width(w).Height(h).MaxWidth(w + 2).MaxHeight(h + 2).Render(content)
}

func (m *Compositor) headerView() string {
	root := executil.ShortenHome(m.root)
	context := ""
	if m.host != "" {
		context = " · host " + m.host + " · user " + m.user
	}
	badges := ""
	if n := m.dirtyDrafts(); n > 0 {
		badges += "  " + m.th.dirtyMark.Render("● "+strconv.Itoa(n))
	}
	if m.applying {
		badges += m.th.applyBadge.Render("  ▶ apply")
	}
	if ansi.StringWidth(" dotdrift · "+root+context+badges) > m.w {
		root = "…/" + filepath.Base(root)
	}
	return m.th.headerTitle.Render(" dotdrift") +
		m.th.headerContext.Render(" · "+root+context) + badges
}

func (m *Compositor) footerView() string {
	// The footer is plain text (0124): no background slab — the
	// help segments carry only foreground through the help styles.
	m.help.Styles.ShortKey = m.th.helpKey
	m.help.Styles.ShortDesc = m.th.helpDesc
	m.help.Styles.ShortSeparator = m.th.helpDesc
	var slot string
	switch {
	case m.op != "":
		slot = " " + spinFrames[m.spinIdx%len(spinFrames)] + " " + m.op
	case m.message != "" && m.msgErr:
		slot = m.th.errorMark.Render(" " + m.message)
	case m.message != "":
		slot = m.th.successMark.Render(" " + m.message)
	default:
		slot = " "
	}
	return ansi.Truncate(slot, m.w, "…") + "\n" + ansi.Truncate(" "+m.help.View(m), m.w, "…")
}
