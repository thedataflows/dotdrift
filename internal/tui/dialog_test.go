package tui

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"
	"github.com/thedataflows/dotdrift/internal/facts"
	"github.com/thedataflows/dotdrift/internal/generate"
	"github.com/thedataflows/dotdrift/internal/service"
)

// The Profile dialogs (T-tui-writes): onboard, restore, and generate run
// their writes through the Writes interface only. The tests drive the
// dialog models directly, then one routing test proves the shell opens
// them and hands keys over.

// 0080 T-tui-value-color: a dialog row separates its fixed label (muted)
// from its value (bright); an empty field's placeholder hint stays dim,
// so filled vs unfilled reads by color and the parentheses together.
func TestDlgRow_labelValueHintColors(t *testing.T) {
	th := newTheme(true)

	typed := fieldRow(newDlgField("app", "shell"))
	typed.field.hint = "detected account"
	got := typed.renderRow(th, false)
	require.Contains(t, got, th.fieldLabel.Render("app"), "the label renders in the muted label style")
	require.Contains(t, got, th.rowText.Render("shell"), "the value renders in the bright value style")
	require.NotContains(t, got, th.disabledMark.Render("shell"), "a typed value is not dimmed")

	empty := fieldRow(newDlgField("paths", ""))
	empty.field.hint = "detected account"
	got = empty.renderRow(th, false)
	require.Contains(t, got, th.disabledMark.Render("(detected account)"), "the hint stays dim")
	require.NotContains(t, got, th.rowText.Render("(detected account)"), "a hint is not styled as a value")

	ch := choiceRow(newDlgChoice("layer", "base", "host", "user"))
	got = ch.renderRow(th, false)
	require.Contains(t, got, th.fieldLabel.Render("layer"))
	require.Contains(t, got, th.rowText.Render("base"))
	require.Contains(t, got, th.disabledMark.Render("(< > to change)"), "the cycle affordance stays dim")

	// 0131: the focused row shows the caret at the cursor; at the end
	// of the input the value itself keeps its style.
	focused := typed.renderRow(th, true)
	require.True(t, strings.HasPrefix(ansiRe.ReplaceAllString(focused, ""), "│"), "the focused row keeps the cursor bar")
	require.Contains(t, focused, th.rowText.Render("shell"), "the value keeps its style under the cursor treatment")
	require.Contains(t, focused, th.caretCell(" "), "the caret renders at the end of the input")
}

// 0142: a dialog row carries no extra leading space — the focused
// row's pipe sits next to the label (as in the Plan view, 0141) and a
// plain row keeps one space, so the label column never shifts.
func TestDlgRow_noLeadingSpace(t *testing.T) {
	th := newTheme(true)
	row := fieldRow(newDlgField("app", "shell"))

	focused := ansiRe.ReplaceAllString(row.renderRow(th, true), "")
	require.True(t, strings.HasPrefix(focused, "│app shell"),
		"the focused row renders pipe + label, got %q", focused)
	plain := ansiRe.ReplaceAllString(row.renderRow(th, false), "")
	require.Equal(t, " app shell", plain, "a plain row keeps one lead")
}

// 0131: a dialog field renders a fixed-width window of its value that
// follows the cursor, so long text does not stretch the modal and the
// arrow keys can reach text outside the visible window. The focused
// row shows the block caret at the cursor.
func TestDlgField_windowFollowsCursor(t *testing.T) {
	th := newTheme(true)
	f := newDlgField("paths", strings.Repeat("a", 30)+strings.Repeat("b", 30))
	row := fieldRow(f)
	plain := func() string { return ansiRe.ReplaceAllString(row.renderRow(th, true), "") }

	got := plain()
	require.Contains(t, got, strings.Repeat("b", 20), "the window shows the text at the cursor (the end)")
	require.NotContains(t, got, strings.Repeat("a", 20), "text far left of the window is not rendered")
	require.LessOrEqual(t, len([]rune(got)), 60, "the rendered row is bounded")
	require.Contains(t, row.renderRow(th, true), th.caretCell(" "), "the caret shows at the end of the input")

	for range 60 {
		f.left()
	}
	got = plain()
	require.Contains(t, got, strings.Repeat("a", 20), "the arrow keys reach the start of long text")
	require.NotContains(t, got, strings.Repeat("b", 20), "the window followed the cursor to the left")

	// 0133: a faded ... marks the edge where text continues — on the
	// right at the start position, on the left at the end position.
	require.Greater(t, strings.Index(got, "..."), strings.Index(got, "aaa"),
		"a right ... shows hidden text at the start position")
	f.set(strings.Repeat("a", 30) + strings.Repeat("b", 30))
	got = plain()
	require.Less(t, strings.Index(got, "..."), strings.Index(got, "bbb"),
		"a left ... shows hidden text at the end position")
}

