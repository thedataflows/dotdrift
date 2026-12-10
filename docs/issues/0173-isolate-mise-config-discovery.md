---
type: Issue
title: "0173: isolate mise config discovery"
description: mise --cd reads and merges every ancestor mise.toml into each step config, so a stale pre-0053 <state>/mise/mise.toml or any ancestor such as ~/mise.toml leaks into every step; apply now stops mise config discovery at the parent of the step directory and removes the legacy file.
tags: [issue, mise, dotfiles, dogfooded]
timestamp: 2026-12-10T00:00:00Z
---

# ISSUE 0173: Isolate mise config discovery

- **Type**: bug
- **Status**: done
- **Priority**: high
- **Labels**: [mise, dotfiles, dogfooded]
- **Assignee**: lead
- **Related**: [0053](0053-step-config-parent-merge.md), [contract invariant 13](../product/contract.md)
- **Related code**: [`internal/mise/mise.go`](../../internal/mise/mise.go), [`internal/mise/ceiling_internal_test.go`](../../internal/mise/ceiling_internal_test.go), [`internal/service/steps.go`](../../internal/service/steps.go), [`internal/service/session.go`](../../internal/service/session.go)
- **Closing commits**: none

## Summary

`mise --cd <step-dir>` reads each `mise.toml` from the step directory upward
to `/` and merges them into the step. A stale `<state>/mise/mise.toml` from a
version before 0053 merged into every step of an apply and broke a
single-module apply. Any other ancestor, such as `~/mise.toml`, can do the
same. `dotdrift` now stops mise config discovery at the parent of the step
directory, and each apply removes the legacy file.

## Details

Field report: a single-module apply of `rustdesk` failed in the `dotfiles`
step with this error:

```
mise ERROR files: sources do not exist: [dotfiles]."/root/.bashrc": ~/dotfiles/modules/root-bash/home/.bashrc
```

The step ran `mise dotfiles apply --cd <state>/mise/dotfiles`. The step config
did not contain a `/root/.bashrc` entry. A `<state>/mise/mise.toml` from a
version before 0053 was still on disk. It held the old full-plan snapshot,
with the `[dotfiles]` entries of all modules, user and system.

Cause: mise merges each `mise.toml` that it finds from the `--cd` directory
upward. `<state>/mise/mise.toml` sits in the parent directory of every step
directory, so mise merged it into every step. mise then checked the sources
of the merged entries, did not find the source of the `root-bash` entry, and
refused the step. The merge is silent: the merged entries change what a step
applies, and the step output does not show it.

Issue 0053 moved the snapshot that `dotdrift` writes to
`<state>/mise/shared/mise.toml`, a sibling of each step config. That change
stopped `dotdrift` from writing an ancestor config. It did not cover two
cases: a `<state>/mise/mise.toml` that an older version wrote and left on
disk, and any other ancestor, such as `~/mise.toml`.

The fix has two changes:

1. **Bound config discovery.** `trustEnv` in `internal/mise/mise.go` now also
   sets `MISE_CEILING_PATHS` to the parent of the directory of the config.
   mise stops its upward search at a ceiling directory and does not search
   the ceiling directory itself, so the step's own `mise.toml` still loads.
   The ceiling limits only the upward search. The global configs
   (`/etc/mise/config.toml`, `~/.config/mise/`) still load. All five
   `ExecMise` operations use `trustEnv`: `EnsureAndInstall`, `DotfilesApply`,
   `DotfilesApplySudoCmd`, `RunTaskCmd`, and `Bootstrap`. `sudo -E` keeps the
   variable through the elevation. An existing `MISE_CEILING_PATHS` value
   stays first and `dotdrift` appends its path, separated by `:` (the same
   rule as `MISE_TRUSTED_CONFIG_PATHS`). A config in `/` gets no ceiling,
   because `/` has no parent.
2. **Remove the legacy file.** At the start of each apply, before `dotdrift`
   writes the new configs, `sessionRunner.run` calls `removeLegacyConfig`
   (`internal/service/steps.go`) on `<state>/mise/mise.toml`. A missing file
   is not an error. Any other failure is a `zerolog` warning (`cannot remove
   legacy mise config`) and does not stop the apply, because mise no longer
   reads the file.

## Acceptance Criteria

- [x] All five `ExecMise` operations pass `MISE_CEILING_PATHS` set to the
  parent of the step directory, keep an existing `MISE_CEILING_PATHS` value,
  and set no ceiling for a config in `/`
  (`TestExecMise_trustsGeneratedConfigDir`,
  `TestExecMise_trustMergesExistingTrustedPaths`,
  `TestExecMise_ceilsDiscoveryAtStepParent`,
  `TestTrustEnv_noCeilingForRootDir`).
- [x] A real `mise` test proves that a broken ancestor `mise.toml` does not
  leak into `mise dotfiles apply`
  (`TestExecMise_realMiseIgnoresAncestorConfig`, run with mise 2026.12.6).
- [x] Apply removes a legacy `<state>/mise/mise.toml` when it starts
  (`TestApply_removesLegacyAncestorMiseToml`).
- [x] Full `go test -mod=readonly -count=1 ./...` and
  `go vet -mod=vendor ./...` pass.

## Out of Scope

- A mise flag that loads one config file only. `dotfiles apply` and
  `bootstrap` have none (issue 0053).
- A change to the config layout. The sibling layout from 0053 stays, and the
  ceiling is a second guard.
- A report or a cleanup for other ancestor `mise.toml` files, such as
  `~/mise.toml`. The ceiling makes them harmless for `dotdrift`.

## Notes

- mise documents the rule for `ceiling_paths` / `MISE_CEILING_PATHS`: "The
  search stops at a ceiling directory, which is not searched itself."
  Source: [mise settings](https://mise.jdx.dev/configuration/settings.html#ceiling_paths).
- mise added `ceiling_paths` in 2025.10.7, before the mise floor 2026.11.9.
  mise 2026.11.13 made the ceiling also stop at a path written through a
  symlink ([changelog](https://github.com/jdx/mise/blob/HEAD/CHANGELOG.md)).
  `trustEnv` passes the absolute path and does not resolve symlinks. A
  symlinked path worked with mise 2026.12.6. On mise 2026.11.9 to
  2026.11.12, the legacy-file removal still prevents the stale-file bug.
- `TestExecMise_realMiseIgnoresAncestorConfig` needs `mise` on `PATH` and
  skips without it.
