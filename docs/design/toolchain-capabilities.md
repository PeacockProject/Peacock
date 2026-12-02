# Design: build capabilities + libc-keyed toolchain resolution

Status: **implemented** — peacock-ports `toolchains.toml` + `internal/toolchain`
resolver + manifest `[package].libc` / `capabilities` / `triple` fields.
Scope: `peacock-ports` (schema + data) and `Peacock` (manifest, resolver)
Supersedes: the distro-flavor-keyed table and the `gcc-<target_arch>`
alias-injection shim.

## Context

Kernel ports cross-compile for ARM. They used to hardcode a distro cross
toolchain in `build_deps`:

```toml
build_deps = [..., "aarch64-linux-gnu-binutils", "aarch64-linux-gnu-gcc"]
```

Those are Arch-x86 package names baked into a port. They break in any build
environment that is not Arch-x86 and they make the build depend on a distro
package database rather than PeacockOS's own packages.

PeacockOS is now its own distro. A build environment is a PeacockOS rootfs
with a native feather DB. The only build axis a base package declares is its
target libc:

```toml
[package]
libc = "glibc"   # glibc | musl; default is glibc
```

- `glibc` — native toolchain, dynamic userland, desktop, and the toolchain
  itself.
- `musl` — musl cross toolchain, used for static recovery/initramfs binaries.

There is no `native`/`static`/`live`/`bootstrap` profile and no `kind`,
`stage`, `link`, or `profile` key in package metadata. The guest flavor
(`flavors/<flavor>`) is unrelated to the base build environment and is never
consulted for a base package.

## Model: capabilities vs build_deps

A port splits its build-time needs into two kinds:

```toml
[build]
build_deps   = ["bc", "dtc", "openssl"]   # normal PeacockOS packages
capabilities = ["c-toolchain"]            # resolved by libc × mode × target arch
target_arch  = "aarch64"
# triple = "arm-eabi"                      # optional per-port override
```

- **`build_deps`** — PeacockOS package names, installed by ftr from the normal
  repository into the sandbox overlay immediately before the build. There is
  no per-flavor alias table in the base build path. The shared rootfs supplies
  only ftr, glibc, and POSIX basics, so every tool a script invokes must be
  declared here unless a capability resolves it.
- **`capabilities`** — abstract requirements resolved from the package's
  `libc` and the build **mode** (native or cross). The resolver picks the
  matching compiler package and templates the target arch/triple in.

Both kinds are installed into the same build overlay.

## Principle: PeacockOS owns its toolchain

Every toolchain entry names a normal PeacockOS package from the per-arch
`peacock` repository. There are no Arch, Debian, Alpine, or Fedora package
names in `toolchains.toml`.

| libc | native | cross |
| --- | --- | --- |
| `glibc` | `gcc` (resolved as a build dependency and installed by ftr) | `cross-gcc-<arch>` (binutils + GCC; `aarch64` also carries a glibc sysroot) |
| `musl` | `musl-cross-<arch>` | `musl-cross-<arch>` |

`cross-gcc-aarch64` is the full glibc variant: it builds target Linux UAPI
headers and glibc 2.42 into `/usr/aarch64-linux-gnu` and configures GCC with
that sysroot. The armv7 and x86_64 cross packages remain freestanding
binutils + GCC for kernels and bootloaders.

`musl-cross-<arch>` is a cross compiler even when the target arch is the
build host's arch, so musl builds always set a triple prefix. The
`musl-cross-*` ports are ordinary glibc packages built with the native GCC;
their output targets musl. They are not built inside a musl rootfs.

## Data: one libc-keyed file

`peacock-ports/toolchains.toml`:

```toml
# GNU triples per libc per target arch. Source of truth for CROSS_COMPILE.
[triples.glibc]
aarch64 = "aarch64-linux-gnu"
armv7h  = "arm-linux-gnueabihf"
x86_64  = "x86_64-pc-linux-gnu"

[triples.musl]
aarch64 = "aarch64-linux-musl"
armv7h  = "arm-linux-musleabihf"
x86_64  = "x86_64-linux-musl"

# Each [libc.<libc>.<mode>.<capability>] cell is a table with either
# packages = [...] or unsupported = "...".
[libc.glibc.native.c-toolchain]
packages = ["gcc"]

[libc.glibc.cross.c-toolchain]
packages = ["cross-gcc-{arch}"]

[libc.musl.native.c-toolchain]
packages = ["musl-cross-{arch}"]

[libc.musl.cross.c-toolchain]
packages = ["musl-cross-{arch}"]
```