// 0131: typing a long value must not stretch the modal.
func TestDialogModal_widthStableWhileTyping(t *testing.T) {
	d := newOnboardDialog(newFakeWrites(), "/profile")
	dm := &dialogModal{d: d, th: newTheme(true)}
	width := func() int {
		w := 0
		for _, line := range strings.Split(ansiRe.ReplaceAllString(dm.view(120, 40), ""), "\n") {
			w = max(w, len([]rune(line)))
		}
		return w
	}
	before := width()
	typeInto(t, d, strings.Repeat("x", 80))
	require.Equal(t, before, width(), "typing must not stretch the modal")
}

// fakeWrites records every write the dialogs attempt; it is the only
// writer the TUI can reach. Its methods write a short report through the
// caller's Out, the way the real service reports to the CLI.
type fakeWrites struct {
	onboardCalls []service.OnboardOpts
	onboardErr   error

	planCalls    []service.RestoreOpts
	plan         []service.RestorePlanItem
	planErr      error
	restoreCalls []service.RestoreOpts
	restoreErr   error

	selCalls  []generate.Selection
	selOut    generate.Selection
	selErr    error
	genCalls  []generate.Input
	genSels   []generate.Selection
	genRoots  []string
	genReport string
	genErr    error

	volSels  []generate.Selection
	volRoots []string
	volumes  []generate.Volume
	volErr   error
}

func newFakeWrites() *fakeWrites {
	return &fakeWrites{
		selOut:    generate.Selection{Layer: "host", Hostname: "filled", ModuleID: "mounts"},
		genReport: "generated modules/mounts",
	}
}

func (f *fakeWrites) Onboard(opts service.OnboardOpts) error {
	f.onboardCalls = append(f.onboardCalls, opts)
	if opts.Out != nil {
		if opts.DryRun {
			fmt.Fprint(opts.Out, "would onboard (dry run)")
		} else {
			fmt.Fprint(opts.Out, "onboarded")
		}
	}
	return f.onboardErr
}

func (f *fakeWrites) RestorePlan(opts service.RestoreOpts) ([]service.RestorePlanItem, error) {
	f.planCalls = append(f.planCalls, opts)
	return f.plan, f.planErr
}

func (f *fakeWrites) Restore(opts service.RestoreOpts) error {
	f.restoreCalls = append(f.restoreCalls, opts)
	if opts.Out != nil {
		fmt.Fprint(opts.Out, "restored")
	}
	return f.restoreErr
}

func (f *fakeWrites) GenerateSelection(sel generate.Selection) (generate.Selection, error) {
	f.selCalls = append(f.selCalls, sel)
	return f.selOut, f.selErr
}

func (f *fakeWrites) WriteGenerate(root string, sel generate.Selection, input generate.Input, out io.Writer) error {
	f.genCalls = append(f.genCalls, input)
	f.genSels = append(f.genSels, sel)
	f.genRoots = append(f.genRoots, root)
	fmt.Fprint(out, f.genReport)
	return f.genErr
}

func (f *fakeWrites) Volumes(root string, sel generate.Selection) ([]generate.Volume, error) {
	f.volRoots = append(f.volRoots, root)
	f.volSels = append(f.volSels, sel)
	return f.volumes, f.volErr
}

// dialogKey is the part of a dialog the tests type at.
type dialogKey interface {
	HandleKey(string) tea.Cmd
}

// typeInto types a string into the dialog's focused row.
func typeInto(t *testing.T, d dialogKey, s string) {
	t.Helper()
	for _, r := range s {
		d.HandleKey(string(r))
	}
}

