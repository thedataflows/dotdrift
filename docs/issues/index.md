---
type: Index
title: Issue Index
description: All issues for dotdrift, most recent first.
tags: [issue, index]
timestamp: 2026-08-03T00:00:00Z
---

# Issue Index

Conventions: [issues-conventions.md](issues-conventions.md) · Template: [TEMPLATE.md](TEMPLATE.md)

Issues track *discovered* work — bugs found via dogfooding, e2e, or real
use, plus emergent features and chores. Planned work lives in
[milestones](../milestones/) and [tasks](../tasks/).

| Issue | Title | Status | Priority |
|---|---|---|---|
| [0001](0001-cross-module-dotfile-target-conflict.md) | Cross-module dotfile target conflict emits unparseable mise.toml | done | high |
| [0002](0002-delegate-convergence-to-mise-bootstrap.md) | Delegate convergence mechanics to mise bootstrap | done | high |
| [0003](0003-paru-mise-package-plugin.md) | paru mise package plugin | done | high |
| [0004](0004-resume-cursor-and-status-drift.md) | Resume-cursor-only state and status drift report | done | medium |
| [0005](0005-apply-diff-flag.md) | Apply --diff flag | done | medium |
| [0006](0006-when-packages-condition.md) | when.packages / when.tools installed-state conditions | done | medium |
| [0007](0007-when-expression-combinators.md) | when expression combinators and/or/not | done | medium |
| [0008](0008-when-regex-entries.md) | Regex entries in when.packages and when.tools | done | medium |
| [0009](0009-bootstrap-services-enabled-boolean.md) | bootstrap.services emits enabled as a string | done | high |
| [0010](0010-apply-section-flags.md) | Per-section apply flags | done | medium |
| [0011](0011-status-symlink-source-validity.md) | Status misses invalid symlink sources | done | high |
| [0012](0012-status-orphans-section.md) | Status orphans section | done | medium |
| [0013](0013-configurable-color-palette.md) | Configurable status color palette | done | low |
| [0014](0014-dir-source-subtree-orphan-false-positive.md) | Directory sources flag their own subtree as orphans | done | high |
| [0015](0015-onboard-adopts-orphans.md) | Onboard adopts orphaned module files | done | medium |
| [0016](0016-status-orphans-current-host-only.md) | Status scans orphans only for the current host and user | done | high |
| [0017](0017-onboard-adoption-units-and-profile-paths.md) | Onboard adoption claims giant ancestors and mangles profile-internal paths | done | high |
| [0018](0018-adoption-notice-layer-labels.md) | Adoption notices spell layer labels like status headings | done | low |
| [0019](0019-adopt-alias-and-readme-section.md) | adopt alias for onboard; README onboarding/adopting section | done | low |
| [0020](0020-onboard-user-flag.md) | onboard --user flag; --host --user together | done | medium |
| [0021](0021-onboard-overlay-flag-values.md) | onboard --host/--user take an optional value | done | medium |
| [0022](0022-simplify-onboard-overlay-flags.md) | Simplify onboard --host/--user to plain string flags | done | medium |
| [0023](0023-overlay-flag-empty-value-means-current.md) | onboard --host=/--user= (empty value) means the current host/user | done | medium |
| [0024](0024-restore-overlay-bool-with-value.md) | Restore bool-like --host/--user (bare flags must compose) | done | medium |
| [0025](0025-apply-backup-copy-mode-destinations.md) | apply --backup: snapshot copy-mode destinations before overwrite | done | medium |
| [0026](0026-restore-command.md) | restore command: copy backed-up copy-mode targets back to their live paths | done | medium |
| [0027](0027-readme-backup-restore-examples.md) | README: backup/restore usage examples | done | low |
| [0028](0028-apply-mise-prompts-unanswerable-stdin.md) | apply: mise confirmation prompts can never be answered (stdin is the null device) | done | high |
| [0057](0057-dotdrift-tui-design-map.md) | Dotdrift TUI design map (wayfinder) | done | high |
| [0058](0058-bubbles-layout-inventory.md) | Bubbles & layout inventory | done | medium |
| [0059](0059-apply-streaming-tty-precedents.md) | Apply streaming & TTY precedents | done | medium |
| [0060](0060-idl-choice-go-derivation.md) | IDL choice & Go derivation | done | medium |
| [0061](0061-service-layer-architecture-cli-migration.md) | Service-layer architecture & CLI migration | done | medium |
| [0068](0068-classify-install-test-isolation.md) | TestClassifyInstall writes into the real user home | done | medium |
| [0062](0062-tui-information-architecture.md) | TUI information architecture | done | medium |
| [0063](0063-two-pane-shell-prototype.md) | Two-pane shell prototype | done | low |
| [0064](0064-apply-session-tty-suspend-design.md) | Apply session & TTY suspend design | done | medium |
| [0065](0065-full-schema-editor-suite-design.md) | Full-schema editor suite design | done | medium |
| [0066](0066-wizard-absorption-contract-15.md) | Wizard absorption & contract #15 amendment | done | medium |
| [0067](0067-assemble-tui-design-set.md) | Assemble the TUI design set | done | high |
| [0069](0069-implement-apply-session-service-core.md) | Implement apply-session service core | done | high |
| [0070](0070-migrate-cmd-apply-onto-apply-session.md) | Migrate cmd/apply onto the apply session | done | high |
| [0071](0071-surface-tty-handover-for-real-steps.md) | Surface TTY handover for real steps | done | high |
| [0072](0072-module-management-dialogs.md) | Module-management dialogs in the TUI | done | high |
| [0073](0073-tui-compositor-redesign.md) | TUI compositor redesign | done | high |
| [0074](0074-structural-section-editing.md) | Structural-section inline editing in the M15 workspace | done | medium |
| [0075](0075-tui-ergonomics-paging-selection-disclosure.md) | TUI ergonomics round — paging, visible selection, render-what-is disclosure | done | high |
| [0076](0076-tui-choice-editors-and-location.md) | TUI editing round — choice pickers for closed-set fields, cursor location you can see | done | medium |
| [0077](0077-tui-add-forms.md) | TUI add forms — `a` opens a labeled form, writes becomes addable | done | high |
| [0078](0078-tui-enter-fallback-and-footer-hints.md) | TUI discoverability round — enter falls back to the add form, the footer hints name the primary verbs | done | high |
| [0079](0079-tui-undo-marks-onboard-cycle.md) | TUI intuition round — undo/redo, gesture marks, prefilled onboard, in-place choice cycling | done | high |
| [0080](0080-tui-value-label-colors.md) | TUI color semantics — values read as content, fixed labels recede | done | medium |
| [0081](0081-tui-nav-inplace-filter.md) | TUI nav quick filter — / filters the module list in place, no modal | done | medium |
| [0082](0082-tui-override-module.md) | Override module from the TUI — seeded overlays, live nav, merge-rule hint | done | medium |
| [0083](0083-ponytail-audit-application.md) | Apply the ponytail over-engineering audit — delete the dead code, one lipgloss | done | medium |
| [0084](0084-restore-dialog-plan-never-lands.md) | Restore dialog's plan resolution never lands — restorePlanMsg has no production consumer | done | high |
| [0085](0085-writes-dialogs-refresh-the-nav.md) | Writes dialogs refresh the nav — the message-flow sweep | done | medium |
| [0086](0086-module-toml-save-trailing-newline.md) | Saving a module.toml does not guarantee a trailing newline | done | medium |
| [0087](0087-tui-remove-row-dead-on-structural-rows.md) | TUI `d` (remove row) is dead on smb scalars/fields, secrets/mounts fields, when leaves, and writes block rows | done | medium |
| [0088](0088-hook-tasks-always-interactive.md) | Hook tasks are always generated `interactive = true`, not gated on the writing session's TTY | done | high |
| [0089](0089-tui-dialog-confirm-gate-invisible.md) | Form dialogs arm an invisible confirm gate — enter freezes the dialog | done | high |
| [0090](0090-delete-app-field-rename-app-flag.md) | Delete the `app` module.toml field; rename `--app` to `--module` | done | medium |
| [0091](0091-tui-text-inputs-drop-paste.md) | TUI text inputs drop bracketed paste — PasteMsg has no consumer | done | high |
| [0092](0092-tui-field-caret-glyph-shifts-text.md) | Field editor caret glyph occupies a cell — letters right of the caret shift | done | medium |
| [0093](0093-tui-yank-modules-scoped-plan-apply.md) | Nav yank — space/y marks modules, p/P plan and apply the yanked set only | done | medium |
| [0094](0094-tui-typed-inputs-multiline-filepicker.md) | Typed inputs — multi-line editor (optional coloring), file picker on enter, ctrl+o browse in forms | done | medium |
| [0095](0095-tui-links-edit-opens-link-modal.md) | Links-row edit opens the link modal (target/source pair) instead of a bare text input | done | medium |
| [0096](0096-tui-picker-opens-on-current-value.md) | File picker opens on the field's current value, its own entry selected | done | medium |
| [0097](0097-tui-picker-up-dir-row.md) | File picker lists a `../` up-dir row whenever the directory has a parent | done | medium |
| [0098](0098-tui-link-forms-target-browse.md) | Link forms' `target` field browses with ctrl+o, mirroring `source` | done | low |
| [0099](0099-tui-picker-typed-paths-need-not-exist.md) | Picker location bar accepts typed paths that do not exist at all | done | low |
| [0100](0100-tui-link-source-browse-module-relative.md) | Link source browse is module-relative, not cwd-relative | done | medium |
| [0101](0101-tui-navfilter-settles-details-debounce.md) | Nav filter settles the workspace on the selection after a 300 ms debounce | done | medium |
| [0102](0102-tui-caret-reset-strips-row-color.md) | Field-edit caret reset strips the row color from the tail | done | medium |
| [0103](0103-tui-workspace-key-shade.md) | Workspace entry rows shade the key half darker than the value | done | low |
| [0104](0104-apply-never-pipes-mise-hook-tasks.md) | apply never pipes mise hook tasks — every task runs through the handover | done | high |
| [0105](0105-ci-fails-nonhermetic-tests-go-toolchain.md) | CI runs fail — non-hermetic service tests and Go 1.26 toolchains behind a Go 1.27 module | done | high |
| [0106](0106-resume-cursor-ignores-changed-sources.md) | Resume cursor ignores changed dotfile sources | done | high |
| [0107](0107-tui-shell-views-profile.md) | TUI shell views + Profile view (slice 1) | done | medium |
| [0108](0108-drift-unauthorized-status.md) | Drift status `unauthorized` for permission-denied findings (slice 2a) | done | medium |
| [0109](0109-tui-plan-view.md) | TUI Plan view — merged plan sections with counts, copy-mode diff toggle (slice 3) | done | medium |
| [0110](0110-tui-apply-gate-options.md) | TUI apply gate options — force, backup, section toggles before the preview (slice 4) | done | medium |
| [0111](0111-tui-generate-volumes-polish.md) | TUI generate volume picker and view polish — counts, op-end marks, detail scroll (slice 5) | done | medium |
| [0112](0112-tui-views-final-review-fixes.md) | TUI views final review fixes | done | critical |
| [0113](0113-tui-visual-system.md) | TUI visual system from gh-dash — filled tabs and rows, cards, pills, footer bar, < > view keys | done | high |
| [0114](0114-tui-visual-fixes-screenshot.md) | TUI visual fixes from the first screenshot — filled bars, calm cursor, tab rule | done | medium |
| [0115](0115-arrow-key-view-navigation.md) | Arrow keys switch views; h/l keep the pane horizontal jobs | done | medium |
| [0116](0116-section-bar-alignment.md) | Section bars align with the cursor row and fill the pane | done | medium |
| [0117](0117-section-spacing.md) | Space between workspace sections | done | medium |
| [0118](0118-tab-cycles-views-arrows-panes.md) | Tab cycles views, arrows move between panes | done | medium |
| [0119](0119-section-headings-hairlines.md) | Section headings as text, hairline spacing, indented items | done | medium |
| [0120](0120-heading-ansi-leak.md) | Section heading leaks ANSI text | done | high |
| [0121](0121-filled-headers-eighth-gap.md) | Filled section headers with an eighth-row gap | done | medium |
| [0122](0122-footer-key-chips.md) | Footer keys as deliberate chips | done | medium |
| [0123](0123-empty-sections-unfilled.md) | Empty sections render unfilled | done | medium |
| [0124](0124-footer-filter-no-fill.md) | Remove background fill from footer and filter inputs | done | medium |
| [0125](0125-remove-section-edge-row.md) | Remove the section edge row | done | medium |
| [0126](0126-section-header-dark-border.md) | Thin dark border on section headers | done | medium |
| [0127](0127-remove-section-header-rule.md) | Remove the section header rule | done | medium |
| [0128](0128-addable-headers-selectable.md) | Addable section headers are selectable | done | medium |
| [0129](0129-header-color-caps.md) | Section headers get their own background and ALL CAPS labels | done | medium |
| [0130](0130-section-end-space.md) | One empty line after each workspace section | done | medium |
| [0131](0131-modal-input-window.md) | Modal text inputs must not stretch the modal; long text scrolls | done | medium |
| [0132](0132-caret-window-all-inputs.md) | Caret window navigation for every text input | done | medium |
| [0133](0133-input-continuation-marks.md) | Faded ... continuation marks in clipped inputs | done | medium |
| [0134](0134-nav-enter-expand-collapse.md) | Enter in the Modules nav expands/collapses the module | done | medium |
| [0135](0135-single-text-input-component.md) | One reusable text input component for every input | done | medium |
| [0136](0136-mise-subprocess-always-interactive.md) | mise subprocess always interactive | done | high |
| [0137](0137-tools-per-module-confd.md) | Tools as per-module global conf.d snippets | done | medium |
| [0138](0138-confd-sweep-partial-apply.md) | Apply must never delete files in mise conf.d | done | high |
| [0139](0139-status-unmanaged-confd.md) | Status lists unmanaged files in mise conf.d | done | medium |
| [0140](0140-plan-detail-duplicated-header.md) | Plan detail pane repeats the section header | done | low |
| [0141](0141-modules-panes-leading-space.md) | Modules panes carry one leading space too many | done | low |
| [0142](0142-dialog-rows-leading-space.md) | Dialog form rows carry the same leading space | done | low |
| [0143](0143-numbered-view-tabs.md) | Number the view tabs | done | low |
| [0144](0144-profile-view-outer-card.md) | Profile view: remove the outer card around the group cards | done | low |
| [0145](0145-view-bodies-fill-frame.md) | View bodies must fill the frame (right padding, Profile bottom) | done | medium |
| [0146](0146-ctrl-c-quits.md) | ctrl+c quits the TUI, like q | done | medium |
| [0147](0147-blank-line-above-tabs.md) | Empty line between the header text and the tab bar | done | low |
| [0148](0148-quickfilter-read-views.md) | Quickfilter on the Status, Plan, and Profile views | done | medium |
| [0149](0149-ci-lint-staticcheck.md) | CI lint job fails on 9 staticcheck findings | done | medium |
| [0150](0150-hook-tasks-include-module-name.md) | Hook tasks include the module name | done | medium |
| [0151](0151-dotfile-operations-create-parent-directories.md) | Dotfile operations create parent directories | done | medium |
| [0152](0152-invalid-package-name-names-module-and-config.md) | Invalid package name names its module and config | done | medium |
| [0153](0153-absolute-dotfile-source-paths.md) | Absolute dotfile source paths are used as-is | done | medium |
| [0154](0154-system-files-existing-parent-suppresses-sudo.md) | System files under an existing parent lose their sudo prompt | done | high |
| [0155](0155-chained-system-files-level-order.md) | Chained system files converge level by level | done | high |
| [0156](0156-system-dotfiles-keep-mode-dotfiles-apply.md) | System dotfiles keep their mode via dotfiles apply | done | high |
| [0157](0157-elevated-mise-root-state.md) | Elevated mise must not write the invoking user's state | done | high |
| [0158](0158-adopt-mise-dotfiles-depends.md) | Adopt mise dotfiles depends and raise the mise floor | done | high |
| [0159](0159-declare-services-instead-of-systemctl-hooks.md) | Declare services in module.toml instead of systemctl hooks | done | high |
| [0160](0160-services-entry-scope.md) | Per-entry scope for declared services | done | medium |
| [0161](0161-refresh-mise-alignment-map.md) | Refresh the mise alignment map to mise 2026.11.9 | done | low |
| [0162](0162-services-step-failure-names-services.md) | Services step failure names the declared services | done | medium |
| [0163](0163-status-checks-local-mise-latest.md) | Status checks the local mise latest link | in-progress | medium |
| [0164](0164-gosec-go-export-compatibility.md) | Gosec supports Go 1.27.4 export data | in-progress | medium |
| [0165](0165-dotfile-source-validation-and-defaults.md) | Dotfile source validation and defaults layering | done | high |
| [0166](0166-gitignore-compatible-ignore-files.md) | Support gitignore-compatible .ignore files at any level | done | high |
| [0167](0167-filtered-status-confd-unmanaged.md) | Filtered status reports active modules' conf.d snippets as unmanaged | done | high |
| [0168](0168-status-unmanaged-confd-full-path.md) | Status reports full or home-relative paths for unmanaged conf.d files | done | medium |
| [0169](0169-shorten-home-paths-everywhere.md) | Display ~ instead of full home path across CLI and TUI | done | medium |
| [0170](0170-pacman-exact-package-name-check.md) | Match exact package names instead of Provides in pacman queries | done | medium |
| [0171](0171-remove-dead-packages-present.md) | Remove dead Backend.Present package install methods | done | low |
| [0172](0172-remove-unused-code-and-move-fake-runner.md) | Remove unused production helpers and move FakeRunner to misetest | done | low |
| [0173](0173-isolate-mise-config-discovery.md) | Ancestor mise.toml files do not merge into step configs | done | high |
| [0174](0174-ci-lint-ineffassign-and-services-test-race.md) | CI lint ineffassign and drift services test data race | done | medium |
| [0175](0175-ci-golden-tests-fail-when-repo-under-home.md) | CI golden tests fail when repo checkout lives under HOME | done | medium |
| [0176](0176-written-text-files-miss-final-newline.md) | Written text files miss the final newline | done | medium |