Substitution tokens available in any package string:

- `{triple}` — from `[triples.<libc>]`
- `{arch}` — the port arch: `aarch64`, `armv7`, or `x86_64` (the `armv7h`
  target maps to `armv7` for package names)

- New libc → add `[triples.<libc>]` and `[libc.<libc>.*]` entries.
- New arch → one line in each `[triples.<libc>]` table.
- New capability → a new `<capability>` key in the relevant libc/mode tables
  (e.g. `cxx-toolchain`, a future `sysroot`).

## CROSS_COMPILE is derived, not declared

`CROSS_COMPILE` is computed from the libc triple, so the make prefix and the
toolchain packages cannot disagree:

```
glibc native:  ""
glibc cross:   triples.glibc[target_arch] + "-"
musl:          triples.musl[target_arch]  + "-"   # always, even natively
```

- The per-port `triple` override (e.g. samsung `arm-eabi`) flows into *both*
  package resolution and the derived `CROSS_COMPILE`.
- An explicit `[build].cross_compile` remains honored as a final escape hatch
  (wins over the derivation) for a port that truly needs it.

## Resolver contract (Go)

Lives in `internal/toolchain`, consumed by `resolveBuildPlan`:

```
Resolve(caps []string, targetArch, triple, libc string, cross bool)
    (Resolution, error)

type Resolution struct {
    Packages     []string
    CrossCompile string
}
```

Inputs:

- `caps` — the port's `capabilities`.
- `targetArch` — the port's `target_arch` (may be empty for host-native tools).
- `triple` — the port's `triple` override, else `""`.
- `libc` — the package's `ResolvedLibc()` (`glibc` default, or `musl`).
- `cross` — `true` for a cross build, resolved upstream from `use_qemu` and
  host-vs-target in `resolveBuildPlan`.

Algorithm, per capability:

1. Resolve triple: port override → `triples[libc][targetArch]`. A musl build
   with a target arch but no triple is a plan-time error.
2. Pick the `[libc.<libc>.<mode>.<capability>]` cell.
3. If the cell is `unsupported = "msg"` → error with that message.
4. If no cell exists → error naming the capability, libc, and mode.
5. Substitute `{triple}` and `{arch}` in each package string. A referenced
   token with no value is a plan-time error.

`CrossCompile` is `""` for native glibc builds, the glibc triple prefix for
cross glibc builds, and the musl triple prefix for every musl build.

**Fail-fast:** every error above fires at plan time, before any source
download or package install.

## Manifest fields (`internal/manifest`)

- `[package].libc` — `"glibc"` (default) or `"musl"`.
- `[build].capabilities` — abstract build requirements.
- `[build].triple` — per-port triple override.
- `[build].target_arch` — architecture the artifact targets.
- `[build].cross_compile` — explicit override, rarely needed.
- `[build].build_deps` — normal PeacockOS package names, no alias table.
- `[build].build_dep_packages` — local PeacockOS ports built first and
  installed into the build root (host tools, or target artifacts when the
  consuming build runs in the target chroot).
- `[build].build_dep_sysroot` — local PeacockOS ports built for the target
  and merged into the cross toolchain's `/usr/<triple>` sysroot. Use it for
  target libraries a cross build links against (`ncurses`, `openssl`,
  `zlib`); they never overwrite the host build root's `/usr`.

## Migration notes

- Base packages use `libc`; `[package].flavor` is guest/compat metadata and is
  not read by the base build path.
- `flavors/*/aliases.toml` build alias tables are retired from the base path.
  Guest blueprints and native-package selections remain separate.
- Device kernel ports use `cross-gcc-*` or `musl-cross-*`, never a distro
  cross package.
- `build_deps = ["base-devel"]` is not a PeacockOS name; new ports name the
  actual packages they need. Autotools ports declare `gcc`, `make`, and
  `gawk`; make-only ports declare `gcc` and `make`; patch users declare
  `patch`; diff/cmp users declare `diffutils`; Perl users declare `perl`.
  The `peacock-build` rootfs does not supply them.

## Non-goals

- **Feather-as-installer.** A missing capability fails fast; it never falls
  back to a distro package manager.
- **A second build rootfs per libc.** Both libcs are normal packages in one
  repository. The shared `peacock-build` rootfs carries ftr, glibc, and POSIX
  basics; the native `gcc` and optional compilers such as `musl-cross-*` are
  ordinary build dependencies installed into the sandbox overlay.
- **Non-C toolchains.** The table shape is generic, but only the capabilities
  a port needs are defined.