// confirmRun answers the confirm gate, executes the returned command,
// and feeds the finishing message back into the dialog.
func confirmRun(t *testing.T, d dialog, name string) {
	t.Helper()
	cmd := d.HandleKey("y")
	require.NotNil(t, cmd, "confirming %s must return the run command", name)
	msg := cmd()
	fm, ok := msg.(writeFinishedMsg)
	require.True(t, ok, "%s run must finish with a writeFinishedMsg, got %T", name, msg)
	require.Equal(t, name, fm.key)
	d.applyFinished(fm)
}

// 0089: the confirm prompt renders only while the gate is armed —
// enter shows it, n hides it; before the gate the form has no y/n
// tail, and the armed footer names the gate's keys.
func TestOnboardDialog_gatePromptOnlyWhenArmed(t *testing.T) {
	d := newOnboardDialog(newFakeWrites(), "/profile")
	typeInto(t, d, "myapp")
	d.HandleKey("down")
	typeInto(t, d, "~/.config/app")
	th := newTheme(true)
	require.NotContains(t, d.View(th), "y/n", "no confirm tail before the gate arms")
	d.HandleKey("enter")
	require.Contains(t, d.View(th), "run onboard?", "enter arms the gate and shows its prompt")
	require.Contains(t, d.View(th), "y runs", "the armed footer names the gate's keys")
	require.NotContains(t, d.View(th), "type to edit", "the form hint would lie while armed")
	d.HandleKey("n")
	require.NotContains(t, d.View(th), "y/n", "n disarms the gate and hides the prompt")
}

// The onboard dialog gates its run behind a confirm, carries the form and
// the dry-run choice onto the service call, and shows the report.
func TestOnboardDialog_confirmsAndDryRun(t *testing.T) {
	fake := newFakeWrites()
	d := newOnboardDialog(fake, "/profile")

	// Form: app, paths, layer choice moved to host, dry-run to yes.
	typeInto(t, d, "myapp")
	d.HandleKey("down")
	typeInto(t, d, "~/.config/app /etc/app.conf")
	d.HandleKey("down")
	d.HandleKey("right") // base -> host
	for range 6 {
		d.HandleKey("down")
	}
	d.HandleKey("right")

	// Enter opens the confirm gate; n backs out without running.
	d.HandleKey("enter")
	require.Contains(t, d.View(newTheme(true)), "y/n", "the confirm gate shows")
	d.HandleKey("n")
	require.Empty(t, fake.onboardCalls, "a refused confirm runs nothing")

	// Confirming runs the write with everything the form holds.
	d.HandleKey("enter")
	confirmRun(t, d, "onboard")
	require.Len(t, fake.onboardCalls, 1)
	o := fake.onboardCalls[0]
	require.Equal(t, "myapp", o.Module)
	require.Equal(t, []string{"~/.config/app", "/etc/app.conf"}, o.Paths)
	require.True(t, o.HostSet, "the host layer choice maps onto the overlay flag")
	require.True(t, o.DryRun, "the dry-run choice flows onto the call")
	require.Contains(t, d.View(newTheme(true)), "would onboard", "the report renders")
}

// The restore dialog resolves targets to generations, pins an older one,
// restores through the service, and skips a target that needs elevation.
func TestRestoreDialog_generationPicking(t *testing.T) {
	t.Setenv("HOME", "/home/cri")
	fake := newFakeWrites()
	target := "/home/cri/.config/app/config.toml"
	sys := "/etc/stiff.conf"
	fake.plan = []service.RestorePlanItem{
		{Target: target, Label: "modules/app/backups/g2", Gen: "g2"},
		{Target: sys, Label: "modules/app/backups/g1", Gen: "g1", Elevated: true},
	}
	index := map[string]map[string][]service.RestoreHit{
		target: {
			"/profile/modules/app": {
				{ModuleDir: "/profile/modules/app", Gen: "g2", Path: "/b/g2"},
				{ModuleDir: "/profile/modules/app", Gen: "g1", Path: "/b/g1"},
			},
		},
	}
	d := newRestoreDialog(fake, "/profile", func() (map[string]map[string][]service.RestoreHit, error) {
		return index, nil
	})

	typeInto(t, d, target+" "+sys)
	cmd := d.HandleKey("enter") // resolve
	require.NotNil(t, cmd, "resolving returns the plan command")
	msg := cmd()
	pm, ok := msg.(restorePlanMsg)
	require.True(t, ok, "resolve must finish with a restorePlanMsg, got %T", msg)
	require.Equal(t, fake.plan, pm.plan)
	d.applyPlan(pm)

	// The plan landed: both rows show, the elevated one names what it needs.
	view := d.View(newTheme(true))
	require.Contains(t, view, "~/.config/app/config.toml")
	require.Contains(t, view, "terminal", "an elevated target names the handover it needs")

	// Generation picking: the newest generation is the default (no Gen,
	// the service picks it); left selects the older one.
	d.HandleKey("left")
	d.HandleKey("enter")
	run := d.HandleKey("y")
	require.NotNil(t, run, "confirming restore returns the run command")
	fm, ok := run().(writeFinishedMsg)
	require.True(t, ok, "the restore run finishes with a writeFinishedMsg")
	d.applyFinished(fm)
	require.Len(t, fake.restoreCalls, 1, "only the user-writable target restores")
	o := fake.restoreCalls[0]
	require.Equal(t, []string{target}, o.Targets)
	require.Equal(t, "g1", o.Gen, "the picked generation pins the restore")
	require.NotNil(t, o.Handover, "the handover seam rides the call")
	require.Contains(t, d.View(newTheme(true)), "restored", "the report renders")
}

