# Design: build for feather (.feather packages, ftr-installed)

Status: **proposed** (spec for review; no code yet)
Scope: `feather` (install/repo), `Peacock` (PackageArtifact + consumption),
`PRP`, and every port indirectly
Supersedes: pacman-style `.pkg.tar.gz` build outputs + the build-dir /
cache walking that PRP and build-dependency staging rely on

## Motivation

PeacockOS has its own package manager — **feather (`ftr`)**. The build
should produce **feather packages** and consumers should **`ftr install`**
them, instead of emitting pacman-style `.pkg.tar.gz` and reaching into
build dirs / caches by hand. This makes the build output a real repo, and
collapses three ad-hoc consumption paths (PRP `resolve_kernel_image`,
build-dep `findPaths` staging, kernel artifact extraction) into one:
`ftr install`.

## What feather actually is (verified)

- **`.feather` archive** = a `tar.gz` containing:
  - `manifest.toml` at the root — `[package].name`, `[package].version`,
    `[install].layout` (**system** | app | compat | meta), optional
    `[provides]` / `[conflicts]` capability tables, optional `runtime`.
  - `files/` — the payload tree, copied into `<prefix>/`.
  - `hooks/` (optional) — `pre-install.sh` / `post-install.sh`.
- **`ftr install`** takes a local `.feather` path or a bare name resolved
  against synced repos; extracts, parses manifest, runs hooks, copies
  `files/` into the layout's prefix, records into its DB.
- **Prefix per layout**: system → `/usr` (or `<root>/usr` with `--root`),
  app → `/apps/<name>`, compat → `/compat/<runtime>`. Overridable via
  `--apps-prefix` / `--compat-prefix` and `FEATHER_PREFIX`. The old
  `peacock` layout (`/peacock`) was retired.
- **Repo**: each repo has an `index.toml`; transports are `file://`
  (copy) and `http(s)://` (curl). `ftr sync` refreshes indexes.
- **Signing**: `ftr-sign` + `verify.c`; `--allow-unsigned` for local
  archives only.

## The hard dependency: feather can't install `system` layout

`install.c` resolves only peacock/app/compat; **everything else hits
`default: "layout … not yet supported in phase 4"` and aborts.** Our
build packages (toolchains, kernels, busybox, util-linux, …) are
`layout = system` → `/usr`. So none of them are ftr-installable today.

This must be closed first. Options:

- **A. Teach feather `system` layout** → install `files/` into
  `<root>/usr` (or `<root>/`), with a `--root <dir>` (or `FEATHER_PREFIX`)
  so the build can install a package into a build chroot rather than the
  host. *Recommended* — it's the missing case, ~one switch arm + a root
  option, and it's needed regardless.
- B. Re-home build/runtime packages to a dedicated overlay layout.
  Avoids the feather change but rewrites every port's layout and the
  on-disk FS contract; bigger blast radius. (The old `/peacock` layout
  has since been retired in favor of `system` at the final path.)

Recommendation: **A**. Small, contained feather change; unblocks
everything below.

## Package format change (Peacock `PackageArtifact`)

Emit `<name>-<ver>-<rel>-<arch>.feather` into `packages/<arch>/` (the
store we just built), instead of `.pkg.tar.gz`:

- write `manifest.toml` (from the port's `[package]` + `[install]` +
  provides/conflicts) at the archive root;
- move the staged tree under `files/` (today's `stage/` becomes
  `files/`);
- carry `hooks/` if the port ships install hooks;
- `tar -czf` the lot.

`.PKGINFO` and the pacman naming go away. `cachedArtifactPath` /
`FindCachedPackageArtifact` switch to `.feather`.

## Consumption model (the point of all this)

Replace the three hand-rolled paths with `ftr install`:

