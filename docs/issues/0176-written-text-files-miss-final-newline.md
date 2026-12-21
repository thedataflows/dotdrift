---
type: Issue
title: "0176: Written text files miss the final newline"
description: tomlsplice.Splice drops the final newline when it replaces the last section or appends a fresh family, so onboard merges write module.toml without one; the state file is written from json.MarshalIndent without one.
tags: [issue, bug, onboard, tomlsplice, state]
timestamp: 2026-12-21T00:00:00Z
---

# ISSUE 0176: Written text files miss the final newline

- **Type**: bug
- **Status**: done
- **Priority**: medium
- **Labels**: [onboard, tomlsplice, state, dogfooded]
- **Assignee**: lead
- **Related**: [0086](0086-module-toml-save-trailing-newline.md)
- **Related code**: [`internal/tomlsplice/tomlsplice.go`](../../internal/tomlsplice/tomlsplice.go), [`internal/onboard/onboard.go`](../../internal/onboard/onboard.go), [`internal/state/state.go`](../../internal/state/state.go)
- **Closing commits**: e34b978

## Summary

`dotdrift onboard` writes `module.toml` without a final newline when it
merges into an existing file. The state file has no final newline either.

## Details

Audit of every text file write (`os.WriteFile`, `atomicWrite`, temp file
writes, found with ast-grep and graft):

- `tomlsplice.Splice` (used by `onboard.mergeExisting`): `Split` keeps the
  final empty line in the last section. When the splice replaces that
  section, or appends a fresh family after it, the empty line is lost and
  `joinLines` does not put the newline back. This breaks the splicer's own
  contract ("the document ends in a newline exactly when it did before").
  0086's audit assumed this contract held.
- `onboard.mergeModuleTOML`: writes the splice output as-is, so a
  `module.toml` that already lacks the newline (for example from the bug
  above) keeps missing it.
- `state.FileStore.Save`: `json.MarshalIndent` output has no final newline.

Write paths checked and correct: `onboard.encodeModuleTOML` (fresh
module.toml), `service.WriteModuleLayer` / `CreateModule` /
`OverrideModule` (0086), `generate` units, `shares.conf`, `smb.conf` seed
and `module.toml` (BurntSushi encoder), every mise config writer
(`mise.writeConfig`, `service.writeBootstrapConfig`, onboard
`writeMiseConfig`), and `cmd/init.go`. Byte copies (`paru.WritePlugin`,
`backup.copyFile`, `onboard.copyFile`) keep the source bytes and are not
changed.

## Acceptance Criteria

- [x] `Splice` keeps the final newline when it replaces the last section or
  appends a family; a document without one still gets none
- [x] Fresh and merged onboard writes of `module.toml` end in a newline,
  also over a file that had none
- [x] The state file ends in a newline

## Verification

- RED: the three new tests, run against the pre-fix code (`e34b978^` in a
  temporary worktree) with `go test -count=1`, fail:
  `TestSplice_keepsFinalNewline`, `TestOnboard_moduleTOMLEndsInNewline`,
  `TestState_saveEndsInNewline`.
- GREEN: the same tests pass on `e34b978`; `go test -count=1 ./...` gives
  21 packages `ok`, 0 `FAIL`; `go vet ./...` exit 0; `gofmt -l` clean.

## Out of Scope

- Byte copies of user files and embedded plugin files.