// The generate dialog picks the layer, assembles the shared generate
// input, and writes through the service — the same assembly path as the
// CLI (contract 15).
func TestGenerateDialog_layerChoice(t *testing.T) {
	fake := newFakeWrites()
	d := newGenerateDialog(fake, "/profile")

	// Layer: base -> host (the row under the kind row).
	d.HandleKey("down")
	d.HandleKey("right")
	// Mount fields: name, source, destination, type.
	d.HandleKey("down")
	typeInto(t, d, "data")
	d.HandleKey("down")
	typeInto(t, d, "UUID=abc")
	d.HandleKey("down")
	typeInto(t, d, "/mnt/data")
	d.HandleKey("down")
	typeInto(t, d, "vfat")

	d.HandleKey("enter")
	confirmRun(t, d, "generate")
	require.Len(t, fake.selCalls, 1)
	require.Equal(t, "host", fake.selCalls[0].Layer, "the layer choice flows onto the selection")
	require.Len(t, fake.genCalls, 1, "the module is written through the service")
	require.NotNil(t, fake.genCalls[0].Mounts, "the mounts builder assembled the input")
	require.Contains(t, fake.genCalls[0].Mounts, "data")
	require.Equal(t, "/profile", fake.genRoots[0])
	require.Contains(t, d.View(newTheme(true)), fake.genReport, "the summary renders")
}

// The dialogs open from the tree's action nodes, the stub text is gone,
// and typed keys reach the focused dialog.