- **Build dependencies** (`build_dep_packages`): instead of `tar -xzf` into a
  prefix + `findPaths` + PATH/LD wiring, run
  `ftr install <pkg>.feather --root <build-chroot>` (or `ftr install
  <name>` against the local `packages/<arch>/` repo). The toolchain/tool
  lands at its real prefix in the chroot; PATH picks it up normally.
- **PRP**: the PRP recovery port **build-depends on `linux-<dev>-prp`**;
  its build root runs `ftr install linux-<dev>-prp --root <buildroot>`,
  and reads `<buildroot>/boot/zImage`. No `resolve_kernel_image`
  cache/build-dir walking.
- **`resolve_kernel_image`** shrinks to "`$BUILDROOT/boot/zImage`", or is
  retired.

### Two packages from one kernel port (subpackages)

The PRP kernel must **not** ship in the phone's OS rootfs — it's only
needed to build PRP recovery images. So the single kernel port (shared
source, two build passes) emits **two `.feather` packages**:

- `linux-<dev>` — full kernel: `files/boot/zImage`, modules, dtbs.
  Installed into the **OS rootfs**.
- `linux-<dev>-prp` — the trimmed kernel as `files/boot/zImage` (it *is*
  the kernel within this package). A **build dependency** of the PRP
  recovery port only; **never installed on a phone**.

This revives abuild-style *subpackages* (the build-phases spec deferred
them) — but only here, driven by `prp_kernel_config`: one port, one
source download/compile, two packaged outputs. `ResolveFlashSet` /
`build_dep_packages` reference `linux-<dev>-prp`; the rootfs references
`linux-<dev>`.

## #2 — delete build dirs after packaging

Once consumers `ftr install` (above), nothing reads the build tree after
it's packaged. So `BuildPackageInChroot` removes
`build-chroot/<arch>/build/<pkg>-<ver>-<arch>/` right after
`PackageArtifact` succeeds. Gated strictly on the consumption switch —
deleting earlier breaks PRP + build-dependency staging today.

## Repo index

Generate `packages/<arch>/index.toml` after a build (name, version, arch,
archive filename, sha256, deps/provides) so `ftr sync` + `ftr install
<name>` work. Build dependencies can also install by direct path and skip
sync.

## Migration phases

1. **feather**: add `system` layout install + `--root`/`FEATHER_PREFIX`
   targeting (dependency A). Ship + tag.
2. **Peacock**: `PackageArtifact` emits `.feather`; `manifest.toml`
   writer; `cachedArtifactPath`/`FindCachedPackageArtifact` →`.feather`.
3. **Repo index** generation for `packages/<arch>/`.
4. **Consumption**: build-dependency staging + PRP switch to `ftr install`; retire
   `findPaths`/`resolve_kernel_image` cache-walking.
5. **#2**: delete build dirs after packaging.
6. Drop the `.pkg.tar.gz` path + the PRP `common.sh` cache globs.

Each phase is shippable; the order is forced by the dependency chain
(feather → format → consumption → cleanup).

## Open questions

1. `--root` vs running `ftr` *inside* the chroot. A `--root` flag is
   cleaner (no ftr binary needed in every chroot) but touches more of
   feather's path handling. Leaning `--root`.
2. Signing build packages: sign with a project key in `ftr-sign`, or
   `--allow-unsigned` for the local build repo? Leaning unsigned for the
   local `packages/` repo, sign only for published/remote repos.
3. Does feather need a `db`-per-root, so installing into a build chroot
   doesn't pollute the host feather DB? (Likely yes — the DB path must
   follow `--root`.)
4. ~~Kernel install path~~ **Resolved:** kernel packages (system layout)
   install to **`/boot`** — `files/boot/zImage` (+ dtbs, modules under
   `/usr/lib/modules`). The full kernel ships in the OS rootfs; the PRP
   kernel is the separate build-dep package `linux-<dev>-prp` whose
   `files/boot/zImage` PRP reads from `<buildroot>/boot/zImage` after
   `ftr install`. Phones never install the PRP kernel.
