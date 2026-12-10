# dotdrift

A CLI tool for managing Linux configuration through git-backed profiles. A real life dotdrift profile: https://github.com/cr1cr1/dotfiles.

## Principles

- **Presence = managed**: every `modules/<id>/module.toml` is selected; no enable list.
- **Apply always resumes**: `dotdrift apply` continues from the first incomplete step.
- **Mise owns files**: symlink, copy, template, and partial-edit operations are performed by [mise](https://mise.jdx.dev).
- **Selection precedence**: module → host → user; user wins, `disable` is unioned across layers.

![dotdrift-architecture](docs/diagrams/architecture.png)

## Installation

### From a release (recommended)

Run the installer with `curl | bash`. It resolves the **latest** release, verifies the SHA-256 checksum, and installs the binary to `~/.local/bin`:

```bash
curl -fsSL https://raw.githubusercontent.com/thedataflows/dotdrift/main/install.sh | bash
```

Pin a specific release, or install somewhere else:

```bash
curl -fsSL https://raw.githubusercontent.com/thedataflows/dotdrift/main/install.sh | bash -s v0.4.0
curl -fsSL https://raw.githubusercontent.com/thedataflows/dotdrift/main/install.sh | DOTDRIFT_BINDIR=/usr/local/bin bash
```

From a clone, run it directly: `./install.sh [version]`. It needs `curl`, `tar`, and `sha256sum`, and supports Linux on `amd64`/`arm64`. Each release ships prebuilt binaries with an SHA-256 checksum.

### From source

With [Go](https://go.dev) 1.27 or newer:

```bash
go install github.com/thedataflows/dotdrift@latest
```

### Runtime dependency

`dotdrift` requires [mise](https://mise.jdx.dev) ≥ 2026.8.2 on `PATH` (needed for `mise bootstrap` declarative convergence). When missing or too old, it installs a user-local copy via <https://mise.run>.

## Quick start

```bash
# Create a profile
dotdrift init ./my-profile
cd ./my-profile

# Onboard an existing config path into a module (--module names it)
dotdrift onboard --module bash ~/.bashrc

# See what would change
dotdrift plan

# Apply the profile (always resumes)
dotdrift apply --yes

# Show current state
dotdrift status
```

## Profile layout

```text
profile/
├── dotdrift.toml
├── .ignore                     # optional gitignore rules (valid at any directory level)
├── modules/
│   └── <id>/
│       ├── module.toml
│       └── home/...          # files referenced by dotfile entries
├── hosts/<hostname>/
│   ├── dotdrift.toml           # host layer: disable list unioned
│   └── modules/<id>/...        # host overlays
└── users/<username>/
    ├── dotdrift.toml           # user layer: disable list unioned
    └── modules/<id>/...        # user overlays (highest precedence)
```

Each layer's `dotdrift.toml` may carry a `[modules] disable` list. Disables are unioned across the base, host, and user layers.

`module.toml` is validated strictly: an unknown key (typo, misplaced table) fails every command at load with `<path>/module.toml:<line>: unknown key "<key>"`, never a silent zero value. The full attribute set is documented in [profile layout](docs/product/profile-layout.md).

## Conditional modules (`[when]`)

A module can be gated on system facts — host, user, os, gpu, kernel version, and whether packages or mise tools are installed. Leaves AND together by default:

```toml
# modules/<id>/module.toml
[when]
os = ["arch", "cachyos"]
kernel = ">= 6.1"
packages = ["nvidia-dkms"]   # system packages, probed at load
tools = ["node"]             # mise-managed tools, probed at load
```

Boolean combinators — `or = [...]`, `and = [...]`, `not = {...}` — combine and nest arbitrarily deep; every sub-expression has the same `[when]` shape:

```toml
# "kernel >= 7 AND somepackage NOT installed"
[when]
kernel = ">= 7"
not = { packages = ["somepackage"] }

# "(arch or cachyos) and (nvidia GPU or kernel >= 7)"
[when]
and = [
  { or = [{ os = ["arch"] }, { os = ["cachyos"] }] },
  { or = [{ gpu = "nvidia" }, { kernel = ">= 7" }] },
]
```

A module whose expression fails is skipped with reason `when filter` (shown by `dotdrift modules`); an empty or omitted `[when]` always selects. Malformed expressions (bad kernel constraint, empty `not`/`or`/`and`) are load-time errors naming the module. Full grammar, validation table, and probing rules: [profile layout — the `[when]` filter](docs/product/profile-layout.md#the-when-filter). A runnable example ships at `examples/simple/modules/conditional/`.

`packages`/`tools` entries also accept regexes — matched against installed names, anchored to the full name:

```toml
[when]
packages = ["apollo.*"]   # matches apollo AND apollo-cuda-git
```

## Hooks

A module may declare shell commands to run around the apply pipeline:

```toml
# modules/<id>/module.toml
[hooks]
pre = ["echo about to apply"]
post = ["systemctl --user daemon-reload"]
```

- **When they run** — `pre` runs as the `hooks-pre` step, **before** packages are installed; `post` runs as `hooks-post`, **after** dotfiles.
- **How they run** — commands execute as [mise tasks](https://mise.jdx.dev) from the profile root, with `DOTDRIFT_PROFILE`, `DOTDRIFT_HOSTNAME`, `DOTDRIFT_USERNAME`, `DOTDRIFT_OS`, and `DOTDRIFT_BACKEND` in the environment. Each task is named `<module>:hook-<pre|post>-<NN>`, for example `shell:hook-pre-01`. NN counts from 01 per module and phase.
- **Interactive commands** — hook tasks are always generated with [`interactive = true`](https://mise.jdx.dev/tasks/task-configuration.html#interactive) (issue 0088) and always run on your real stdio through dotdrift's handover seam, never through a pipe dotdrift built (issue 0104): interactivity is the hook's intrinsic property, so an interactive command in a hook (e.g. `sudo`) connects to the terminal and can disable echo on its password prompt instead of echoing it. With no terminal (piped/CI), mise runs the task as if the key were absent — hooks run normally, streamed instead of captured.
- **How they merge** — unlike other sections, hooks are **appended** across layers (base → host → user) and modules, in selection order.
- **Failure and resume** — a failing hook fails its step, and resume re-runs it. Write `post` hooks to be idempotent.
- **Visibility** — hooks are listed in `dotdrift plan`. Skip them with `dotdrift apply --no-hooks` or `DOTDRIFT_NO_HOOKS=1`.

## Scope

A module applies to the home directory by default. Set `scope = "system"` in its `module.toml` to manage system dotfiles (e.g. targets under `/etc`):

```toml
# modules/<id>/module.toml
scope = "system"

[dotfiles]
"/etc/demo.conf" = { source = "demo.conf", mode = "copy" }
```

A single `dotdrift apply` covers both scopes. User dotfiles apply as usual; system dotfiles converge in a `dotfiles-system` step that pre-checks whether every system target is user-writable, and elevates via `sudo` when any target is not writable.

Every dotfile operation creates the parent directory of its target when it does not exist — at either scope, for every mode (`symlink`, `symlink-each`, `copy`, `template`), and for edit entries (the parent of the edited file). For `mode = "copy"`, symlink sources (single files and file symlinks inside copied directories) are followed and written as regular files.

On host or user layers, a `[dotfiles]` entry can set `defaults = true` (default `false`) to apply lower-layer dotfiles first (`base` -> `host` -> `user`) and override matching files on top (for `symlink-each` and directory `copy`). Place gitignore-compatible `.ignore` files at any directory level in a profile to exclude modules or files from discovery, directory deployment, drift checks, orphan scans, and onboard adoption.

- At most one password prompt per apply (sudo timestamp cache) — none at all when already running as root or when the system files are already converged.
- System-scope entries are marked `[system]` in `dotdrift plan`.
- Packages self-elevate via the distro backend, and hooks carry their own inline privilege, so neither needs scope machinery.

## Edit entries

A `[dotfiles]` entry can be a partial edit to a file something else owns — keyed by `<file-path>/<edit-id>` (the last slash splits file path from edit id). Four forms:

```toml
# modules/<id>/module.toml
[dotfiles]
# Ensure an exact line exists (idempotent)
"~/.profile/mise" = { line = 'eval "$(mise activate bash)"' }

# A marker-delimited block, re-applied in place; comment is optional (default #)
"~/.zshrc/aliases" = { block = "alias ll='ls -l'", comment = "#" }

# A block loaded from a source file (raw contents, no rendering).
# Avoids multi-line inline content in module.toml.
"~/.zshrc/aliases" = { source = "aliases.sh", mode = "edit" }

# A rendered block (mise renders the template at apply time)
"~/.gitconfig/user" = { source = "git-user.tmpl", template = "tera" }
```

- **`line`** ensures an exact line exists in the file.
- **`block`** wraps content in mise marker delimiters (`>>> mise:<id> >>>` / `<<< mise:<id> <<<`); re-apply updates the block in place. `comment` sets the comment prefix.
- **`source` + `mode = "edit"`** reads the source file's raw contents and uses them as a block (dotdrift convenience — keeps multi-line snippets out of `module.toml`; resolved across layers at plan time).
- **`source` + `template`** renders the source via the named engine (e.g. `tera`) and inserts it as a block (mise renders at apply time).
- **Either scope** — like whole-file entries. User-scope edits apply as the invoking user; system-scope edits (e.g. `/etc/hosts/dev`) apply via elevated `mise dotfiles apply` (`sudo`).
- **`status` drift** — `line` is checked by exact match, `block` (including `mode = "edit"`) by content between markers, `template` by marker presence only (rendering needs mise's engine).

See `docs/product/profile-layout.md` for the full validation rules and `examples/simple/` for a worked block-edit example.

## Onboarding and adopting

`dotdrift onboard` (aliases: `add`, `adopt`) turns live paths into managed module content. Onboarding a path copies it into the module, writes the `[dotfiles]` entry, and applies immediately; orphans — module files no entry references — are adopted along the way. A few scenarios:

**Onboard a live path.** Copies `~/.config/nvim` into `modules/nvim/home/.config/nvim` and links it back. `--module` is required — it names the module directory:

```bash
dotdrift onboard --module nvim ~/.config/nvim
```

Re-running **updates**: the module copy is refreshed from the live path (directories replaced wholesale, so deletions propagate) and `module.toml` is merged — existing entries and unmanaged sections survive.

`--host` / `--user` land the module in the host/user layer — no value = current host/user, `--host=<hostname>` / `--user=<username>` = explicit; omitting the flags lands in `modules/` (both flags together onboard into both layers).

**Profile-internal paths are rejected.** onboard/adopt brings *external* files into the profile. A path that is already inside a module layer fails loudly — declaring such a file is a hand-edit of that `module.toml` (or it rides the orphan sweep of any live-path onboard, below):

```bash
dotdrift adopt --module easyeffects ~/dotfiles/hosts/cri-pc/modules/easyeffects/home/.config/easyeffects/db/easyeffectsrc
# Error: onboard: .../easyeffectsrc is already inside module "easyeffects" (hosts/cri-pc) — onboard adopts live paths only; declare it in that module.toml directly
```

**Preview first.** `--dry-run` lists what would be onboarded and adopted, touching nothing:

```bash
dotdrift onboard --module easyeffects --dry-run ~/.config/easyeffects/db/easyeffectsrc
# would adopt: ~/.config/easyeffects/db/easyeffectsrc (home/.config/easyeffects/db/easyeffectsrc) [base]
```

**Orphans ride any onboard.** Onboarding a live path also sweeps the module: unreferenced files become entries (a fully-orphaned directory collapses to one whole-dir entry, never a shared root like `~/.config`; a live counterpart wins over a stale module copy), and a re-onboard whose source path changed adopts the stranded old source instead of leaving a new orphan. Files with no derivable target (hook scripts, notes) stay for `status` to report.

Reference rules and adoption bounds live in [profile layout](docs/product/profile-layout.md); `status` scans every host/user layer of the profile, so orphans on other machines show anywhere.

## Backups and restoring

`copy` is the only dotfile mode whose apply **overwrites** destination content (symlinks are recreated as links, edits are marker-scoped). `apply --backup` snapshots those destinations into the profile first, and `restore` brings them back. A few scenarios:

**Back up before an apply.** Every existing `copy`-mode destination is copied into the declaring module's `backups/<timestamp>/` tree, mirroring absolute paths — host-layer entries land in their host's module dir:

```bash
dotdrift apply --backup
# backup: 2 path(s) -> modules/easyeffects/backups/20260824-153000
# backup: 1 path(s) -> hosts/cri-pc/modules/demo/backups/20260824-153000
```

```text
modules/easyeffects/backups/20260824-153000/home/cri/.config/easyeffects/db/easyeffectsrc
```

Directories copy recursively, file modes are preserved, and an unreadable target aborts the apply — a safety flag never fails open. Nothing is written without the flag. Generations are never pruned automatically; consider gitignoring `backups/`.

**See what exists.** `restore --list` shows generations per module layer, or just the ones holding a path:

```bash
dotdrift restore --list
# modules/easyeffects:
#   20260824-153000  2 file(s)
#   20260823-101500  2 file(s)

dotdrift restore --list ~/.config/easyeffects/db/easyeffectsrc
# ~/.config/easyeffects/db/easyeffectsrc:
#   modules/easyeffects 20260824-153000
#   modules/easyeffects 20260823-101500
```

**Restore a file.** Copies the backup back over the live target — newest generation by default, `--dry-run` to preview:

```bash
dotdrift restore --dry-run ~/.config/easyeffects/db/easyeffectsrc
# would restore: /home/cri/.config/easyeffects/db/easyeffectsrc (modules/easyeffects/backups/20260824-153000)

dotdrift restore ~/.config/easyeffects/db/easyeffectsrc
# restored: /home/cri/.config/easyeffects/db/easyeffectsrc (modules/easyeffects/backups/20260824-153000)
```

`--gen <timestamp>` picks an older generation (as shown by `--list`). System files (`/etc/...`) restore elevated via `sudo install -D -m <mode>` — at most one password prompt per run. A symlink sitting at the target is replaced, never written through.

**Keep the restored content.** Restored files now differ from the profile — `status` reports `content differs` and the next `apply` overwrites them again. To make restored content the profile's truth, re-onboard it:

```bash
dotdrift onboard --module easyeffects ~/.config/easyeffects/db/easyeffectsrc
```

Bare `dotdrift restore` is an error — at least one target is required. Full rules in [profile layout — backups](docs/product/profile-layout.md).

## Generate

`dotdrift generate` renders a derived module from declarations in `module.toml`:

- **`generate mounts`** — writes a system-scoped module holding systemd `.mount` units (plus `.service`/`.timer` when `--startat` is set).
- **`generate smb`** — writes a module holding `shares.conf` and a one-time `smb.conf` seed.

Mounts and shares are declared as `[mounts.<name>]` and `[smb]` / `[smb.shares.<name>]` tables in the module's `module.toml`, merged whole-entry by name across layers. The rendered files are derived artifacts.

- **CLI-only** — `generate` assembles from flags, always; a missing required flag is a loud error naming every missing one. The interactive home is `dotdrift tui` (spec: [docs/product/tui.md](docs/product/tui.md), building as M14), whose editors prefill from the same builders — the same logical inputs produce a byte-identical module tree either way (contract 15; the old `--tui` wizard is absorbed, [ADR-0007](docs/adr/0007-generate-cli-only.md)).
- **Layer selection** — `--layer base|host|user` picks where the module lands. A host-layer-only module needs no base stub.
- **Batching** — one CLI run writes one mount, since the `[mounts]` section is replaced wholesale. Use one `--module` per mount for several mounts. `--share` is repeatable.
- **Activation** — the regular apply pipeline places the files via mise and activates them in the conditional `mounts` / `smb` steps (unit enablement, timers, samba group/users/service).

See `docs/product/cli-surface.md` for the full flag reference, and `docs/product/migrate-pimp-my-cachyos.md` for a worked migration. See `examples/simple/` for a minimal single-module profile, and `examples/profile/` for a multi-layer example with host and user overlays.

> **Note:** `dotdrift apply` stores the resume cursor while applying (and generated mise config) under the XDG state directory (`$XDG_STATE_HOME/dotdrift/`, defaulting to `~/.local/state/dotdrift/`), so the profile directory is never polluted with runtime state. The cursor file is deleted on completion, so a successful apply leaves no state file. `dotdrift onboard` does the same (`.../profiles/<hash>/onboard/mise.toml`); pass `--yes` to answer mise prompts non-interactively.

> **sudo warning:** `dotdrift` resolves the username from the OS account, not `$USER`. Running `sudo dotdrift apply` selects **root's** overlays and writes into root's `HOME`. To manage your own dotfiles, run `dotdrift` as your normal user; use `sudo` only if you intentionally maintain a `users/root/` overlay.

## Commands

| Command | Purpose |
|---------|---------|
| `dotdrift init [path&#124;git-url]` | Create a new profile (git-initialized) or clone a profile repo. |
| `dotdrift detect` | Print host/user/os/kernel/distro/gpu/backend facts. |
| `dotdrift modules [modules...]` | List selected and skipped modules (optionally limited to the listed modules). |
| `dotdrift plan [--json] [modules...]` | Print the effective plan without side effects (`--json` for machine-readable output; optionally limited to the listed modules). |
| `dotdrift apply [--yes] [--verbose] [--diff[=tool]] [--backup] [--[no-]packages\|--tools\|--dotfiles\|--mounts\|--smb\|--hooks ...] [modules...]` | Run the full pipeline and resume from the last successful step (the cursor file is deleted on completion; optionally limited to the listed modules). Section flags restrict the run: positives (`--packages --tools`) execute exactly those sections, negated (`--no-hooks`) skip that one, any combination composes; no flags runs everything. `--diff` shows colored unified diffs for differing `copy`-mode dotfiles before applying; bare = internal diff, `--diff=delta` uses the named tool with `<target> <source>` args. `--backup` snapshots every existing `copy`-mode destination into the declaring module's `backups/<timestamp>/` tree before applying (copy is the only mode whose apply overwrites destination content); bring them back with `dotdrift restore` — see [profile layout — backups](docs/product/profile-layout.md#backups-apply---backup). |
| `dotdrift status [-v] [-j N] [--diff[=tool]] [modules...]` | Show drift between the profile and the live system (packages, tools, dotfiles, mounts, smb), plus the resume cursor. Symlink sources are validated (dangling links, stale symlink-each children), and an `orphans` section lists unreferenced files per module/layer (every host/user layer in the profile is scanned, not just the current machine's). Colored hues are overridable via `[colors]` in `dotdrift.toml`. Probes run concurrently (`-j N` workers; default: CPUs); `-v` streams per-probe progress to stderr; `--diff` shows colored unified diffs after the report. Exits 0 even when drift is found. |
| `dotdrift onboard --module <id> [--verbose] <path>...` (aliases: `add`, `adopt`) | Copy live paths into a module and apply; re-running updates the module (refresh files, merge `module.toml`). Orphaned module files (unreferenced by `[dotfiles]`) are adopted as entries with the run's mode — a fully-orphaned directory collapses to one entry (never a shared root like `~/.config`) and the live counterpart is snapshotted first; profile-internal paths are rejected with a loud error; `--dry-run` lists the would-be adoptions. |
| `dotdrift restore <targets...> [--gen <timestamp>] [--dry-run]` · `--list [targets...]` | The inverse of `apply --backup`: copy backed-up copy-mode destinations back to their live target paths (default: the newest generation holding each target; `--list` browses generations, optionally for a path). Removes a symlink at the target instead of writing through it, creates missing parents, restores file modes, and restores unwritable targets (system files) elevated via sudo. Restored content drifts from the profile — `apply` overwrites it again; re-onboard a path to keep it. |
| `dotdrift generate mounts&#124;smb` | Generate a mounts module (systemd units) or smb module (samba shares) into a profile layer, assembled from flags; a missing required flag errors loudly. |
| `dotdrift tui [--profile PATH]` | Open the interactive shell (M15): module nav with overlay layers left, the sectioned workspace right — `module.toml` rendered as sections with per-field inline editing over the draft ledger (conflict-refusing spliced saves), the `/` fuzzy palette (modules, valid actions, fields), `p` plan and `P` apply with the destructive confirm + one elevation modal, the writes dialogs (onboard/restore/generate) on `w`, module management on `m`. One keymap as data; `?` shows the contextual table. |

-v / --verbose (also DD_VERBOSE=1) streams package manager and mise output live on apply and onboard, echoing each command line set -x-style to stderr immediately before it runs — e.g. + paru -S --needed --noconfirm jq — and runs mise itself in verbose mode (MISE_VERBOSE=1) so its DEBUG logging streams alongside; without it child-process output is captured and only surfaced in errors.

Section flags on `dotdrift apply` — `--[no-]packages`, `--[no-]tools`, `--[no-]dotfiles`, `--[no-]systemd`, `--[no-]services`, `--[no-]mounts`, `--[no-]smb`, `--[no-]hooks` — scope a run to parts of the plan: `dotdrift apply --packages` installs/removes packages only; `dotdrift apply --no-hooks` runs everything except hooks (`DOTDRIFT_NO_HOOKS=1` is equivalent and always wins); `dotdrift apply --tools --dotfiles` runs exactly tools and dotfiles. An empty selection (everything negated) is an error.

--no-color (or the NO_COLOR environment variable, per no-color.org) disables ANSI colors in all dotdrift output and propagates NO_COLOR=1 to child processes (mise, paru). On a TTY, the status report colors findings by issue type (orange = missing, red = not-a-symlink/unknown, yellow = content/version diff, green = all-OK) and diffs are colored (green additions, red deletions); piped output is always plain. Every hue is a named role overridable via `[colors]` in `dotdrift.toml` — see [profile layout](docs/product/profile-layout.md).

![status example](docs/screenshots/status.png)

```bash
# Generate an NFS mount module with a nightly timer, then two samba shares
dotdrift generate mounts --name syn01 --source nas:/volume1/syn01 \
  --destination /mnt/synology/syn01 --type nfs --startat "*-*-* 18:05:00"
dotdrift generate smb --share media=/srv/media --share data=/mnt/data --no-avahi
```

## Module filter

`modules`, `plan`, `apply`, and `status` accept optional positional module ids that limit the command's scope to those modules. Ids are space- or comma-separated (both forms mix freely):

```bash
dotdrift apply vim git      # only vim and git
dotdrift apply vim,git      # same
dotdrift plan shell --json  # plan for shell only
dotdrift status vim         # drift for vim only

With no ids the behavior is unchanged.

- **Unknown id** — a loud error naming the unknown ids and listing the valid module ids.
- **Selected but skipped** — naming a module that exists but is not selected (disabled via `[modules] disable` or excluded by a `when` filter) is also an error, naming it and its skip reason. The filter never resurrects skipped modules.

> **Resume caveat:** the resume cursor is a bare step name. A filtered apply that resumes from another run's cursor cannot detect the scope change, so it may skip steps the filtered run would have executed — delete the state file (path shown by `dotdrift status`) to force a full run.

## Testing

```bash
go test ./...
```

Unit tests run offline. Integration tests against real tools can be added with `//go:build integration`.

### Integration tests

```bash
./tests/e2e/run.sh
```

Builds and runs a Docker end-to-end suite across three distros — the debian family (`debian:bookworm-slim`, `ubuntu:24.04`) and CachyOS (`cachyos/cachyos`). It requires Docker and network access.

Each container builds dotdrift from this repo, onboards a live file with a real `mise.run` bootstrap, and runs `dotdrift apply` against a fixture profile. The suite then asserts:

- a real package install (`apt` on the debian family, `pacman`/`paru` on CachyOS) of a leaf package (`jq`);
- dotfile symlinking;
- `pre`/`post` hooks executed as mise tasks;
- a second apply runs the full pipeline again;
- no state file left on disk; and
- no runtime pollution inside the profile.

The CachyOS image is the first coverage of dotdrift's Arch backend (`paru -S` install + `pacman -Q` idempotency); it ships `paru` from the CachyOS binary repo, so no AUR build is needed. The suite runs on push to `main` via `.github/workflows/e2e.yml`; the offline `go test ./...` gate is unchanged.

---

## License

[MIT License](LICENSE)