// 0084: the plan resolution must land through the shell. Enter returns
// the resolve cmd, and the restorePlanMsg it produces has to reach the
// open dialog via Update — the dialog-level tests pin applyPlan; this
// one pins the delivery, then walks the run through the same path.
func TestRestoreDialog_planLandsThroughCompositor(t *testing.T) {
	t.Setenv("HOME", "/home/cri")
	target := "/home/cri/.config/app/config.toml"
	sys := "/etc/stiff.conf"
	_, c := wsShell(t, map[string]string{
		"modules/app/module.toml": "id = \"app\"\napp = \"app\"\n",
		// Real backup generations, so the dialog's index (restoreIndex
		// over the landed modules read) has generations to pin.
		"modules/app/backups/g2/home/cri/.config/app/config.toml": "gen two",
		"modules/app/backups/g1/home/cri/.config/app/config.toml": "gen one",
	})
	fake := newFakeWrites()
	fake.plan = []service.RestorePlanItem{
		{Target: target, Label: "modules/app/backups/g2", Gen: "g2"},
		{Target: sys, Label: "modules/app/backups/g1", Gen: "g1", Elevated: true},
	}
	c.writesFor = func(*facts.Facts) Writes { return fake }

	c = cpress(c, "right")             // focus the work pane (w is a work binding)
	c = cpress(c, "w")                 // the writes menu
	c = cpress(c, "down")              // restore
	c, _ = cstep(c, keyPress("enter")) // the menu pops, the dialog pushes
	require.NotEmpty(t, c.modals, "the restore dialog opens")
	top := c.modals[len(c.modals)-1].(*dialogModal)
	d := top.d.(*restoreDialog)

	for _, r := range target + " " + sys {
		c = cpress(c, string(r))
	}
	c, cmd := cstep(c, keyPress("enter"))
	msg := mustMsg(cmd)
	pm, ok := msg.(restorePlanMsg)
	require.True(t, ok, "enter returns the resolve cmd, got %T", msg)

	c, _ = cstep(c, pm) // the delivery — dropped before the 0084 fix
	require.True(t, d.resolved, "the plan lands through Update")
	view := ansiRe.ReplaceAllString(d.View(newTheme(true)), "")
	require.Contains(t, view, "~/.config/app/config.toml", "the plan rows render")
	require.Contains(t, view, "needs a terminal — run: dotdrift restore "+sys,
		"the elevated target names what it needs")
	require.Contains(t, view, "generation: newest", "the newest generation pins by default")

	c = cpress(c, "left") // pin the older generation on the first row
	require.Contains(t, ansiRe.ReplaceAllString(d.View(newTheme(true)), ""),
		"generation: g1", "the picked generation renders")

	c, _ = cstep(c, keyPress("enter")) // the confirm gate
	require.Contains(t, ansiRe.ReplaceAllString(d.View(newTheme(true)), ""), "y/n")
	c, cmd = cstep(c, keyPress("y"))
	msg = mustMsg(cmd)
	fm, ok := msg.(writeFinishedMsg)
	require.True(t, ok, "confirming returns the run cmd, got %T", msg)
	_, reload := cstep(c, fm)
	require.Nil(t, reload, "restore touches no profile dir — no nav reload")
	require.Len(t, fake.restoreCalls, 1, "only the user-writable target restores")
	require.Equal(t, "g1", fake.restoreCalls[0].Gen, "the pinned generation rides the call")
	require.Contains(t, ansiRe.ReplaceAllString(d.View(newTheme(true)), ""), "restored",
		"the report renders")
}

// Onboard and generate write into the profile, so a successful write
// re-runs the nav read — the manage dialogs' 0082 behavior, extended to
// the writes dialogs (restore stays reload-free: it touches no profile
// dir, pinned in the delivery test). The o seam and the w menu are
// separate construction sites; both get the hook.
func TestWritesDialogs_successfulWritesReloadNav(t *testing.T) {
	_, c := wsShell(t, map[string]string{
		"modules/demo/module.toml": "id = \"demo\"\napp = \"demo\"\n",
	})
	fake := newFakeWrites()
	c.writesFor = func(*facts.Facts) Writes { return fake }

	// The o seam: onboard prefilled from the nav selection.
	c = cpress(c, "o")
	require.NotEmpty(t, c.modals, "the onboard dialog opens")
	d := c.modals[len(c.modals)-1].(*dialogModal).d.(*onboardDialog)
	d.HandleKey("down") // paths
	typeInto(t, d, "~/.config/demo")
	c, cmd := cstep(c, keyPress("enter")) // confirm gate
	require.Nil(t, cmd)
	c, cmd = cstep(c, keyPress("y"))
	msg := mustMsg(cmd)
	fm, ok := msg.(writeFinishedMsg)
	require.True(t, ok, "confirming returns the run cmd, got %T", msg)
	require.Equal(t, "onboard", fm.key)
	c, reload := cstep(c, fm)
	require.NotNil(t, reload, "a successful onboard re-reads the nav")
	navMsg := mustMsg(reload)
	_, ok = navMsg.(navLoadedMsg)
	require.True(t, ok, "the reload is the nav read, got %T", navMsg)

	// The w menu: generate (third entry).
	c = cpress(c, "esc")
	c = cpress(c, "right") // focus the work pane (w is a work binding)
	c = cpress(c, "w")
	c = cpress(c, "down")
	c = cpress(c, "down")
	c, _ = cstep(c, keyPress("enter"))
	require.NotEmpty(t, c.modals, "the generate dialog opens")
	g := c.modals[len(c.modals)-1].(*dialogModal).d.(*generateDialog)
	// Mount fields: name, source, destination, type.
	g.HandleKey("down")
	g.HandleKey("down")
	typeInto(t, g, "data")
	g.HandleKey("down")
	typeInto(t, g, "UUID=abc")
	g.HandleKey("down")
	typeInto(t, g, "/mnt/data")
	g.HandleKey("down")
	typeInto(t, g, "vfat")
	c, _ = cstep(c, keyPress("enter")) // confirm gate
	c, cmd = cstep(c, keyPress("y"))
	msg = mustMsg(cmd)
	fm, ok = msg.(writeFinishedMsg)
	require.True(t, ok, "confirming returns the run cmd, got %T", msg)
	require.Equal(t, "generate", fm.key)
	_, reload = cstep(c, fm)
	require.NotNil(t, reload, "a successful generate re-reads the nav")
	require.Len(t, fake.genCalls, 1, "the module was written through the service")
}

// The reload answers success only: a failed write leaves the nav as it
// stands and renders the error instead.
func TestWritesDialogs_failedWriteKeepsNav(t *testing.T) {
	_, c := wsShell(t, map[string]string{
		"modules/demo/module.toml": "id = \"demo\"\napp = \"demo\"\n",
	})
	fake := newFakeWrites()
	fake.onboardErr = errors.New("onboard: /etc/app.conf is a system path")
	c.writesFor = func(*facts.Facts) Writes { return fake }

	c = cpress(c, "o")
	d := c.modals[len(c.modals)-1].(*dialogModal).d.(*onboardDialog)
	d.HandleKey("down")
	typeInto(t, d, "~/.config/demo")
	c, _ = cstep(c, keyPress("enter"))
	c, cmd := cstep(c, keyPress("y"))
	msg := mustMsg(cmd)
	fm, ok := msg.(writeFinishedMsg)
	require.True(t, ok, "confirming returns the run cmd, got %T", msg)
	_, reload := cstep(c, fm)
	require.Nil(t, reload, "a failed write re-reads nothing")
	require.Contains(t, ansiRe.ReplaceAllString(d.View(newTheme(true)), ""),
		"system path", "the error renders")
}

// 0089: the generate dialog's confirm prompt renders only while its
// gate is armed.
func TestGenerateDialog_gatePromptOnlyWhenArmed(t *testing.T) {
	d := newGenerateDialog(newFakeWrites(), "/profile")
	// Mount fields: name, source, destination, type (rows under kind+layer).
	d.HandleKey("down")
	d.HandleKey("down")
	typeInto(t, d, "data")
	d.HandleKey("down")
	typeInto(t, d, "UUID=abc")
	d.HandleKey("down")
	typeInto(t, d, "/mnt/data")
	d.HandleKey("down")
	typeInto(t, d, "vfat")
	th := newTheme(true)
	require.NotContains(t, d.View(th), "y/n", "no confirm tail before the gate arms")
	d.HandleKey("enter")
	require.Contains(t, d.View(th), "run generate?", "enter arms the gate and shows its prompt")
	require.Contains(t, d.View(th), "y runs", "the armed footer names the gate's keys")
	d.HandleKey("n")
	require.NotContains(t, d.View(th), "y/n", "n disarms the gate and hides the prompt")
}

// 0111: ctrl+o on the generate mounts source row lists the detected
// volumes through the service — the call snapshots the dialog's
// identity fields — and a pick fills source with UUID=<uuid> only.
// The whole flow drives through the shell: the list lands through
// Update, the picker opens over the dialog.
func TestGenerate_volumesPickFillsSource(t *testing.T) {
	_, c := wsShell(t, map[string]string{
		"modules/demo/module.toml": "id = \"demo\"\napp = \"demo\"\n",
	})
	fake := newFakeWrites()
	fake.volumes = []generate.Volume{
		{UUID: "aaaa-1111", FSType: "ext4", Label: "data", Size: "100G", Mountpoints: []string{"/mnt/data"}},
		{UUID: "bbbb-2222", FSType: "btrfs", Size: "500G"},
	}
	c.writesFor = func(*facts.Facts) Writes { return fake }

	c = cpress(c, "right") // focus the work pane (w is a work binding)
	c = cpress(c, "w")
	c = cpress(c, "down")
	c = cpress(c, "down")
	c, _ = cstep(c, keyPress("enter"))
	require.NotEmpty(t, c.modals, "the generate dialog opens")
	g := c.modals[len(c.modals)-1].(*dialogModal).d.(*generateDialog)

	// Identity: layer host, hostname filled — the picker call must
	// snapshot exactly these fields.
	g.HandleKey("down")  // layer
	g.HandleKey("right") // base -> host
	for range 9 {
		g.HandleKey("down") // hostname
	}
	typeInto(t, g, "myhost")
	for range 7 {
		g.HandleKey("up") // the mounts source row
	}
	require.Equal(t, "source", g.all()[g.cur].rowLabel(), "the cursor rests on the source row")

	c, cmd := cstep(c, keyPress("ctrl+o"))
	require.NotNil(t, cmd, "ctrl+o on the source row lists the volumes")
	msg := mustMsg(cmd)
	vm, ok := msg.(volumesLoadedMsg)
	require.True(t, ok, "the list lands as a volumesLoadedMsg, got %T", msg)
	require.NoError(t, vm.err)
	require.Equal(t, []generate.Volume{fake.volumes[0], fake.volumes[1]}, vm.vols)
	require.Len(t, fake.volSels, 1)
	require.Equal(t, generate.Selection{Layer: "host", ModuleID: "mounts", Hostname: "myhost"},
		fake.volSels[0], "the call snapshots the dialog's identity fields")
	require.Equal(t, []string{c.root}, fake.volRoots)

	c, _ = cstep(c, vm) // the delivery: the picker opens over the dialog
	require.Len(t, c.modals, 2, "the volume picker opens over the dialog")
	_, ok = c.modals[len(c.modals)-1].(*volumePickerModel)
	require.True(t, ok, "the top modal is the volume picker")

	c = cpress(c, "down") // the btrfs volume
	c = cpress(c, "enter")
	require.Len(t, c.modals, 1, "a pick pops the picker, the dialog stays")
	require.Equal(t, "UUID=bbbb-2222", g.mounts[1].field.String(),
		"the pick fills source with UUID=<uuid> only")

	// Off the source row ctrl+o does nothing.
	g.HandleKey("down") // destination
	_, cmd = cstep(c, keyPress("ctrl+o"))
	require.Nil(t, cmd, "ctrl+o off the source row lists nothing")
	require.Len(t, fake.volSels, 1, "no second list call")
}

// 0111: the picker renders the volume's identity — UUID, type, label,
// size, mountpoint — and marks only the volumes the target module
// already mounts.
func TestGenerate_volumesManagedMarked(t *testing.T) {
	p := &volumePickerModel{
		th: newTheme(true),
		vols: []generate.Volume{
			{UUID: "aaaa-1111", FSType: "ext4", Label: "data", Size: "100G", Mountpoints: []string{"/mnt/data"}, Managed: true},
			{UUID: "bbbb-2222", FSType: "btrfs", Size: "500G"},
		},
		sink: func(string) {},
	}
	view := ansiRe.ReplaceAllString(p.view(100, 30), "")
	require.Contains(t, view, "aaaa-1111")
	require.Contains(t, view, "ext4")
	require.Contains(t, view, "data")
	require.Contains(t, view, "100G")
	require.Contains(t, view, "/mnt/data")
	require.Contains(t, view, "MANAGED", "a managed volume carries the mark")
	require.Equal(t, 1, strings.Count(view, "MANAGED"), "only the managed volume carries the mark")
	require.Contains(t, view, "bbbb-2222", "the unmanaged volume renders without the mark")
}

// 0089: the restore dialog's confirm prompt renders only while its
// gate is armed.
func TestRestoreDialog_gatePromptOnlyWhenArmed(t *testing.T) {
	fake := newFakeWrites()
	target := "/home/cri/.config/app/config.toml"
	fake.plan = []service.RestorePlanItem{
		{Target: target, Label: "modules/app/backups/g2", Gen: "g2"},
	}
	d := newRestoreDialog(fake, "/profile", func() (map[string]map[string][]service.RestoreHit, error) {
		return nil, nil
	})
	typeInto(t, d, target)
	d.applyPlan(d.HandleKey("enter")().(restorePlanMsg)) // resolve
	require.True(t, d.resolved)
	th := newTheme(true)
	require.NotContains(t, d.View(th), "y/n", "no confirm tail before the gate arms")
	d.HandleKey("enter")
	require.Contains(t, d.View(th), "run restore?", "enter arms the gate and shows its prompt")
	require.Contains(t, d.View(th), "y runs", "the armed footer names the gate's keys")
	d.HandleKey("n")
	require.NotContains(t, d.View(th), "y/n", "n disarms the gate and hides the prompt")
}
