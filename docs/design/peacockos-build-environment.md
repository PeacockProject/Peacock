# Plan: PeacockOS native build environment

Status: **approved** — Phase 1 implemented. Phase 2 is implemented and
verified on x86_64 and aarch64: the toolchain ports build, the one-time
bootstrap publishes signed normal packages to genmirror, and `peacock rootfs
build` assembles, signs, and verifies the shared `peacock-build` rootfs
(sections 21, 21.1, and 21.2). The sandbox build path uses the rootfs feather
DB and installs declared `build_deps` with the rootfs's own ftr (section 9.2).
The legacy Arch/ALARM chroot, `feather-jail`, and native producer lanes were
removed on 2026-12-02; every build now runs in the bwrap sandbox over a
feather rootfs (section 21.3). aarch64 is cross-built from x86_64 with
`cross-gcc-aarch64` (glibc 2.42 + Linux UAPI 6.16.3) and
`musl-cross-aarch64`; a native aarch64 bootstrap host is not required.
Scope: `Peacock` (`internal/rootfs`, `internal/builder`, `internal/sandbox`,
`internal/pipeline`, `cmd/peacock`), `peacock-ports` (base/toolchain ports and
libc variants), `feather`/`ftr`, and the `pkgd` worker.
Related: `build-components.md`, `feather-packaging.md`,
`toolchain-capabilities.md`, `../LIVE-ISO-AND-INSTALLER-PLAN.md`.
Supersedes: the Arch/ALARM-rootfs + pacman build environment, pacman-DB
filtering in the sandbox, and binary repacks of distro packages as build
dependencies.

> **Current channel (2026-12-08):** the legacy `/peacock` and `/stable`
> genmirror trees referenced throughout this document have been removed.
> `edge` is the only served channel: `/edge/{x86_64,aarch64,images}`,
> `/blueprints/edge`, `/flavors/edge`, and `/firmware/edge`. Older
> `/peacock` and `/stable` URLs below are preserved as historical build
> records; the published `peacock/rootfs` snapshots were also removed, so
> build a rootfs locally under `/var/lib/peacock/rootfs/`.

## 1. Problem

PeacockOS could not build itself. The base layer was assembled from packages
whose build environment was an Arch/ALARM rootfs supplied by the host. That
rootfs supplied the compiler, libc, headers, make, Python, Perl, and most
libraries; a second, special-purpose channel filled only the gaps with
repacked Arch/ALARM binaries. This had three consequences:

1. **The base does not own its build environment.** A PeacockOS package build
   depends on a different distro's rootfs and package database. PeacockOS does
   not own the toolchain that produces its own base.
2. **The package manager was not authoritative.** The sandbox read the
   rootfs's pacman DB to decide what was installed, then installed missing
   build dependencies from the special-purpose channel. The native feather DB
   in a PeacockOS rootfs was not the source of truth.
3. **The build environment is not PeacockOS.** Guest flavors (Arch, Debian,
   Alpine, ...) are separate payloads under `/flavors/<flavor>`. They must
   never define or supply the environment used to build the PeacockOS base.
   The former build-flavor axis (`arch`/`debian`/`alpine`) conflated the two.

The goal is not "make the current build work with fewer Arch packages". The
goal is: **a PeacockOS rootfs, assembled by ftr from PeacockOS source ports
with a native feather DB, is the only build environment for PeacockOS
packages.** A one-time bootstrap publication may use a native host compiler
to produce the first normal PeacockOS toolchain packages. Once they are
published, every build runs inside the shared PeacockOS rootfs using
published PeacockOS binaries.

## 2. Hard constraints

These are non-negotiable for this plan.

- **PeacockOS is its own distro.** The base layer owns `/`, its libc, its
  toolchain, its init, and its package manager. Guest flavors are installed
  under `/flavors/<flavor>` and remain owned by their own package manager.
- **The build rootfs is PeacockOS.** It is assembled by ftr from PeacockOS
  `.feather` packages. It carries a populated `var/lib/feather` database.
  It is not an Arch, ALARM, Debian, Alpine, or Fedora rootfs.
- **No pacman DB import or parsing in the base build path.** No
  `pacman -r`, no `pacman.conf`, no `var/lib/pacman`, no reading Arch package
  metadata to decide what is installed. ftr's own installed DB is the
  authority.
- **No binary repacks of distro packages as build dependencies.** Build
  dependencies are normal PeacockOS source ports, built from source by
  PeacockOS and published to the normal feather repository.
- **One repository/channel.** Build dependencies and runtime packages are
  normal packages in the normal per-arch `peacock` repository. There is no
  separate dependency channel or index, and no special client configuration.
- **Rolling release.** Do not freeze build dependencies to a distro snapshot
  and do not pin a distro archive URL. A build rootfs is versioned by digest
  and records the package versions it contains, but the project continues to
  roll forward by rebuilding the rootfs from the current repository.
- **Preserve component boundaries.**
  - The rootfs provider owns assembly, normalization, versioning, and
    signing of build rootfs artifacts.
  - The build core owns manifests, source staging, phase execution, and
    artifact assembly. It never calls `sudo`, `chroot`, or `mount`.
  - The sandbox owns namespaces, overlay mounts, `/proc`, `/dev`, `/sys`,
    DNS, caches, and command execution.
  - The image assembler owns disk images, runtime base assembly, and
    bootloader installation. It never reuses the build rootfs as a compiler
    environment.
- **Signing keys never enter the sandbox.** Build jobs see public keys only.
  Artifacts are signed outside the sandbox by the normal signing step after
  the build exits.
- **`ftr` is never setuid and never gains file capabilities.** It is a client
  and an installer, not a privilege boundary.
- **No special build-tool prefixes or mount points.** Do not create
  `/tools`, `/peacock-bin`, `/opt/peacock-tools`, or any parallel install
  tree for build tools. If a tool belongs in the build environment, it is
  installed at its normal FHS path (`/usr/bin`, `/bin`, `/usr/lib`, ...) by
  a normal package. The rootfs provider uses ftr's existing `--root` and
  `FTR_DB_ROOT`; it does not invent a second root layout.
- **No implementation before this plan is reviewed.** Write the plan, review
  it, then implement.

## 3. Decisions

### 3.1 Native ABI: glibc; static recovery: musl

PeacockOS's native base and build rootfs use **glibc**, built by PeacockOS
from source. This keeps the existing base and desktop source ports
(`bash`, `util-linux`, `openssl`, `openrc`, `elogind`, X11/XFCE/WebKitGTK)
on their normal libc assumptions and avoids a simultaneous libc porting
project. The guest flavors remain separate; a guest's libc is irrelevant to
the base build environment.

Static tools used by PRP, initramfs, and recovery (`ftr`, `busybox`,
`dropbear`, `e2fsprogs-prp`, `libnl`, `mkbootimg`, `util-linux-prp`,
`wpa_supplicant`, `peacock-oobe`, `peacock-init`) are built with a
PeacockOS-built **musl cross toolchain** and linked statically. musl is
chosen for these tools because static glibc has NSS and dynamic-loader
caveats; the existing ports already assume a static musl target.

This gives two toolchains, both owned by PeacockOS:

| Toolchain | Target | Used for |
| --- | --- | --- |
| `gcc` native | `<arch>-linux-gnu` | base/build rootfs, dynamic userland, desktop |
| `cross-gcc-armv7`, `cross-gcc-x86_64` | `<triple>` (freestanding, no libc) | device kernels, bootloaders |
| `cross-gcc-aarch64` | `<triple>` + glibc sysroot in `/usr/aarch64-linux-gnu` | aarch64 kernels and bootstrap of aarch64 userspace |
| `musl-cross-<arch>` | `<triple>` (self-contained musl sysroot) | PRP/initramfs/recovery static binaries |

`cross-gcc-aarch64` is the full variant: binutils, the target Linux UAPI
headers, glibc 2.42, and GCC 15.2 are built as one package, so the same
compiler links aarch64 kernels freestanding and aarch64 glibc programs from
a cross build. Target libraries such as `ncurses`, `openssl`, and `zlib` are
built with it and merged into the same sysroot through
`[build].build_dep_sysroot`; they are never installed over the host `/usr`.

The architecture word in `cross-gcc-<arch>` and `musl-cross-<arch>` is the
PeacockOS port architecture (`aarch64`, `armv7`, `x86_64`); the exact GNU
triple comes from `toolchains.toml`.

No `zig`, no Linaro prebuilt tarballs, no distro cross packages.

### 3.2 Libc is the only build axis

The `[package].flavor` build axis (`arch`/`debian`/`alpine`) is retired for
PeacockOS base packages. A package declares its target libc instead:

```toml
[package]
libc = "glibc"   # glibc | musl; default is glibc
```

- `glibc` — native toolchain, dynamic userland, desktop, and the toolchain
  itself. This is the default.
- `musl` — musl cross toolchain, used for static recovery/initramfs binaries.

There is no `native`/`static`/`live`/`bootstrap` package profile and no `kind`
or `stage` field in package or rootfs metadata. A desktop package is an
ordinary glibc package pulled in by the `peacock-live` metapackage. A static
tool is an ordinary musl package; static linking is a port/build-system
concern (`LDFLAGS`, `--disable-shared`), not a manifest switch. Bootstrap is
an operational label for the one-time publication run, not metadata in an
artifact.

`flavors/<flavor>/aliases.toml` is removed from the build path. Guest flavor
metadata under `flavors/` (blueprints, native package selections) remains
and is unrelated to building the base.

### 3.3 Bootstrap publication is the only host-seeded step

A native host compiler is allowed exactly once, on the maintainer's
provisioning host, to build the first normal PeacockOS toolchain packages
from upstream source tarballs. That work is a host-side bootstrap runbook,
not a `peacock rootfs` mode and not a separate rootfs stage:

- it runs on a native host of the target architecture with a host compiler;
- host tools execute the build, but the target sysroot is always a PeacockOS
  seed tree populated by ftr;
- the resulting `linux-headers-<version>`, `binutils`, `glibc`, `gcc`, core
  build tools, and `feather` packages are normal PeacockOS packages, signed
  and published to the normal per-arch repository;
- UAPI headers are separate versioned packages
  (`linux-headers-6.16.3`, `linux-headers-7.2.rc2`) generated from the
  matching kernel source. Kernel packages advertise the `linux`, `linux-prp`,
  and `linux-headers` virtuals at their own version but install no headers.
  The exact-name `linux-headers` metapackage depends on the pinned version
  the native `gcc` package requires;
- the initial bootstrap packages are built once, on the maintainer's
  machine. Users and buildbots install the published binaries; they do not
  rerun the bootstrap.

After publication, `peacock rootfs build` assembles the shared
`peacock-build` rootfs from the normal repository. That rootfs is minimal:
ftr, glibc, and the POSIX basics only. Each package build installs its
declared `build_deps` with ftr into the sandbox overlay, so gcc, make, perl,
and the other build tools are never baked into the shared rootfs. The
artifact is published once and reused by the build farm and by anyone who
wants a build environment. Every later rootfs is a normal refresh assembled
from published packages. Toolchain updates are normal package updates; there
is no second bootstrap stage.

### 3.4 One normal repository

There is one signed feather repository per architecture:

```
https://genmirror.peacockos.org/peacock/<arch>/
    index.toml
    index.toml.sig
    <name>-<version>-<pkgrel>-<arch>.feather
    <name>-<version>-<pkgrel>-<arch>.feather.sig
```

Build dependencies are ordinary packages in this repository. The rootfs
provider and the sandbox use this repository. There is no separate dependency
URL, no alternate-repository flag, and no second index.

Rootfs artifacts are published alongside it under
`https://genmirror.peacockos.org/peacock/rootfs/<arch>/<package-set>/<version>/`.

### 3.5 Guest flavors remain separate

The flavor payload (`/flavors/<flavor>`) is still installed by the flavor's
signed blueprint and its own package manager. It supplies userland, not the
kernel and not the build environment. The PeacockOS base supplies the kernel,
modules, init, and the ftr-managed base layer. No flavor package may appear
in a build rootfs manifest.

### 3.6 Compilers are normal packages

PeacockOS is a binary distribution. `gcc`, `binutils`, `glibc`, `make`, and
the other toolchain packages are published per architecture on genmirror like
any other package. There is no build-environment metapackage and no
compiler-only channel: a build rootfs carries ftr, glibc, and the POSIX
basics, and each package's `build_deps` are installed with ftr into the
sandbox overlay immediately before its build. The bootstrap script publishes
normal packages once; after that, users and buildbots install binaries from
the normal repository.

## 4. Target architecture

```
                         ┌──────────────────────────────┐
                         │ PeacockOS source ports       │
                         │ peacock-ports/base, device   │
                         └──────────────┬───────────────┘
                                        │ build
                                        ▼
┌──────────────────┐    ┌──────────────────────────────┐
│ bootstrap        │───▶│ PeacockOS build rootfs       │
│ host compiler    │    │ ftr DB, glibc toolchain,     │
│ (once, maintainer)│   │ core tools, normal repo      │
└──────────────────┘    └──────────────┬───────────────┘
                                        │ signed manifest + digest
                                        ▼
                         ┌──────────────────────────────┐
                         │ bwrap sandbox                │
                         │ overlay rootfs, no sudo,     │
                         │ no chroot, no mount, no keys │
                         └──────────────┬───────────────┘
                                        │ .feather artifacts
                                        ▼
                         ┌──────────────────────────────┐
                         │ normal peacock repository    │
                         │ signed by worker             │
                         └──────────────┬───────────────┘
                                        │ ftr install
                                        ▼
                         ┌──────────────────────────────┐
                         │ runtime base rootfs + image  │
                         │ base + device + guest flavor │
                         └──────────────────────────────┘
```

Ownership:

| Component | Owns | Must not own |
| --- | --- | --- |
| rootfs provider | rootfs assembly from a package set, ftr DB, normalization, manifest, signature | package source builds, sandbox execution |
| build core | manifest parsing, source staging, build phases, artifact assembly | rootfs assembly, mounts, `sudo`, `chroot`, package-manager DBs |
| sandbox | bwrap namespaces, overlay, `/proc`, `/dev`, `/sys`, DNS, caches | rootfs contents, signing keys, host package manager |
| worker | queue, rootfs selection, signing handoff, publishing, repo index | package build logic, rootfs internals |
| image assembler | runtime base assembly, disk image, bootloader | build rootfs, compiler environment |

## 5. Package taxonomy and libc variants

### 5.1 New and changed ports

All paths are under `peacock-ports/base/`. Toolchain ports are flat like the
rest of the tree; the manifest parser and `find_port_dir` must not learn a
new nesting scheme.

**Native toolchain**

| Port | Purpose | Key build notes |
| --- | --- | --- |
| `linux-headers-<version>` | UAPI headers for glibc and userland | `make headers_install` from the matching kernel source; one package per kernel UAPI version; installs `usr/include`; provides `linux-headers = "<version>"` |
| `linux-headers` | Pinned UAPI for the native toolchain | metapackage; depends on one `linux-headers-<version>`; `gcc` depends on this exact name so ftr does not choose a kernel provider |
| `binutils` | `as`, `ld`, `ar`, `ranlib`, `objcopy`, `strip` | native target; host cc for bootstrap publication, published cc afterward |
| `glibc` | libc, dynamic loader, headers, locale archive | `--prefix=/usr`, `--libdir=/usr/lib`, no distro patches |
| `gcc` | C/C++ compiler, libgcc, libstdc++ | one port build with C and C++ enabled; `--disable-bootstrap` compiles with the installed/host compiler, with no separate bootstrap metadata; runtime-depends on `linux-headers` so a `build_deps = ["gcc"]` install can compile anything |
| `gmp`, `mpfr`, `mpc`, `isl`, `zstd` | GCC build/runtime prerequisites | normal source ports; target-linked |
| `make`, `m4`, `bison`, `flex`, `gawk`, `sed`, `grep` | build tools | host copies may run early bootstrap scripts; published packages are installed as `build_deps` in the sandbox |
| `coreutils`, `findutils`, `diffutils`, `patch`, `tar`, `gzip`, `xz` | POSIX build environment | `coreutils`, `tar`, `gzip`, and `xz` are in the minimal rootfs; `findutils`, `diffutils`, and `patch` are normal `build_deps` |
| `bash` | `/bin/sh` provider | `provides = ["sh"]` |
| `perl` | OpenSSL/glibc/GCC build tooling | normal source port |
| `python` | Meson and some configure scripts | build a minimal Python with `zlib`, `openssl`, `libffi`, `expat` |
| `meson`, `ninja`, `pkgconf`, `autoconf`, `automake`, `libtool`, `gettext`, `texinfo` | build systems | normal source ports |
| `ncurses`, `readline`, `zlib`, `openssl`, `curl`, `ca-certificates` | libraries and HTTPS | ftr uses external `curl`; rootfs must carry it |
| `util-linux` | base runtime tools | dynamic glibc build |
| `busybox` | base rescue shell/applets | static musl build |
| `feather` | `ftr`, `ftr-agent`, `peacock-install` | static musl; ftr is the package manager |
| `qemu-user-static` | foreign-arch execution in the build rootfs | build from QEMU source; worker registers binfmt |
| `cross-gcc-aarch64` | aarch64 cross compiler with a glibc sysroot | binutils + target UAPI + glibc 2.42 + GCC 15.2; standard `/usr/bin/aarch64-linux-gnu-*` paths and `/usr/aarch64-linux-gnu` sysroot; builds kernels freestanding and aarch64 glibc userspace |
| `cross-gcc-armv7`, `cross-gcc-x86_64` | kernel/device cross compilers | binutils + freestanding GCC (no target libc); standard `/usr/bin/<triple>-*` paths; used with `-nostdlib` or a device sysroot |

Bootstrap compiler compatibility: GMP 6.3.0's configure probe is not C23-clean,
so `base/gmp/build.sh` pins `-std=gnu17`. GCC 15.2's bundled libcody is not
C++20-clean (`u8"..."` literals are `const char8_t[]`), and its configure
probe rejects any explicit `CXXFLAGS` dialect newer than C++11, so
`base/gcc/build.sh` and `lib/build/cross.sh` pin the host/build dialect to
`-std=gnu++17` and relax that probe to "at least C++11"; target libraries
stay on the target compiler's default dialect. These are compiler-dialect
pins for the bootstrap build, not new package axes. glibc keeps its x86_64 ABI layout (`/lib64` for the
loader and shared libc); the rootfs usr-merge link maps `/lib64` to
`/usr/lib`. GCC's x86_64 target libraries use the standard `/usr/lib64`
path, which Peacock's runtime library search already includes.


The `linux-headers-<version>` package is the UAPI contract. The native `gcc`
package depends on the exact name `linux-headers`, which resolves to the alias
metapackage and then to the pinned version; build scripts that need a specific
UAPI depend on the versioned name directly. No build rootfs package set has to
carry headers: installing `gcc` as a `build_dep` pulls them in. The kernel ports
(`linux-xiaomi-daisy`, `linux-xiaomi-ginkgo`, `linux-xiaomi-ginkgo-prp`,
`linux-oppo-a16`, `linux-samsung-jflte`) declare `[provides]` for `linux`,
`linux-prp`, and `linux-headers` at their own version. Those virtuals are
capability slots for users and future dependency clauses; they do not install
headers. Versioned header packages exist for the two mainline trees now;
downstream `4.19` and `3.4` headers are added only when those kernels become
first-class build targets.

**Static/musl toolchain**

| Port | Purpose |
| --- | --- |
| `musl` | host-native musl libc, headers, and GCC specs under `/usr/lib/musl` |
| `musl-cross-aarch64` | `aarch64-linux-musl` binutils + GCC + musl sysroot |
| `musl-cross-armv7` | `arm-linux-musleabihf` toolchain |
| `musl-cross-x86_64` | `x86_64-linux-musl` toolchain |

The `musl-cross-*` ports are glibc packages built with the native GCC, but
their output targets musl. They are not built inside the musl rootfs. The
package whose target matches the repository architecture installs the
unqualified `/usr/bin/musl-gcc` and `/usr/bin/musl-g++` wrappers; other target
packages install only the triple-prefixed tools, so several musl-cross
packages can coexist in one repository and rootfs. The native `musl` package
installs a host tree under `/usr/lib/musl` (headers, libraries, GCC specs) and
does not claim the unqualified wrapper names.

Each `musl-cross-<arch>` uses the standard cross-toolchain paths:
`/usr/bin/<triple>-gcc`, `/usr/bin/<triple>-g++`, `/usr/bin/<triple>-*`, and
a `/usr/<triple>/` sysroot. The package whose target matches the repository
architecture also installs the unqualified `/usr/bin/musl-gcc` and
`/usr/bin/musl-g++` wrappers; see above. Packages with `libc = "musl"` use
`$CC` from the wrapper; they do not call `zig`. These are normal package-owned
FHS paths, not a parallel build root.

Both binutils and GCC are configured with `--program-prefix=<triple>-`.
Without it, a target that matches the build host (`cross-gcc-x86_64` on an
x86_64 host) would install plain `as`, `ld`, and `gcc`, collide with the
native packages, and leave GCC's `/usr/<triple>/bin` tooldir without an
assembler. The same prefix leaves normal cross targets unchanged.

**Go (x86_64 build tooling only)**

The installer is a Go/Wails application and `peacock-host` is a Go CLI. The
base and build rootfs do **not** contain Go, and Go is not installed in the
live image. The Go ports are x86_64-only:

- `go-bootstrap-1.26.5` — the official upstream linux-amd64 binary
  distribution, installed under `/usr/lib/go-bootstrap`. It is only the
  self-hosting seed that a Go source build requires; it installs no
  `/usr/bin/go` and is never part of the shared rootfs. The tarball is
  checksum-pinned and installed by ftr from the normal repository like any
  other build dependency, not taken from the host.
- `go-1.26.5` — built from the upstream source tarball in the sandbox with
  `GOROOT_BOOTSTRAP=/usr/lib/go-bootstrap`, `GOROOT_FINAL=/usr/lib/go`,
  `GOTOOLCHAIN=local`, and `GOPROXY=off`. It installs `/usr/lib/go` plus the
  `/usr/bin/go` and `/usr/bin/gofmt` symlinks.
- Both packages drop upstream's intentionally unstripped ELF fixtures under
  `src/debug/{elf,dwarf}/testdata`. They are inputs to the standard library's
  own debug tests, not toolchain payload, and fail the package ELF audit.
- `go` is a build dependency of `peacock-host` and `peacock-installer`, not a
  runtime dependency of `peacock-live`, `peacock-runtime`, the
  `peacock-build` rootfs, or any aarch64 package.

The small Go base tools (`peacock-init`, `peacock-init-wrapper`,
`peacock-mkinitfs`) are rewritten in C and built with `musl-cross-<arch>`.
This removes Go from the aarch64 base and avoids an aarch64 Go bootstrap.
If the installer is later ported off Wails, the Go ports can be deleted.

**Removed/replaced ports**

- `base/toolchain-arm-eabi`, `base/toolchain-arm-linux-gnueabihf`, and any
  other prebuilt Linaro toolchain tarball ports: replaced by PeacockOS
  `cross-gcc-*` / `musl-cross-*` ports.
- The separate dependency recipe tree (all repack recipes): deleted.
- `zig` build dependencies in every port: replaced by the libc-selected
  `$CC`.
- `go` build dependencies in base ports: replaced by C rewrites or removed.
- `base/peacock-netdbg`: dev-only; remove from `peacock-base` before any
  production image (already flagged in the port description).

### 5.2 Package sets, not profiles

A rootfs is defined by the packages ftr installed into it, not by a `kind`
field. There is no build-environment metapackage. The shared build rootfs is
the artifact named `peacock-build`; its package set is a short, explicit list
of runtime primitives:

```sh
peacock rootfs build \
  --arch x86_64 \
  --name peacock-build \
  --package feather --package bash --package coreutils \
  --package sed --package grep --package tar --package gzip \
  --package xz --package curl --package ca-certificates \
  --package glibc \
  --repo https://genmirror.peacockos.org/peacock/x86_64 \
  --pubkey /etc/peacock/keys/peacock.pub \
  --out /var/lib/peacock/rootfs/x86_64/peacock-build/20261201 \
  --version 20261201
```

`glibc` is listed explicitly even though published `bash` and `coreutils` do
not depend on it: a rootfs with no libc cannot execute ftr, tar, or anything
else. The list has no compiler, no make, and no headers. Every build tool a
package invokes is declared in that package's `build_deps`; ftr installs the
missing ones into the sandbox overlay immediately before the build (section
9.2). `musl-cross-*`, `qemu-user-static`, static tools, runtime, desktop, and
the rest are ordinary packages. A build that needs one lists it in
`build_deps` or installs it with ftr; the shared rootfs does not have to
contain every optional tool.

`gcc`, `binutils`, `glibc`, `make`, and the other toolchain packages are
normal packages in the per-arch genmirror repository. Installing them with
ftr is a binary install, not a rebuild. There is no compiler channel, no
bootstrap package set, and no metapackage standing in for the rootfs package
list.

The first published `peacock-build` rootfs is built once on the maintainer's
host from the initial published packages. Everyone else downloads that
rootfs; they do not bootstrap their own.

```toml
# base/peacock-runtime/package.toml
[package]
name = "peacock-runtime"
version = "0.1.0"
description = "PeacockOS base runtime: PID 1, busybox, ftr, net, OOBE."
depends = ["glibc", "peacock-init", "busybox", "util-linux", "feather",
           "peacock-net", "peacock-oobe", "peacock-fb-logger"]

[install]
layout = "meta"

[build]
type = "raw"
```

`base/peacock-base/package.toml` becomes the compatibility metapackage that
depends on `peacock-runtime` (and, for images, the device port is added by
the assembler). It must not depend on a guest flavor.

### 5.3 Libc and dependency names

- `[package].libc` is new and optional; absent means `glibc`. Valid values are
  `glibc` and `musl`. There is no `link`, `kind`, `stage`, or `profile` key.
- `libc` selects the compiler and target library, not a rootfs or a package
  channel. Both libcs are normal packages in the same per-arch repo.
- `[build].build_deps` and `[build].build_dep_packages` are **Peacock package
  names**, resolved directly by ftr. There is no per-flavor alias table.
- The shared build rootfs supplies only ftr, glibc, and POSIX basics. Every
  other tool the build invokes must be declared. An autotools port declares
  `gcc`, `make`, and `gawk` (configure and `config.status` use awk); a make
  port declares `gcc` and `make`; a port that applies patches declares
  `patch`; a port that uses diff/cmp declares `diffutils`; a port that runs
  Perl declares `perl`. A port that needs a library or a musl cross compiler
  lists the normal package name, for example
  `build_deps = ["openssl", "ncurses"]` or
  `build_deps = ["musl-cross-x86_64"]`.
- A capability-resolved toolchain is implicit. `capabilities =
  ["c-toolchain"]` resolves to `gcc` for native glibc, `cross-gcc-<arch>` for
  cross glibc, and `musl-cross-<arch>` for musl, so the port does not repeat
  that package in `build_deps`.
- `[build].dependencies` remains for runtime/device dependencies used by the
  image and dependency walker. It is not a build-environment escape hatch.
- `capabilities` remains, but `toolchains.toml` is keyed by libc. Native and
  cross are build modes, not package flavors, so they stay as the second
  table key:

```toml
[libc.glibc.native.c-toolchain]
packages = ["gcc"]

[libc.glibc.cross.c-toolchain]
packages = ["cross-gcc-{arch}"]

[libc.musl.native.c-toolchain]
packages = ["musl-cross-{arch}"]

[libc.musl.cross.c-toolchain]
packages = ["musl-cross-{arch}"]
```

`{arch}` maps to `aarch64`, `armv7`, or `x86_64`. The GNU triple for
`CROSS_COMPILE` comes from `[triples.glibc]` / `[triples.musl]`. There are
no Arch, Debian, or Alpine package names in this file after the migration.
The desktop Go toolchain is a build dependency of `peacock-host` and
`peacock-installer`, not a libc variant.

### 5.4 Runtime dependencies vs build dependencies

Keep the distinction explicit:

- `[package].depends` — installed with the package in the runtime image.
- `[build].build_deps` / `build_dep_packages` — installed only into the
  sandbox overlay for the build. ftr runs inside the sandbox with the
  rootfs's own `/usr/bin/ftr`, `/etc/feather/feather.conf`, and keyring; it
  treats the rootfs feather DB plus the overlay upper as the installed set,
  and installs only the missing packages.
- `build_dep_packages` — local ports that must be built first and installed
  into the sandbox. They are still normal packages; the distinction is only
  build ordering.
- `[build].dependencies` — device/runtime packages the legacy image path
  walks; not installed into the build rootfs.

No build dependency may be satisfied by a guest flavor package. The sandbox
never sees `/flavors`.

## 6. Bootstrap publication and the shared build rootfs

Bootstrap is a one-time publication step, not a permanent build stage. It
produces the first normal PeacockOS toolchain packages, publishes them, and
assembles the shared `peacock-build` rootfs. It runs once on the maintainer's
host; users and buildbots only download the published packages and rootfs.

### 6.1 One-time bootstrap publication

The bootstrap runbook is a checked-in host script
(`peacock-ports/tools/bootstrap-toolchain.sh`), not a `peacock rootfs` mode.
It runs on a native host of the target architecture. Host requirements:

- a native C/C++ compiler (`gcc`/`g++` or `clang`/`clang++`), `make`, and a
  Go toolchain;
- `tar`, `gzip`, `xz`, `bison`, `gawk`, `perl`, `python3`, `curl`, `git`,
  `pkg-config`, and `minisign`;
- `bwrap` 0.13.1 or newer, used only to smoke-test the finished rootfs;
- no Arch/ALARM/Debian/Alpine rootfs, no distro package database, and no
  `sudo`, `chroot`, or `mount`.

The host compiler is used only to execute the initial bootstrap builds. The
target sysroot is always a PeacockOS tree assembled by ftr; host headers and
host libraries are never installed into it. The bootstrap is native; do not
bootstrap aarch64 from an x86_64 host.

Runbook:

1. **Host tools.** Build `ftr-host` from `feather/` and `peacock-host` from
   `Peacock/cmd/peacock` with the host compiler. Do not generate a private
   key for the bootstrap. Every package is signed with the normal genmirror
   package key, outside the sandbox, before it is installed into the seed or
   published.
2. **Seed tree.** Create an empty `$BOOTSTRAP/sysroot`, a work directory, and
   a local build repository `$BOOTSTRAP/repo/x86_64`.
3. **Bootstrap loop.** The script drives the existing `package.toml` and
   `build.sh` recipes in Appendix B order, using
   `peacock build-packages --host-build --seed-root $BOOTSTRAP/sysroot`.
   `--host-build` is operator-only, refuses to run under the worker or CI,
   never runs a package manager, and is not reachable from the normal build
   lanes. Every artifact is packed by the normal package assembler, signed
   with the normal package key through the normal signing step, and installed
   into the seed with `ftr-host install --root $BOOTSTRAP/sysroot` and
   `FTR_PUBKEY=/etc/peacock/keys/peacock.pub`. If the signing key lives on a
   separate signer host, the runbook pauses for that signing step; it never
   substitutes a local or temporary key.
4. **Compiler handoff.** `linux-headers-<version>` (and the `linux-headers`
   alias), `binutils`, `glibc`, the GCC prerequisites, and `gcc` are compiled
   with the host C/C++ compiler and the seed as `--sysroot`. The GCC port
   produces both the C and C++ compilers.
   Once it is installed, the script switches to
   `$BOOTSTRAP/sysroot/usr/bin/gcc` for every later package. Host `make`,
   `bison`, `perl`, and `python3` keep executing build scripts until their own
   ports are installed; target headers and libraries always come from the
   seed.
5. **Static ftr.** Build `musl-cross-x86_64` with the bootstrap GCC, then use
   it to build static `feather`. Static tools declare `libc = "musl"` and use
   the musl cross compiler. `feather` is the package manager needed by the
   shared rootfs; the other static tools are ordinary packages built and
   published later. The native `musl` package (headers, libraries, and GCC
   specs under `/usr/lib/musl`) is published as an ordinary package but is not
   part of the ftr bootstrap path.
6. **Publish.** Sign each package with the normal package key, generate and
   sign the index, and publish through the normal repository path. Once
   published, they are ordinary packages in `genmirror/peacock/<arch>`; there
   is no bootstrap channel, bootstrap signing key, or stage metadata.
7. **Shared rootfs.** Assemble the minimal `peacock-build` artifact from the
   normal repository:
   ```sh
   peacock-host rootfs build \
     --arch x86_64 \
     --name peacock-build \
     --package feather --package bash --package coreutils \
     --package sed --package grep --package tar --package gzip \
     --package xz --package curl --package ca-certificates \
     --package glibc \
     --repo https://genmirror.peacockos.org/peacock/x86_64 \
     --pubkey /etc/peacock/keys/peacock.pub \
     --out /var/lib/peacock/rootfs/x86_64/peacock-build/20261201 \
     --version 20261201
   ```
   Sign it with the rootfs key on the signer host, publish it under
   `rootfs/<arch>/peacock-build/<version>`, and switch `current` to it.
8. **Verify and smoke-test.** Verify the published rootfs with
   `--require-package feather`, then run `ftr --version` and a trivial
   sandboxed C build whose port declares `build_deps = ["gcc", "make"]`.
   The build exercises ftr installing gcc and make into the overlay; the
   rootfs itself stays free of build tools. Keep the rootfs as the shared
   artifact.

The bootstrap host does not keep or publish a special rootfs. The first
shared rootfs artifact is named `peacock-build`; that is an artifact name,
not a package. The initial packages were built with the host compiler, but
from that point they are normal PeacockOS binary packages. If the toolchain is ever lost, rerun the checked-in bootstrap
runbook to publish a new known-good set; that is recovery, not a permanent
stage.

### 6.2 The shared build rootfs

`peacock-build/current` is the farm's standard build rootfs and the shared
artifact offered to users. It is assembled by ftr from published packages
and has a native feather DB. `peacock rootfs build` is a generic installer;
workers and users do not recompile the rootfs. Users who need a different
package selection can assemble their own rootfs from the same normal
repository; `peacock-build` is an artifact name, not a required channel.

The shared rootfs is deliberately minimal: ftr, glibc, bash, coreutils, sed,
grep, tar, gzip, xz, curl, and ca-certificates. It carries no gcc, make,
headers, Perl, Python, or autotools. All project package builds run in the
shared rootfs and ftr installs the package's declared `build_deps` — plus
local `build_dep_packages` artifacts and optional tools such as
`musl-cross-*` or `qemu-user-static` — into the per-build overlay from the
normal repository before the build script runs. The rootfs lower layer is
never modified.

TODO: add a persistent content-addressed package cache to ftr, comparable to
`apk` and `pacman`. Today `ftr` downloads each archive to a temporary file
and unlinks it, so assembling the same rootfs twice re-downloads the same
packages. A cache would make rootfs refreshes and repeated sandbox builds
faster while keeping the tree digest independent of cache state.

The one-time bootstrap artifacts have now been rebuilt inside the shared
rootfs. `autoconf`, `automake`, `libtool`, `texinfo`, `perl`, `libxcrypt`,
`findutils`, `bash`, `gzip`, `gawk`, `make`, `file`, `gperf`, `coreutils`,
`python`, and `curl` were rebuilt in the sandbox first; `cmake` is a normal
port built the same way. The final six — `glibc`, `gmp`, `openssl`, `zstd`,
`diffutils`, and `gettext` — were rebuilt at pkgrel 2 against rootfs-5 with
the normal `build_deps` flow. Their superseded `-1` archives were unindexed
and kept in `bootstrap/rollback/unindexed-20261201`, together with the stale
`autoconf-2.72-1`, `automake-1.18.1-1`, and `perl-5.42.0-1` entries. All 60
artifacts referenced by the index are free of build-host paths and debug
sections.

A fresh artifact must still be scanned before publication: a rebuild that
embeds the host sysroot means a `build_deps` entry or a build script input is
missing.

Libtool-driven builds must declare `findutils` in `build_deps`. Libtool
uses `find` to enumerate the objects of a convenience library; when `find`
is absent it silently links none of them. That produced a truncated static
`libstdc++.a` in the first native `gcc` build and an `XSParagraph.so`
missing its bundled gnulib symbols in `texinfo`.

The packaging tidy phase must not depend on optional tools. It recognizes
ELF files from their magic bytes with `od`, and the builder installs
`findutils` for every build, so `find` and `od` are always present. A
missing tool aborts the package build instead of silently skipping the
strip. Do not decide whether a file is stripped by searching for the
literal string `.debug_info`: binutils, gcc, and libmagic carry section
names as ordinary data. Final verification parses ELF section headers.
Static archives (`.a`) are skipped by design because they are build inputs,
not runtime payload. Cross-toolchain packages set `CROSS_COMPILE` to their
own `<triple>-` before tidy so the just-built target strip handles the target
sysroot. Tidy then also tries the native strip, because the package contains
both host tools and target libraries and each strip understands only its own
ELF machine.

### 6.3 Toolchain updates are normal package updates

There is no second bootstrap and no mass rebuild. To update `gcc`, `glibc`,
`binutils`, or another toolchain package:

1. build the new version in the current shared rootfs;
2. publish it like any other package;
3. assemble a new `peacock-build` rootfs from the normal repo with the same
   explicit package list, verify it, sign it, and switch `current`.

The old rootfs remains available for rollback. The first toolchain is
host-built; a later `gcc` update built with the shared rootfs is the native
build check. It is a normal package update, not a separate stage or a full
rebuild.

### 6.4 Bootstrap is not a channel, stage, or build mode

- The bootstrap script publishes normal packages. It is not a package set,
  channel, rootfs type, or permanent build lane.
- `peacock rootfs build` and the normal worker know only "install this package
  set from this repo". There is no `--stage`, `--profile`, or bootstrap
  branch in them.
- `--host-build` exists only on the bootstrap script's `build-packages`
  invocation. The worker does not pass it, and CI rejects it.
- After the first publication, a rootfs is rebuilt from the normal repo like
  any other package set; there is no permanent second build system.

This keeps one repository and one build model while allowing the single
host-seeded publication that any new distro needs.

## 7. Normal repository and signing

### 7.1 Repository layout

One repository per architecture, one channel:

```
genmirror/peacock/<arch>/
    index.toml
    index.toml.sig
    <name>-<version>-<pkgrel>-<arch>.feather
    <name>-<version>-<pkgrel>-<arch>.feather.sig
```

`ftr index --arch <arch> --name peacock <dir>` generates `index.toml` from
the `.feather` archives. The index carries name, version, description,
layout, depends, provides, conflicts, sha256, size, and arch. The normal
signing step signs the index with the genmirror minisign key and signs each
archive after the build.

There is no separate dependency directory, index, URL, or repo name. A
package is a build dependency only because another package lists it in
`build_deps`; it is otherwise a normal package.

### 7.2 Publication order

The worker publishes in this order, using temporary names and atomic renames:

1. upload package payloads (`*.feather`);
2. upload package signatures (`*.feather.sig`);
3. generate and sign the new `index.toml`;
4. atomically replace `index.toml` and `index.toml.sig`;
5. for a rootfs job, upload `rootfs.toml`, `rootfs.toml.sig`,
   `rootfs.pub`, and the rootfs tarball/digest;
6. atomically replace the rootfs `current` pointer only after verification.

A client must never see an index that references an archive that has not
landed. Payloads are immutable once published; a rebuild gets a new
`pkgrel` or version.

### 7.3 Trust chain

- **Package signing:** genmirror minisign private key, package signer host
  only. The normal build worker triggers the signer after the sandbox exits;
  the bootstrap runbook uses the same signing step. The sandbox never sees
  it. The public key is shipped in the base keyring and in
  `/etc/feather/keys/peacock.pub`.
- **Rootfs signing:** a separate Ed25519 rootfs key, rootfs signer host only.
  The worker pins the rootfs public key. The sandbox does not need it.
- **Sandbox:** sees public keys only. It never sees a private key, a
  keyring with secret material, or a signing socket. The normal signing step
  signs after `bwrap` exits.
- **Bootstrap publication:** there is no bootstrap key and no separate trust
  root. The initial packages are signed with the normal genmirror package key
  by the normal signing path before they are installed into the seed or
  published. The bootstrap host generates no signing key.
- **Rolling release:** the repository index is current. A build rootfs
  records the package versions it contains, but the project does not pin a
  distro archive snapshot. Refreshing the rootfs is a normal job after a
  toolchain or libc change.

### 7.4 Rootfs publication

Rootfs artifacts are published per arch, package set, and version:

```
genmirror/peacock/rootfs/<arch>/<package-set>/<version>/
    rootfs.toml
    rootfs.toml.sig
    rootfs.pub
    rootfs.tar.zst
    rootfs.tar.zst.sha256
```

`peacock rootfs pack` writes the tarball with `rootfs.toml`, signature,
public key, and `tree/`. `peacock rootfs fetch` downloads the tarball,
verifies the manifest signature against the pinned rootfs public key,
extracts, and verifies the tree digest. Local build farms may use a directory
artifact directly; the tarball is for distribution.

## 8. Rootfs provider

Package: `internal/rootfs`. CLI: `peacock rootfs`.

### 8.1 Contract

The provider owns the build rootfs and nothing else. It:

- assembles a fresh tree from ftr packages;
- populates a native feather DB under `tree/var/lib/feather`;
- records the requested package set, package versions, repo, and provenance;
- normalizes ownership and removes pseudo-filesystems, caches, logs, and
  host paths;
- computes the tree digest and writes the manifest;
- never compiles package sources, never runs `pacman`/`apk`/`apt`, and never
  uses `sudo`/`chroot`/`mount`.

Signing is a separate step (`peacock rootfs sign`) on the signer host. The
rootfs build host does not hold the rootfs private key.

The provider runs ftr on the host as the build user, with `--root <tree>` and
`FTR_DB_ROOT=<tree>/var/lib/feather`. It does not use bwrap, a private tools
root, or a parallel install prefix. ftr already supports installing into a
target root; the target root does not need `sh`, `tar`, or `curl` before the
first package is installed, because ftr executes with the host's normal
tools. This is the same mechanism the PRP
`scripts/assemble-rootfs-feather.sh` reference already uses.

Package hooks run on the host with `FEATHER_PREFIX=<tree>`. The hook contract
is therefore part of the rootfs provider contract: every hook must be
relocatable and must mutate only `$FEATHER_PREFIX`. A package with a
non-relocatable hook is a package bug, not a reason to add a mount namespace
or a special tools directory. The provider test suite runs rootfs assembly
with a canary file outside the tree and asserts it is untouched; hooks are
reviewed like any other package code. The build sandbox still isolates
package build scripts; the rootfs provider is trusted provisioning over
signed packages.

### 8.2 CLI

```sh
peacock rootfs keygen --out ~/.config/peacock/rootfs-keys

peacock rootfs build \
  --arch aarch64 \
  --name peacock-build \
  --package feather --package bash --package coreutils \
  --package sed --package grep --package tar --package gzip \
  --package xz --package curl --package ca-certificates \
  --package glibc \
  --repo https://genmirror.peacockos.org/peacock/aarch64 \
  --pubkey /etc/peacock/keys/peacock.pub \
  --out /var/lib/peacock/rootfs/aarch64/peacock-build/20261201 \
  --version 20261201

peacock rootfs sign --dir /var/lib/peacock/rootfs/aarch64/peacock-build/20261201 \
  --key ~/.config/peacock/rootfs-keys/rootfs.key

peacock rootfs verify --dir /var/lib/peacock/rootfs/aarch64/peacock-build/20261201 \
  --full --require-signature --pubkey /etc/peacock/keys/rootfs.pub

peacock rootfs pack --dir ... --out rootfs-aarch64-peacock-build-20261201.tar.zst
peacock rootfs fetch --repo ... --arch aarch64 --package peacock-build \
  --version 20261201 --out ...
peacock rootfs show --dir ...
```

`--name` names the rootfs artifact; `--package` names actual packages.
`rootfs fetch` uses the artifact name in its `--package` argument, so
`--package peacock-build` there fetches the shared artifact, not a package.

`peacock rootfs verify --build` applies the strict `VerifyForBuild` checks
(package set, native feather DB, ftr privilege state, no distro state), and
`--require-package <name>` asserts a package-set member. Without `--build`,
`verify` keeps the generic manifest/digest/signature behavior.

`peacock rootfs prepare --from <chroot>` is retired. The only supported
source of a build rootfs is `rootfs build` from PeacockOS packages. A
`--from` import path may remain temporarily for test fixtures, but it is not
part of the build pipeline and must be removed before the native build
environment is declared complete.

`rootfs build` is a generic installer: it takes an arch, one or more package
names, a repo, and a public key, and installs that package set into a fresh
tree with ftr. It has no `--stage`, no `--profile`, no bootstrap branch, and
no knowledge of how the packages were produced.

### 8.3 Assembly algorithm

1. Validate `--arch`, the non-empty `--package` list, `--repo`, and the
   public key. Bootstrap validation may use the same command with a local
   build repo.
2. Create a fresh temporary tree. Do not reuse or copy an existing chroot.
3. Write a host-side ftr config for the assembly under the build's temporary
   directory, using the `--repo` URL and `--pubkey` path:
   ```toml
   [[repos]]
   name = "peacock"
   url = "<repo>"
   pubkey = "<pubkey>"
   ```
4. Import the package key into the target tree's keyring, then sync:
   ```sh
   FTR_KEYRING=<tree>/var/lib/feather/keyring \
     ftr key add <pubkey>
   FTR_CONFIG=<build-tmp>/feather.conf \
   FTR_DB_ROOT=<tree>/var/lib/feather \
   FTR_KEYRING=<tree>/var/lib/feather/keyring \
   ftr sync
   ```
   No `sudo`, `chroot`, `mount`, bwrap, `/tools`, or special install prefix.
   The keyring import is what lets the later install resolve and verify the
   archive signature.
5. Install every requested package into the target tree:
   ```sh
   FTR_CONFIG=<build-tmp>/feather.conf \
   FTR_DB_ROOT=<tree>/var/lib/feather \
   FTR_KEYRING=<tree>/var/lib/feather/keyring \
   ftr install --root <tree> --arch <arch> <package>...
   ```
   ftr resolves dependencies, skips installed packages using its own DB,
   verifies signatures and sha256, and runs hooks with
   `FEATHER_PREFIX=<tree>`. The target tree starts empty; ftr uses the host's
   normal `sh`, `tar`, and `curl`, not tools installed in the target.
6. Write the runtime repo config and public key into the tree:
   `/etc/feather/feather.conf` and `/etc/feather/keys/peacock.pub`. The
   package key is already in `var/lib/feather/keyring/` from step 4, so the
   in-sandbox ftr can verify installs. The config points at the normal
   per-arch repository. These are public files.
7. Run `ftr list` and record installed package names/versions. Require the
   requested package set to be present. Reject a tree that contains
   `/etc/pacman.conf`, `/var/lib/pacman`, `apk`, `apt`, or a guest flavor
   tree.
8. Remove `/proc`, `/sys`, `/dev`, `/run`, `/tmp` contents, package caches,
   logs, `/etc/resolv.conf`, `/etc/mtab`, and any assembly-only temporary
   files. Normalize ownership to the build user; make the tree writable by
   the build user.
9. Compute the deterministic tree digest, write `tree/.peacock-rootfs`, and
   write `rootfs.toml`. Signing is a separate `rootfs sign` step.

The provider never installs a package into the host `/`. ftr's `--root` and
`FTR_DB_ROOT` target the tree; hooks are required to honor `$FEATHER_PREFIX`.
There is no namespace, chroot, or special prefix hiding a bad hook.

### 8.4 Manifest extensions

Extend `rootfs.Info` with optional fields; old manifests still load, but
normal builds require the new fields:

```toml
[rootfs]
name = "peacock-build"
arch = "aarch64"
version = "20261201"
format = "directory"
sha256 = "<64 hex>"
created = "2026-12-01T12:00:00Z"
package_set = ["feather", "bash", "coreutils", "sed", "grep", "tar", "gzip", "xz", "curl", "ca-certificates", "glibc"]
package_db = "var/lib/feather"
repo = "https://genmirror.peacockos.org/peacock/aarch64"
packages = ["bash-5.3-1", "ca-certificates-20261105-1", "coreutils-9.7-1", ...]
```

`name = "peacock-build"` is the artifact name. `package_set` always lists
actual package names, never the artifact name and never a build metapackage.

Add a `[provenance]` table for audit:

```toml
[provenance]
build_rootfs = "<sha256 of the rootfs used to build these packages, or empty>"
toolchain = ["gcc-15.2.0-1", "binutils-2.44-1", "glibc-2.42-1"]
built_at = "2026-12-01T12:00:00Z"
```

`packages` is the authoritative installed set for audit; it is not a
dependency resolver. ftr's DB remains the runtime authority. There is no
`stage`, `profile`, `kind`, or `built_by` field. Bootstrap packages are
normal packages and do not produce a separate manifest. The tree digest
excludes `var/cache/feather/`, `var/lib/feather/sync/`, and `var/log/` so a
sync or log write does not invalidate an otherwise identical rootfs.

### 8.5 Verification for builds

Add `rootfs.VerifyForBuild(dir, arch, requiredPackages, requireSignature)`:

- manifest parses and the digest marker matches;
- full digest matches when `--full`;
- signature verifies against the pinned rootfs public key;
- `arch` matches the request;
- every name in `requiredPackages` (`feather` for the shared build rootfs)
  is in `package_set`, and the recorded `packages` list is non-empty;
- `var/lib/feather/local` exists and is non-empty;
- `usr/bin/ftr` exists and is executable;
- no `/etc/pacman.conf`, `/var/lib/pacman`, `/flavors`, or distro package
  manager state;
- `ftr` is not setuid and has no file capabilities.

The worker only reads rootfs artifacts under `PKGD_SANDBOX_ROOTFS_DIR`, which
contains published, production-signed rootfs versions.

The sandbox runner calls this before creating the overlay. A failed check is
a hard error, not a fallback to the host.

## 9. Build core changes

Package: `internal/builder` and `internal/pipeline`.

### 9.1 Build options and plan

Replace the build-flavor axis with the package's libc:

```go
type BuildOptions struct {
    Arch         string
    UseQemu      bool
    CrossCompile string
    // HostBuild and SeedRoot exist only for the bootstrap publication script.
    HostBuild    bool
    SeedRoot     string
    // ... existing include/lib/source options
}
```

`resolveBuildPlan`:

1. Parse `[package].libc` (default `glibc`) and `[build].build_deps`.
2. Reject `HostBuild` unless the caller is the checked-in bootstrap script;
   the flag is rejected when `CI` is set or when the worker invokes the
   builder.
3. Reject `type = "binary"` for every PeacockOS base package. There are no
   distro-package repacks in the base build.
4. Resolve `capabilities` through the libc table in `toolchains.toml`.
   Derive `CC`, `CXX`, `AR`, `RANLIB`, `STRIP`, `CROSS_COMPILE`, and
   `PKG_CONFIG` from the libc variant.
5. Resolve `build_dep_packages` as local Peacock ports and build them first.
6. Resolve `build_deps` as normal package names. Do not translate them
   through a flavor alias table. Do not inspect a pacman DB.
7. Fail fast if a dependency is not in the normal repo and not a local
   artifact. The error names the package and the repo.

### 9.2 Dependency staging

`BuildEnvironment.InstallPackages(packages []string)` remains the seam, but
its implementation is ftr-only and uses the rootfs's own feather state:

- The installed-package authority is the rootfs feather DB. The sandbox
  reads `<rootfs>/var/lib/feather` (lower) and the overlay upper, merges the
  two, and skips packages or capabilities that are already present.
- Missing `build_deps` are installed immediately before the build with the
  rootfs's own `/usr/bin/ftr`, `/etc/feather/feather.conf`, and keyring:
  `ftr sync`, then `ftr install --root / --arch <arch> <packages>`.
- There is no sandbox-local ftr config and no second dependency repository.
  The rootfs config is the single repository and trust authority.
- A `file://` repo named by the rootfs config is bind-mounted read-only into
  the sandbox at the same absolute path, so ftr can fetch from it. The normal
  lanes use the HTTPS repository; a host path never leaks into the build
  environment.
- Local build dependencies are passed as `.feather` paths and installed with
  the rootfs ftr into the same overlay. `build_dep_packages` are built first
  and staged the same way.
- Missing dependencies are a hard failure. Never fall back to `pacman`,
  `apk`, `apt`, a distro rootfs, or the host.

`prepareSandboxBuildDeps` keeps its recursive ordering and cache behavior,
but it builds normal ports, not separate dependency recipes. Its rootfs
selection is
by `arch`; libc-specific compilers such as `musl-cross-*` are normal build
dependencies, not a second rootfs.

### 9.3 Remove the legacy environment

- Delete `chrootBuildEnv` from the base build path. `build-packages` requires
  `--sandbox`, except for the operator-only `--host-build` used by the
  bootstrap publication script.
- Delete `EnsureBuildChroot`, `chroot_deps.go`, and the pacman-based
  `InstallPackages` path from `internal/builder`.
- Delete `ResolveBuildDeps` / `ResolveNativeDeps` and the
  `flavors/<flavor>/aliases.toml` lookup.
- Delete `internal/pacman` from the base build path. If a legacy guest
  producer still needs pacman, keep it in a clearly separate package that is
  not imported by `internal/builder` or `internal/rootfs`.
- `type = "binary"` and `lib/build/binary.sh` are removed from the base tree.
- The worker's `feather-jail` path and the native producer lane were removed
  on 2026-12-02; every worker build uses the bwrap sandbox.

### 9.4 Reproducible artifact assembly

`PackageArtifact` must produce deterministic archives:

- `SOURCE_DATE_EPOCH` from the package version/release or the source commit;
- `LC_ALL=C`, `TZ=UTC`, `umask 022`;
- `tar --sort=name --mtime=@$SOURCE_DATE_EPOCH --owner=0 --group=0
  --numeric-owner`;
- `gzip -n` or `zstd` with no timestamp;
- strip with the libc-selected `STRIP`, not a host `strip`;
- no build-host paths in binaries (`-ffile-prefix-map`,
  `-fdebug-prefix-map`).

The `.feather` manifest may carry an optional provenance block:

```toml
[provenance]
libc = "glibc"
rootfs = "<rootfs sha256>"
source_date_epoch = 1798761600
```

ftr ignores unknown manifest tables. The worker records the provenance in its
build log and repo metadata.

## 10. Sandbox changes

Package: `internal/sandbox`, `internal/builder/sandbox_build.go`.

### 10.1 Rootfs requirements

Replace the pacman requirements with feather requirements:

- `usr/bin/ftr` (static, executable, not setuid, no file capabilities);
- `bin/sh`, `usr/bin/tar`, `usr/bin/curl`, and a CA bundle;
- `etc/feather/feather.conf` with the normal `peacock` repo;
- `var/lib/feather/local` with the installed package DB;
- `var/lib/feather/sync` with the synced index (optional; can be refreshed);
- `var/lib/feather/keyring` with the public package key;
- glibc, because published `bash` and `coreutils` do not declare it;
- no gcc, make, headers, or other build tools in the base set. Declared
  `build_deps` are installed per build into the overlay.

The rootfs must not contain `/etc/pacman.conf`, `/var/lib/pacman`,
`/flavors`, `apk`, or `apt`. The runner rejects those.

### 10.2 Invocation

The bwrap invocation keeps the existing namespace and overlay model, with
feather state instead of pacman:

```
bwrap
  --die-with-parent --new-session --unshare-all [--share-net]
  --uid 0 --gid 0 --hostname peacock-build
  --clearenv
  --setenv PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
  --setenv HOME=/root --setenv TMPDIR=/tmp --setenv LANG=C.UTF-8
  --setenv TAR_OPTIONS=--no-same-owner
  --setenv FORCE_UNSAFE_CONFIGURE=1
  --setenv FTR_DB_ROOT=/var/lib/feather
  --setenv FTR_CONFIG=/etc/feather/feather.conf
  --setenv FTR_KEYRING=/var/lib/feather/keyring
  --overlay-src <rootfs> --overlay <upper> <work> /
  --proc /proc --dev /dev --ro-bind /sys /sys
  --tmpfs /tmp --tmpfs /run
  --bind <host-work>/build /work
  [--ro-bind <host-resolv> /etc/resolv.conf]
  [--ro-bind <host-hosts> /etc/hosts]
  [--ro-bind <local-repo> <local-repo> for a file:// repo]
  [extra binds for local artifacts]
  --chdir <dir> -- argv...
```

- Remove the pacman cache bind and `etc/pacman.conf` sanitization.
- There is no package-manager cache bind. ftr currently downloads each
  archive to a temporary file and unlinks it; a persistent ftr cache is a
  future optimization (section 6.2), not a sandbox contract today.
- `--share-net` remains opt-in for builds that need to sync the repo or
  download source. A fully offline build uses `--offline` and a rootfs with a
  synced index and all deps installed.
- `TAR_OPTIONS=--no-same-owner` is required because source tarballs often
  carry a maintainer uid that is not mapped inside the user namespace.
- `FORCE_UNSAFE_CONFIGURE=1` is required because bwrap presents uid 0 in an
  unprivileged user namespace. Autoconf packages such as coreutils refuse to
  configure as root otherwise; the build is not actually privileged, so the
  check is a false positive. Do not "fix" this by dropping the fake root.
- The sandbox never sees the host `/usr`, host compiler, host package
  manager, host home, or signing keys.

### 10.3 Local dependency installs

For a local `.feather` dependency:

1. Bind the artifact read-only into the sandbox.
2. Run `ftr install --root / --apps-prefix /apps --compat-prefix /compat
   --data-prefix /data <artifact>` with `FTR_DB_ROOT=/var/lib/feather`.
3. ftr runs hooks inside the sandbox; hooks see the target root and cannot
   touch the host.

The overlay upper is seeded with the rootfs's relative `bin`, `sbin`, `lib`,
and `lib64` links before installs, as today, so packages that write `/sbin`
or `/lib` land in the merged `/usr` tree.

### 10.4 Foreign-arch execution

- Prefer a native builder per architecture for release builds.
- For development, install `qemu-user-static` as a normal build dependency;
  the worker registers binfmt on the host. The sandbox does not register
  binfmt and does not modify host state.
- Cross builds use the package's libc-selected `musl-cross-<arch>` or a
  PeacockOS `cross-gcc-<triple>` toolchain. They do not use a host cross
  compiler.

### 10.5 Security checks

Add automated checks to the sandbox and worker:

- canary signing-key file in the worker home: a build must not be able to
  read it; the test fails if the file is opened;
- `find <rootfs> -perm -4000` and `getcap -r` must not show `ftr`;
- `ftr` binary is mode `0755`, not setuid;
- no host compiler path is visible: `command -v gcc` inside the sandbox
  resolves to the rootfs path, and `readlink /usr/bin/gcc` is not a host
  bind;
- no `pacman`, `apk`, or `apt` binary is present;
- rootfs manifest signature and tree digest are verified before use.

## 11. Worker and build farm

### 11.1 Lanes

The worker has two explicitly separated lanes:

| Lane | Input | Rootfs | Output |
| --- | --- | --- | --- |
| `base` | normal PeacockOS ports | verified `peacock-build` rootfs | normal `peacock` repo |
| `rootfs` | explicit package list (`peacock-build` artifact name, `peacock-live` set) | host ftr (no sandbox) | signed rootfs artifact |

Bootstrap publication is not a worker lane. It is the maintainer's host
runbook in section 6.1; the worker only ever handles published,
production-signed artifacts.

The former guest package lane was removed on 2026-12-02. Guest flavors are
installed from their own signed blueprints and are never built by pkg-worker.

### 11.2 Worker configuration

The deployed worker environment is:

```text
PKGD_ROOT=/home/tiel/sda1/peacock-build
PKGD_LIVE=/home/tiel/sda1/peacock-services/caddy/config/genmirror
PKGD_DB=/home/tiel/sda1/peacock-build/state/pkgd.sqlite
PEACOCK_PORTS_DIR=/home/tiel/sda1/peacock-build/repo/peacock-ports-feather
PKGD_FEATHER_ROOT=/home/tiel/sda1/peacock-build/feather
PKGD_FEATHER_WORK=/home/tiel/sda1/peacock-build/feather/peacock
PKGD_SANDBOX_CONFIG=/home/tiel/sda1/peacock-build/state/peacock-sandbox.json
PKGD_SANDBOX_ROOTFS_DIR=/home/tiel/sda1/peacock-build/peacock-var/rootfs-feather
```

There are no per-arch chroot, jail, or alternate-dependency variables. The
worker requires both installed feather rootfs artifacts at startup.

### 11.3 Rootfs selection

```python
def sandbox_rootfs_for(arch: str) -> Path:
    # <SANDBOX_ROOTFS_DIR>/<arch>/peacock-build/current is a symlink to a
    # verified versioned artifact. The worker verifies signature + digest
    # before use.
    return SANDBOX_ROOTFS_DIR / arch / "peacock-build" / "current"
```

- `base` lane: `arch` is the target arch. The package's `libc` selects the
  compiler installed as a build dependency, not a different rootfs.
- `rootfs` lane: explicit `--package`; the rootfs is assembled from published
  packages.
- A missing rootfs is a hard failure. There is no fallback to an Arch rootfs
  or to the host.
- The worker runs `peacock rootfs verify --dir <artifact> --full
  --require-signature --pubkey <rootfs.pub>` before every build batch.

### 11.4 Build command

The deployed `feather_build_argv` is:

```python
argv = [
    str(BIN / "peacock-feather"),
    "--config", str(SANDBOX_CONFIG),
    "build-packages",
    "--arch", arch,
    "--flavor", flavor,
    "-p", name,
    "--rebuild",
    "--sandbox",
    "--sandbox-rootfs", str(rootfs),
]
```

There is no alternate-repository argument, no build-flavor selection beyond
the single feather `arch` flavor, and no `feather-jail` fallback. Repository
and trust configuration come from the sandbox config and the rootfs.

### 11.5 Signing and publication

- The build sandbox writes `.feather` artifacts to the worker's package
  store. The worker validates the manifest, then hands the archive to the
  normal package signer. The genmirror key is used **outside** the sandbox;
  the signed archive is returned for publication.
- The worker regenerates `index.toml`, hands it to the normal package signer,
  then publishes payloads before the signed index (section 7.2).
- Rootfs jobs are normalized, signed on the rootfs signer host, and returned
  to the worker for publication. The worker publishes the rootfs tarball and
  manifest; `current` is updated last.
- The worker records for each build: package, version, libc, arch, rootfs
  digest, repo index digest, and artifact sha256.

### 11.6 Build farm hosts

A base build host needs only infrastructure:

- Linux with user namespaces and overlayfs;
- `bwrap` 0.13.1+;
- the `peacock` CLI binary for the host architecture;
- a verified `peacock-build` rootfs for the target architecture;
- network access to the normal repo and source mirrors;
- the public package/rootfs keys;
- `qemu-user-static` + binfmt only for foreign-arch development builds;
- the signing key only on the package signer/publishing host, never on a
  general build host.

It does **not** need Arch, ALARM, Debian, Alpine, pacman, apk, apt, a host
C compiler, or a host `/usr/include`. Release builds prefer native runners
per architecture. QEMU is a development fallback, not the release path.

### 11.7 Rootfs refresh

- Rebuild the build rootfs when `glibc`, `gcc`, `binutils`, `ftr`, or a core
  build tool in the set changes. Updating an optional package such as
  `musl-cross-*` updates the package, not the rootfs.
- The rootfs version is a date plus a content digest; `current` points to the
  newest verified artifact.
- Old rootfs artifacts are retained for audit and for reproducing a build.
  They are not a snapshot of the repository; packages in them are normal
  rolling versions.
- A failed rootfs verification stops the lane; the worker does not fall back
  to an older unverified artifact silently.

## 12. Runtime base and image assembly

### 12.1 ftr-only base assembly

`assemblePeacockBase` must stop building `peacock-init`/`busybox` ad hoc and
stop calling pacman. It becomes:

1. Resolve the normal repo (or a local development repo) and public key.
2. Install `peacock-base` (which depends on `peacock-runtime`) into the image
   root with ftr, using the same `--root` + `FTR_DB_ROOT` installer as the
   rootfs provider:
   ```sh
   ftr install --root <image-root> --arch <arch> peacock-base
   ```
3. Install the device metapackage (`device-<name>`) and the kernel/firmware/
   bootloader dependencies it declares.
4. Install the guest flavor only through its signed blueprint. The base
   image does not contain `/flavors/<flavor>` unless the image explicitly
   preinstalls one.
5. Write `/etc/peacock/active-flavor` and the base-owned `/apps`, `/compat`,
   `/data` trees from a package hook in `peacock-base` or `peacock-init`, not
   from an inline shell in the image assembler.

`InstallPackagesToRootfs` keeps its name only if it becomes a thin ftr
wrapper; otherwise rename it `InstallFeatherPackagesToRootfs`. It must not
accept a distro package name, a pacman cache, or a `pacman.conf`.

### 12.2 Device layer

- Device ports are normal PeacockOS source ports. A device port depends on
  its kernel, firmware, and bootloader ports.
- Kernel ports build from kernel source with the native toolchain or a
  PeacockOS cross toolchain. They do not use a distro `base-devel`,
  `aarch64-linux-gnu-gcc`, or any Arch package name.
- `device-pc-x86_64` depends on `linux-pc-x86_64`, `firmware-linux`, and
  `grub` (section 13). The kernel lands in `/boot` as `/boot/vmlinuz-*`;
  GRUB is in the target.
- Phone device ports keep their existing kernel/firmware split. Replace
  prebuilt Linaro toolchain dependencies with PeacockOS `cross-gcc-*` or
  `musl-cross-*` as appropriate.
- The kernel is always base/device-owned, never flavor-owned. The legacy
  `qemu-x86_64` kernel-in-flavor path is retired after the live ISO works.

### 12.3 Image assembly boundary

The image assembler may use privileged operations for disk images, loop
devices, and bootloader installation. It must not:

- call `pacman`, `apk`, or `apt`;
- use the build rootfs as a compiler environment;
- install build dependencies into the runtime image;
- run package build scripts.

It consumes signed `.feather` artifacts and a verified runtime base package set.
For an unprivileged staging step, it reuses the same ftr `--root` installer
as the rootfs provider. For the final disk write, it may use `sudo`/`mount`
because it is the image assembler, not the build core.

## 13. Desktop live ISO

The live ISO is the first desktop deliverable. It must be a PeacockOS live
rootfs, not a distro flavor rootfs. This supersedes the
`bootstrap-flavor` part of `LIVE-ISO-AND-INSTALLER-PLAN.md` Phase 2; the
installer backend, kernel/device layer, ISO assembly, and installer UI work
in that plan still apply.

### 13.1 Live package set

Add `base/peacock-live/package.toml`:

```toml
[package]
name = "peacock-live"
version = "0.1.0"
description = "PeacockOS x86_64 live desktop package set (X11/XFCE + installer)."
depends = [
  "peacock-runtime", "peacock-base",
  "xorg-server", "xfce4", "gtk3", "webkit2gtk",
  "peacock-installer", "peacock-live-session",
  "parted", "e2fsprogs", "dosfstools", "rsync",
  "grub", "firmware-linux",
]

[install]
layout = "meta"

[build]
type = "raw"
```

The exact desktop package list is allowed to grow; the rule is that every
entry is a PeacockOS source port in the normal repo, not a distro binary.
`peacock-live` is built for `x86_64` first. ARM live images are out of scope
until the desktop closure is stable.

### 13.2 Live boot

- `peacock-mkinitfs` (C) learns `boot=live`: locate the ISO9660 medium,
  mount the squashfs, set up a writable overlay, and switch_root into the
  live root.
- The live root is read-only; `/run/live` is the ISO mount point expected by
  the installer. The overlay provides `/etc`, `/var`, `/home`, and `/tmp`
  writes.
- `peacock-init` gains a `--live` mode (or a small `peacock-live-init`
  wrapper): it mounts pseudo-filesystems, skips `/flavors` entry, and execs
  `peacock-live-session`. The session starts X11 and autostarts the installer
  as root.
- The live root does not run `peacock-oobe`'s first-boot path. OOBE runs on
  the installed target after the first reboot.

### 13.3 Installer

- `peacock-installer` declares the x86_64 Go toolchain as a build dependency
  and is built from source. Add a Makefile/`wails build` target; no prebuilt
  binary.
- The installer's backend uses ftr to install `peacock-base` and the device
  package into the target, then runs the selected flavor's signed blueprint.
  It does not copy the live rootfs and does not use pacman.
- The flavor step fetches the signed blueprint index; the flavor supplies
  userland only. The kernel comes from the device package.
- The installer writes `active-flavor` and `blueprints-base`, then installs
  GRUB from the target package. The live plan's Phase 4 remains the
  reference for the flow.

### 13.4 ISO assembly

`peacock build-iso` remains an image-assembler command:

1. Build/fetch the verified `peacock-live` rootfs for `x86_64`.
2. `mksquashfs` the live root to `/live/filesystem.squashfs`.
3. Build the live initramfs with `peacock-mkinitfs` (`boot=live`).
4. Use `xorriso` for a hybrid BIOS+UEFI image:
   - BIOS: GRUB `i386-pc` core + `isohdpfx`;
   - UEFI: FAT ESP image with `/EFI/BOOT/BOOTX64.EFI`;
   - kernel cmdline includes `boot=live`.
5. Verify with `xorriso -indev ... -report_el_torito` that both boot records
   exist, then boot under SeaBIOS and OVMF.

The ISO build host may use `xorriso`, `mtools`, `squashfs-tools`, and GRUB
from the image-build environment. Those are image tools, not build
dependencies of PeacockOS packages.

### 13.5 Desktop closure

The live package set is gated on source ports for Xorg, XFCE, GTK3, WebKitGTK,
and their dependencies. This is the largest schedule risk in the plan. It is
tracked as its own workstream:

- add the X11/desktop ports to `peacock-ports/base/` as ordinary glibc
  packages (no profile tag);
- build them in the normal build rootfs, not a guest flavor;
- keep the installer's runtime dependencies explicit in `peacock-live`;
- do not substitute Arch/Debian binary packages to shorten the schedule.

If the desktop closure is not ready, the native build milestone still
completes for the base/build rootfs; the live ISO waits.

## 14. File-level work

### 14.1 `Peacock` (Go)

| File | Change |
| --- | --- |
| `internal/rootfs/rootfs.go` | add `package_set`, `package_db`, `repo`, `provenance`; add `VerifyForBuild`; replace `Prepare` with `Build`; deterministic digest excludes feather cache/logs |
| `cmd/peacock/rootfs.go` | add `rootfs build`, `pack`, `fetch`; remove `prepare --from`; add `--package`, `--repo`, `--pubkey`, `--offline`; keep signing separate |
| `internal/rootfs/rootfs_test.go` | manifest compatibility, signature, digest, rejection of pacman/flavors, required-package gating |
| `internal/builder/buildenv.go` | `BuildOptions.HostBuild`/`SeedRoot` for bootstrap publication only; remove `chrootBuildEnv` from base path; libc-derived `CC`/`CXX`/`CROSS_COMPILE` |
| `internal/builder/sandbox_build.go` | ftr-only dependency install; remove pacman DB filtering and alternate dependency staging; add repo/offline options |
| `internal/builder/chroot_deps.go` | delete; no pacman dependency installation |
| `internal/builder/flavor_aliases.go` | delete; no build-flavor alias tables |
| `internal/builder/image_chroot.go` | replace pacman rootfs install with ftr install; remove pacman cache/config; keep disk/image operations |
| `internal/builder/package.go` | deterministic `.feather` assembly and provenance |
| `internal/builder/sandbox_build_test.go` | tests for ftr deps, missing dep failure, no pacman, local artifact install |
| `internal/sandbox/sandbox.go` | feather config/DB env; remove pacman cache/config; rootfs requirements; security checks |
| `internal/feather/feather.go` | add root/DB install helper; no host fallback in base path |
| new `internal/featherroot/install.go` | shared ftr `--root` installer for rootfs provider and image assembler; no bwrap, no special prefix |
| `internal/manifest/manifest.go` | add `Package.Libc` (default `glibc`); deprecate/remove `Package.Flavor` for build; keep runtime metadata |
| `internal/toolchain/toolchain.go` | resolve capabilities by libc, not distro flavor |
| `internal/pipeline/rootfs.go` | `assemblePeacockBase` installs `peacock-base` via ftr; no ad hoc `peacock-init`/busybox build; no pacman |
| `internal/pipeline/packages.go` | libc-aware package builds; local repo support |
| `internal/pipeline/helpers.go` | remove flavor alias lookup; arch/rootfs resolution |
| `internal/pipeline/initramfs.go` | musl static tools; `peacock-mkinitfs` C build |
| `internal/pipeline/flavor.go` | keep guest flavor payloads; remove build-environment use |
| `cmd/peacock/build_packages.go` | add `--repo`, `--repo-pubkey`, `--offline`; add operator-only `--host-build`/`--seed-root`; remove alternate-repository flags; default to sandbox |
| `internal/installer/*` | install target via ftr + blueprint; no pacman/copy-live for bootstrap path |
| `cmd/peacock-installer/*` | build target for the x86_64 live package set; no prebuilt binary |

### 14.2 `peacock-ports`

| Path | Change |
| --- | --- |
| `base/linux-headers-6.16.3`, `base/linux-headers-7.2.rc2` | versioned UAPI header ports from the mainline kernel trees |
| `base/linux-headers` | exact-name metapackage pinning the native toolchain to `linux-headers-6.16.3`; `gcc` depends on it |
| `base/binutils`, `base/glibc`, `base/gcc` | new native toolchain ports |
| `base/gmp`, `base/mpfr`, `base/mpc`, `base/isl`, `base/zstd` | new GCC prerequisites |
| `base/cross-gcc-aarch64`, `base/cross-gcc-armv7`, `base/cross-gcc-x86_64` | freestanding kernel/foreign-arch cross compilers |
| `base/make`, `base/bash`, `base/coreutils`, `base/sed`, `base/grep`, `base/gawk`, `base/findutils`, `base/diffutils`, `base/patch`, `base/tar`, `base/gzip`, `base/xz`, `base/m4`, `base/bison`, `base/flex`, `base/gettext`, `base/perl`, `base/python`, `base/meson`, `base/ninja`, `base/pkgconf`, `base/autoconf`, `base/automake`, `base/libtool`, `base/texinfo` | add or complete glibc build-environment ports; every port declares the tools it invokes in `build_deps` |
| `base/tar`, `base/sed` | build with `--without-selinux`; PeacockOS ships no libselinux, so a host-linked binary cannot run in the minimal rootfs |
| `base/musl`, `base/musl-cross-aarch64`, `base/musl-cross-armv7`, `base/musl-cross-x86_64` | new musl cross-toolchain ports |
| `base/peacock-runtime`, `base/peacock-live` | new package-set metapackages |
| `base/peacock-build` | deleted; the shared rootfs uses an explicit package list |
| `base/peacock-base` | depend on `peacock-runtime`; remove `peacock-netdbg` from production |
| `base/peacock-init`, `base/peacock-init-wrapper`, `base/peacock-mkinitfs` | rewrite in C; build with musl-cross; add live mode to init |
| `base/feather`, `base/busybox`, `base/dropbear`, `base/e2fsprogs-prp`, `base/libnl`, `base/mkbootimg`, `base/util-linux-prp`, `base/wpa_supplicant`, `base/peacock-oobe` | replace `zig cc`/`go` with `musl-cross` or native `$CC`; no `zig` |
| `base/toolchain-arm-eabi`, `base/toolchain-arm-linux-gnueabihf` | delete after `cross-gcc-*`/`musl-cross-*` replacement |
| `base/peacock-live`, `base/peacock-live-session` | new live desktop package set |
| `base/xorg-server`, `base/xfce4`, `base/gtk3`, `base/webkit2gtk`, desktop deps | new glibc source ports; largest workstream |
| `device/pc-x86_64`, `device/linux-pc-x86_64`, `device/grub`, `device/firmware-linux` | new PC device layer |
| `device/*` kernel ports | replace Arch cross package names with PeacockOS toolchain packages |
| `toolchains.toml` | libc-keyed capability tables; no Arch/Debian/Alpine names |
| `flavors/*/aliases.toml` | delete build alias tables; keep guest dependency metadata only |
| `tools/pkgd/worker.py` | single feather sandbox path for both arches; normal repo; rootfs verify |
| `tools/phase1-verify.py` | validate `libc`, no binary base ports, no distro package-manager paths |
| `SCHEMA.md` | document `libc`, build deps as Peacock names, no binary repacks, rootfs provenance |
| `README.md` | describe the binary package model, one repo, libc variants, guest separation |
| `tools/bootstrap-toolchain.sh` | checked-in host bootstrap runbook (section 6.1); not shipped in packages |

### 14.3 `feather`

| File | Change |
| --- | --- |
| `src/cmd_list.c` | optional `ftr list --format json` for rootfs provider package recording |
| `src/cmd_install.c` | no change to `--root` semantics; document that hooks run with the target root in the caller's namespace |
| `src/repo.c` | no change to normal repo; ensure `file://` and HTTPS paths work for the provider |
| `doc/repo-format.md` | document the normal repo only |
| tests | add a test for install into an empty `--root` with `FTR_DB_ROOT`, and a no-setuid check |

`ftr` does not need a new privilege path, daemon, setuid bit, or file
capability. The provider runs it with `--root`; the sandbox runs it inside
bwrap. Neither path needs a special tools prefix.

### 14.4 Documentation

- `Peacock/docs/design/build-components.md` — rewrite the build rootfs and
  sandbox sections for the PeacockOS rootfs and ftr-only deps.
- `Peacock/docs/design/toolchain-capabilities.md` — replace distro flavor
  tables with libc variants.
- `Peacock/docs/design/feather-packaging.md` — document the single normal
  repository and rootfs model.
- `Peacock/docs/LIVE-ISO-AND-INSTALLER-PLAN.md` — replace
  `bootstrap-flavor` with the `peacock-live` package set; keep
  installer/kernel/ISO work.
- `peacock-ports/docs/adding-a-device.md` — no Arch build chroot; libc and
  cross toolchain.
- `STALE-READMES.md` — update or remove stale build-environment references.

## 15. Phases and exit criteria

### Phase 0 — review and baseline

Work:

- Review this plan; resolve open questions in section 18.
- Inventory obsolete build-environment work.
- Record the current package/build matrix and worker configuration.
- Do not delete user artifacts or commit without approval.

Exit criteria:

- Plan approved.
- No code changes beyond this document.

### Phase 1 — schema, libc, repo contract

Work:

- Add `[package].libc` to the manifest and parser.
- Rewrite `toolchains.toml` for libc variants.
- Add `peacock-runtime` and `peacock-live` package sets. The build rootfs
  uses an explicit package list, not a `peacock-build` metapackage.
- Update `SCHEMA.md` and lint (`tools/phase1-verify.py`).
- Remove `flavors/*/aliases.toml` from the build path (keep guest files).
- Add `rootfs.toml` fields and `VerifyForBuild` tests.

Exit criteria:

- All existing base ports parse with an explicit or default `glibc` libc.
- No build path reads `flavors/*/aliases.toml` or a distro package database.
- `go test ./internal/manifest/... ./internal/toolchain/...` passes.
- `python3 peacock-ports/tools/phase1-verify.py` passes.

### Phase 2 — bootstrap toolchain publication and rootfs provider

Work:

- Add `linux-headers-<version>` plus the exact-name `linux-headers` pin,
  `binutils`, `glibc`, GCC prerequisites, `gcc`, `make`, `bash`, and the core
  build tools.
- Add `cross-gcc-{aarch64,armv7,x86_64}`, `musl`, the host-architecture
  `musl-cross`, and static `feather` ports; remove `zig`/Go base dependencies
  from the bootstrap closure.
- Implement `peacock rootfs build` as a generic ftr package-set installer.
- Add the operator-only `--host-build`/`--seed-root` build path used by the
  bootstrap script.
- Add `peacock-ports/tools/bootstrap-toolchain.sh` and run it once on the
  maintainer's native host to build and publish the initial packages. A
  native aarch64 host repeats the runbook for aarch64; the CLI is unchanged.
- Build a host `ftr` from the `feather` port for provisioning; do not create a
  separate tools root or install prefix.

Exit criteria:

- The bootstrap script builds the initial x86_64 package closure, publishes
  it through the normal signer, and leaves no bootstrap-only package set,
  channel, or metadata.
- `peacock rootfs build --name peacock-build --package feather ... --package
  glibc` assembles the minimal shared rootfs from the normal repository; it
  is signed, published, and verified with `--require-package feather`.
- Inside the shared rootfs, `glibc`, `bash`, `ftr`, `tar`, and `curl` resolve
  to published packages; `gcc`, `ld`, and `make` do not. It does not contain
  qemu or the remaining static tools by default.
- A trivial C package that declares `build_deps = ["gcc", "make"]` builds
  with `--sandbox --sandbox-rootfs <shared>`; ftr installs both into the
  overlay before compilation.
- `peacock rootfs verify --full --require-signature` passes with the
  production rootfs key.

Status: this phase is met on x86_64 (sections 21 and 21.1) and aarch64
(section 21.2). The aarch64 closure is cross-built on the x86_64 host with
`cross-gcc-aarch64` and `musl-cross-aarch64`; the same rootfs CLI, signing,
verification, and worker publication paths are used. No native aarch64
bootstrap host is required.

### Phase 3 — normal package builds and the shared rootfs

Work:

- Use the shared `peacock-build` rootfs for all package builds.
- Add and build the full `musl-cross-*` set, `qemu-user-static`, all static
  tools, and the runtime and metapackage closure as normal packages.
- Publish each package independently through the normal worker/signing path.
- Point the normal lane at the shared production-signed rootfs.
- Refresh the rootfs when the toolchain changes; do not mass-rebuild the
  world.

Exit criteria:

- Normal builds use no host compiler, no host `/usr/include`, no pacman/
  apk/apt.
- `gcc`, `glibc`, `binutils`, `bash`, `util-linux`, `feather`,
  `peacock-init`, and `peacock-oobe` are published packages built in the
  shared rootfs.
- `musl-cross-*` and qemu are normal packages installable with ftr, not
  separate rootfs stages.
- The `peacock-build` rootfs manifest records the explicit package names in
  `package_set` and the installed package versions; it has no stage/profile
  field and no metapackage entry.
- Users and buildbots can install `gcc`, `glibc`, and the other toolchain
  packages from the normal repo without compiling them.

### Phase 4 — build core, sandbox, worker

Work:

- Switch `build-packages` to libc selection and ftr-only deps.
- Remove chroot and pacman code from the base path.
- Update the worker lanes, rootfs selection, and publication.
- Add security checks (no keys, no setuid ftr, no host compiler).

Exit criteria:

- `peacock build-packages --sandbox --sandbox-rootfs <shared>` works on a
  clean worker with no Arch/ALARM rootfs.
- A build dependency that is not installed is fetched from the normal repo;
  a missing one fails loudly.
- A local `build_dep_package` is built and installed into the consumer
  overlay via ftr.
- Worker logs show no distro package manager, no alternate repository URL,
  and no chroot variables.
- Signing-key canary test passes; `ftr` is not setuid and has no caps.

### Phase 5 — runtime base and device layer

Work:

- Make `assemblePeacockBase` ftr-only.
- Add `peacock-runtime`/`peacock-base` hooks for base layout.
- Add PC device/kernel/firmware/GRUB ports.
- Replace Arch cross dependencies in device kernel ports.
- Retire the legacy qemu-x86_64 kernel-in-flavor path.

Exit criteria:

- A runtime base image assembles from `peacock-base` + `device-*` with ftr
  only.
- The image contains no pacman, no build tools, and no `/flavors` unless a
  flavor was explicitly installed.
- A phone device image still boots (PRP path unchanged).
- A PC image has a kernel, modules, initramfs, and GRUB from PeacockOS
  packages.

### Phase 6 — desktop live ISO

Work:

- Add the `peacock-live` package set and desktop source ports.
- Add `boot=live` to `peacock-mkinitfs` and live mode to `peacock-init`.
- Build `peacock-installer` with the x86_64 Go port.
- Add `peacock build-iso` with hybrid BIOS/UEFI.
- Wire the installer to ftr + blueprint.

Exit criteria:

- `peacock build-iso` produces an ISO with both BIOS and UEFI boot records.
- The ISO boots to XFCE under SeaBIOS and OVMF.
- The installer sees disks, excludes the live medium, installs
  `peacock-base` + device + a flavor via ftr, and reboots into OOBE.
- The installed system has no live-root copy and no distro package manager
  involvement in the base.

### Phase 7 — cleanup, hardening, rolling rebuild

Work:

- Refresh the production `peacock-build` rootfs from the current shared
  rootfs after a toolchain change, and switch `current` after verification.
- Delete legacy Arch rootfs code and the native producer lane.
- Remove prebuilt toolchain ports, zig/go base deps, and dead flags.
- Add CI checks for no pacman/apk/apt, no distro chroot, no setuid ftr, no
  signing keys in sandbox.
- Update worker deployment and mirror layout.
- Keep the bootstrap runbook current and test it from a clean host.

Exit criteria:

- The shared rootfs can be refreshed from the normal repo, with no host
  compiler and no separate bootstrap stage.
- `rg -n "pacman|apk|apt|zig|ARCH_CHROOT|FEATHER_JAIL"` in the base build
  path returns only historical docs marked deprecated.
- A clean build farm can build and publish a base package using only the
  normal repo + verified PeacockOS rootfs.
- Users and buildbots install toolchain binaries with ftr; they do not run a
  bootstrap or rebuild `gcc`/`glibc`.
- The live ISO install path is verified end to end.

## 16. Validation matrix

| Area | Test | Expected |
| --- | --- | --- |
| Rootfs provenance | `peacock rootfs show` / `verify --full --require-signature --pubkey <rootfs.pub>` | package set, installed versions, digest and signature OK |
| No distro rootfs | `find <rootfs> -name pacman.conf -o -name pacman -o -name apk -o -name apt` | no output |
| Native DB | `FTR_DB_ROOT=<tree>/var/lib/feather ftr list` | `feather`, POSIX basics, and `glibc` |
| No host compiler | `command -v gcc` in sandbox; `readlink -f` | rootfs path, not host |
| Dependency fetch | build a port with a missing normal dep | ftr fetches from `peacock/<arch>`, build succeeds |
| Missing dep | request a nonexistent dep | hard failure naming package/repo; no pacman fallback |
| Local dep | `build_dep_packages` port | dependency `.feather` built first and installed via ftr |
| Signing isolation | canary private key in worker home | build cannot read it; signature happens after sandbox |
| ftr privilege | `find <rootfs> -perm -4000`; `getcap -r` | no ftr setuid/caps |
| Bootstrap publication | run `tools/bootstrap-toolchain.sh`, publish through the signer | normal packages in the normal repo; no bootstrap set, channel, or stage metadata |
| Shared rootfs | `rootfs build --name peacock-build --package feather ... --package glibc` from the normal repo | signed minimal `peacock-build` rootfs; `current` points to it |
| Binary install | `ftr install gcc` in a sandbox over the minimal rootfs | binary install succeeds; no compiler or bootstrap run |
| Toolchain refresh | build a new `gcc` in the shared rootfs, publish, rebuild the rootfs | new verified rootfs; no mass rebuild and no separate stage |
| Libc axis | build one glibc port and one musl static port | native `gcc` and `musl-cross-*` selected respectively |
| Static tools | `file` on ftr/busybox/init | static ELF, correct arch |
| Cross kernel | build a device kernel port | uses PeacockOS cross toolchain, not Arch package |
| Runtime base | assemble image | ftr-only, no pacman/build tools |
| Live ISO | `xorriso -report_el_torito` | BIOS + UEFI records |
| Live boot | QEMU SeaBIOS + OVMF | XFCE desktop, installer autostart |
| Install | install to blank disk | base + device + flavor via ftr; reboot into OOBE |
| Rolling refresh | bump a build dep; rebuild rootfs | new version picked up; no distro snapshot pin |
| Repo trust | tamper index/archive | ftr rejects; build fails |

## 17. Risks and mitigations

| Risk | Impact | Mitigation |
| --- | --- | --- |
| GCC/glibc bootstrap closure is large | Bootstrap publication takes long; subtle ABI bugs | Follow the bootstrap order; compare the published toolchain with a normal refresh; keep the checked-in runbook able to recreate the initial packages |
| Desktop stack porting (Xorg/XFCE/WebKitGTK) | Live ISO slips | Separate workstream; base native-build milestone does not depend on it |
| Go bootstrap for installer | Live ISO blocked | x86_64-only Go chain; rewrite installer if bootstrap becomes unmaintainable |
| Rebuild mismatch | Rolling rebuild differs unexpectedly | `SOURCE_DATE_EPOCH`, sorted tar, prefix maps, fixed owners/mtimes; compare payloads when changing the toolchain |
| Rootfs provider hook escape | Host compromise | `$FEATHER_PREFIX` contract, canary test, signed packages, trusted provisioning host |
| Rolling repo breakage | Rootfs rebuild fails | Verify rootfs before promoting; retain previous verified rootfs; no silent fallback |
| Repo/key compromise | Supply-chain compromise | Offline signing, payload-before-index, public-key pinning, canary tests |
| QEMU/binfmt drift | Foreign-arch builds fail | Native runners for release; worker probes binfmt; qemu is a normal build dependency |
| Rootfs size/time | Build farm cost | Cache package store; prune old rootfs; one rootfs covers both libcs |
| Guest flavor leakage | Build environment contaminated | Rootfs verifier rejects `/flavors`; worker lanes separate |
| `ftr` privilege creep | Security regression | No setuid/caps test in CI; rootfs/sandbox wrappers only |
| Host compiler leakage | False native build | Negative tests; production-signed rootfs only; no host `/usr` binds |

## 18. Open questions

1. **glibc vs musl native.** This plan chooses glibc for source
   compatibility. If the desktop closure proves too costly on glibc, revisit
   musl-native before Phase 3, not after.
2. **Go installer.** Keep the Go/Wails installer (x86_64-only Go bootstrap)
   or rewrite it in C/GTK? The plan assumes Go; the bootstrap chain is the
   fallback decision point.
3. **Rootfs publication format.** Directory + tarball is proposed. If the
   build farm uses a shared filesystem, the tarball can be optional.
4. **Live init.** Extend `peacock-init` with `--live` or add a separate
   `peacock-live-init`? The plan prefers a mode in `peacock-init` to keep one
   PID 1, but a separate wrapper is acceptable if the live flow is simpler.
5. **`peacock-ports` layout.** Keep toolchain ports flat under `base/` or
   introduce `base/toolchain/` with parser support? The plan assumes flat to
   avoid parser churn.
6. **PC firmware.** `firmware-linux` is large; decide whether the live ISO
   and installed PC image carry the full firmware set or a curated subset.

## 19. Legacy lane removal (2026-12-02)

The Arch/ALARM chroot and the native Arch/Alpine producer lane were removed.
The worker now has one build path: `bin/peacock-feather` in the bwrap sandbox
over a normalized feather rootfs. The earlier separate dependency channel and
its recipe tree were already removed on 2026-12-01.

Removed on 2026-12-02:

- `bin/feather-jail` and `bin/peacock` (worker build binaries);
- `keys/arch` and `keys/alpine`;
- `chroots/` and `peacock-var/build-chroot/` (Arch/ALARM build chroots);
- `peacock-var/rootfs/` (the old ALARM rootfs artifacts);
- `peacock-var/distro-cache/`;
- `repo/peacock-ports-feather/native/`, `tools/build-native-*.sh`,
  `tools/install-native-packages.sh`, `tools/native_packages.py`,
  `tools/native_deps.py`, and the native tests;
- `flavors/*/native-packages.toml`, `blueprints/alpine/native-packages.sh`,
  and the `[native]` tables/stages in the Alpine blueprints;
- the live `genmirror/native` tree and the ports-repo
  `tools/pkgd/feather-jail`;
- stale `service/worker.py.bak-*` and `bin/*.bak-*` copies.

`pkgd` accepts only feather paths; the queue schema only accepts
`kind='feather'`. At the time it also accepted the `peacock`, `stable`, and
`testing` channels; only `edge` remains today (see the note at the top).

Rollback archives:

- `state/legacy-arch-alarm-backup-20261202.tar.zst` — SHA-256
  `7cc7072c80a79493c58fb0a44134ce43e984c8274ecaa17a2b1b9ed4d48be080`;
- `state/legacy-native-backup-20261202.tar.zst` — SHA-256
  `5303b88eeed738ab74139011387989745aff0560190c3d173040257226e06c82`;
- `state/legacy-worker-binaries-backup-20261202.tar.zst` — SHA-256
  `440cbb8fc0d38a2ae25ac6c39013eda038f899e7e59d6c1de660ee1ff2718bae`
  (pre-edit `worker.py` copies and the old worker binaries).

The large chroot/rootfs trees are not in the archives; they were rebuilt
artifacts, not unique data. The archives retain the small binaries, keys,
specs, and pre-edit docs needed to reconstruct the old lane.

## 20. Migration and rollback

- **Add before remove.** Land the libc/rootfs/build-core changes behind the
  new flags, publish the bootstrap packages and shared rootfs, then switch the
  worker default. Keep the old path available only long enough to compare
  outputs.
- **No silent fallback.** Once the normal lane is switched, a missing
  PeacockOS rootfs or package is a hard error. Falling back to Arch/ALARM
  would hide a regression.
- **Rollback.** Before deletion, revert the worker config to the previous
  release and the previous rootfs artifact. After deletion, roll back by
  deploying the prior release; do not reintroduce a distro chroot or native
  producer lane.
- **Artifacts.** Keep the last known-good shared rootfs and its package set.
  They are the recovery point for a broken rolling update.
- **No commits.** All work remains uncommitted until the user asks for a
  commit; the plan itself is the first reviewable change.

## 21. Phase 2 toolchain verification record

> **Superseded rootfs model.** The 45-package rootfs described below was
> assembled from the now-deleted `peacock-build` metapackage. It remains the
> record of the toolchain publication, but it is not the current build
> rootfs, and its `package_set = ["peacock-build"]` is rejected by the new
> `VerifyForBuild` check. The current model uses a minimal 15-package rootfs
> and installs declared `build_deps` per build; see section 21.1.

The Phase 2 toolchain ports were first verified by real recipe builds on an
x86_64 host (GCC 16.1.1 as the bootstrap compiler) with a local phase-driver
harness that mirrors `lib/build/default.sh`: prepare, build, check, package,
strip. The bootstrap publication was then run end-to-end on the same native
host with `peacock-ports/tools/bootstrap-toolchain.sh`, signing each package
with the normal genmirror key, and publishing the signed packages to
`https://genmirror.peacockos.org/peacock/x86_64`. The shared
`peacock-build` rootfs was assembled from that public repository, signed,
published, and verified.

| Package | Version | Verified result |
| --- | --- | --- |
| `linux-headers-6.16.3` | 6.16.3 | `make headers_install` output; contains `linux/scc.h` |
| `linux-headers-7.2.rc2` | 7.2.rc2 | UAPI headers; does not contain `linux/scc.h` |
| `binutils` | 2.44 | native `as`, `ld`, `ar`, `ranlib`, and the rest of the binutils set |
| `gmp`, `mpfr`, `mpc`, `isl`, `zstd` | 6.3.0, 4.2.2, 1.3.1, 0.27, 1.5.7 | native GCC prerequisites |
| `glibc` | 2.42 | libc, dynamic loader, headers, full locale archive |
| `musl` | 1.2.5 | `/usr/lib/musl` headers/libraries and generated GCC specs |
| `gcc` | 15.2.0 | C and C++ hello programs; `libgcc` and `/usr/lib64/libstdc++` |
| `musl-cross-x86_64` | 15.2.0 | static C/C++ hello programs; dynamic loader smoke test |
| `cross-gcc-x86_64` | 15.2.0 | freestanding object and static link; triple-prefixed tools and tooldir |
| `cross-gcc-aarch64` | 15.2.0 | AArch64 freestanding object and static link |
| `cross-gcc-armv7` | 15.2.0 | ARMv7-A hard-float object (`Tag_ABI_VFP_args: VFP registers`) and static link |
| `musl-cross-aarch64` | 15.2.0 | static C/C++ hello programs under `qemu-aarch64-static`; dynamic loader smoke test |
| `musl-cross-armv7` | 15.2.0 | static C/C++ hello programs under `qemu-arm-static`; dynamic loader smoke test |

Signed publication and shared rootfs:

- The bootstrap host published 46 distinct packages (48 artifacts) to the
  normal per-arch repository at
  `https://genmirror.peacockos.org/peacock/x86_64/`: the 45-package
  toolchain/build closure plus the `peacock-build` metapackage. The extra
  artifacts are the superseded `feather-0.2.2-1` and `feather-0.2.2-2`
  beside the fixed `feather-0.2.2-3`. Every artifact and the repository index
  were signed with the normal package key; the published index and a
  downloaded package were re-verified against `AB68740F45487FFA`.
- `peacock rootfs build --package peacock-build` assembled a 45-package
  rootfs from that public repository with a native feather DB, including both
  the `linux-headers` alias and the pinned `linux-headers-6.16.3` entry. The
  closure excludes `musl-cross-x86_64`, qemu, and the other optional static
  tools; they remain normal packages a build can request.
- The rootfs manifest was signed with a separate Ed25519 rootfs key (not the
  package key). `peacock rootfs verify --full --require-signature
  --require-package peacock-build --build` passed, including the full tree
  digest and the no-distro-state checks.
- The signed rootfs is published at
  `https://genmirror.peacockos.org/peacock/rootfs/x86_64/peacock-build/20261130-3/`
  as `rootfs.tar.zst` (SHA-256
  `c1aea480e9c8808d6c8e04e9174f401ff24f2f100865e31a42e27ae1271cdec9`),
  beside `rootfs.toml`, `rootfs.toml.sig`, and `rootfs.pub`; `current` points
  at `20261130-3`. The two intermediate artifacts were removed after the
  corrected rootfs verified, so only this version is served. The manifest
  records tree digest
  `1cd2d70810f1681f2b298cfaa1b92254ba8ee8f48c2193017d96c4200b27e0c0` and the
  public package repository.
- The rootfs DB is portable. ftr records installed paths relative to the
  tree root and `ftr remove --root` targets a staged tree; a rootfs installed
  into a build directory no longer stores that directory in its feather DB.
  The tree digest also excludes directory `st_size`, so a tree extracted from
  the published tarball verifies on another filesystem. Both regressions have
  tests (`phase12_root_relative_db.sh` and `TestTreeDigestIgnoresDirectorySize`).
- The published tarball was downloaded over HTTPS, its SHA-256 matched, and
  the extracted tree passed the same full verification with digest
  `1cd2d70810f1681f2b298cfaa1b92254ba8ee8f48c2193017d96c4200b27e0c0`.
  A read-only bwrap sandbox over that extracted tree (tmpfs `/tmp`) ran
  `gcc` 15.2.0, `ld` 2.44, and `ftr`, compiled a C hello program with
  `-O2 -Wall`, and executed it. No host compiler or host `/usr/include`
  participated.
- The completeness proof on x86_64 is the signed package repository plus the
  signed rootfs manifest and digest; the seed/sysroot used during the
  bootstrap is disposable and is not a package set or channel.

Notes:

- All builds ran on x86_64. The host-architecture musl package installs the
  unqualified `musl-gcc`/`musl-g++` wrappers; cross-target musl packages
  intentionally install only the triple-prefixed tools.
- The `linux-headers` alias pins 6.16.3. The `7.2.rc2` tree does not ship
  `linux/scc.h`, which GCC 15.2's libsanitizer includes, so the alias must
  name a header package compatible with the rootfs compiler. Kernel ports
  still expose their own `linux-headers` provides independently.
- Recipe fixes made during verification: pin the host/build C++ dialect to
  `-std=gnu++17` and relax libcody's C++11 probe; pass an explicit
  `--program-prefix` when the target triple equals the host; make the nested
  musl sysroot loader link relative; disable
  `libsanitizer`/`libvtv`/`libitm`/`libquadmath`/`libgomp` in the musl final
  GCC. Bootstrap-only fixes: Perl is relocatable (`userelocatableinc`) and
  installs its runtime payload without man pages; ncurses forces the
  `<stdbool.h>` path so its C++ binding works under C23 defaults; readline
  links the shared termcap library; Meson pins its `purelib` base to `/usr`;
  and runtime dependency metadata covers Python, Bash, Gawk, and coreutils.
  The feather port carries two DB patches on the pinned upstream tarball:
  `db-exact-name.patch` makes name lookup match the manifest's `name`
  exactly instead of treating a DB directory prefix as the package name, so
  the `linux-headers` alias no longer shadows the versioned header package;
  `root-relative-db.patch` records installed paths relative to the tree root
  and adds `ftr remove --root` for staged trees, so a rootfs DB survives
  relocation. Their regressions are `phase11_name_prefix.sh` and
  `phase12_root_relative_db.sh`. The patches remain until the upstream pin
  moves to a commit containing both fixes.
- The aarch64 equivalent is now verified by cross-building on the x86_64
  host with `cross-gcc-aarch64` and `musl-cross-aarch64`; see section 21.2.
  A native aarch64 bootstrap host is not required.

### 21.1 Minimal shared build rootfs (2026-12-01)

The 45-package rootfs above baked the compiler and build tools into the
shared artifact. The current model keeps that artifact minimal and lets each
build install its declared `build_deps` into the sandbox overlay.

Published x86_64 packages:

- `tar-1.35-2` and `sed-4.9-2` build with `--without-selinux`. PeacockOS
  ships no libselinux, so a host-linked binary cannot load in the minimal
  rootfs. Both binaries now need only `libc.so.6`.
- `gcc-15.2.0-2` runtime-depends on the exact-name `linux-headers`
  metapackage. glibc's installed headers include `<linux/limits.h>`, so a
  `build_deps = ["gcc"]` install must pull the UAPI headers with it.
- `binutils-2.44-2` builds with `make LEXLIB=` and
  `--without-debuginfod`. Without the override, a host with flex makes
  `ar`/`ranlib` link `libfl.so.2`; without the flag, `readelf`/`objdump`
  link `libdebuginfod.so.1`. PeacockOS ships neither library. The tarball's
  generated `arlex.c` already contains a `yywrap` stub.

The package repository at
`https://genmirror.peacockos.org/peacock/x86_64/` now carries those updates
(62 signed index entries after the bootstrap-artifact rebuild, strip audit,
cross-toolchain publication, and Go toolchain addition) and no longer carries the
deleted `peacock-build` metapackage. The signed package index was re-verified
with `AB68740F45487FFA`; the old `peacock-build-0.1.0-1` artifact is kept only
in the bootstrap rollback directory. Superseded package files remain in the
live tree for rollback but are no longer referenced by the index.

**Strip audit and the corrected package set.**

The first sandbox rebuilds after the minimal rootfs landed were assembled
without `file(1)`: `peacock_tidy` used `file` to recognize ELF files, so the
strip loop matched nothing. `bash-5.3-2` shipped 4.9 MiB of binaries instead
of 3.3 MiB, and `python-3.14.9-2` shipped 60 MiB instead of 43 MiB. On
2026-12-01 the tidy phase was changed to read the ELF magic with `od`, the
builder made `findutils` an implicit build dependency, and a missing `find`
or `od` now aborts the build. All 21 affected package families were rebuilt
with pkgrel bumps and verified with ELF section parsing:

```
binutils-2.44-3        bash-5.3-3             bison-3.8.2-3
cmake-4.5.1-3          coreutils-9.7-3        curl-8.23.0-3
dtc-1.8.1-2            file-5.46-3            findutils-4.10.0-3
flex-2.6.4-3           gawk-5.3.2-3           gcc-15.2.0-5
gperf-3.3-3            gzip-1.14-3            libtool-2.5.4-4
libxcrypt-4.5.2-2      m4-1.4.20-3            make-4.4.1-3
musl-cross-x86_64-15.2.0-2                    python-3.14.9-3
texinfo-7.2-3
```

The old versions were removed from the index but remain in the live tree for
rollback. The initial scan searched for the literal `.debug_info` string,
which also matches binutils, gcc, and libmagic because they embed section
names as ordinary data. Final verification parses ELF section headers.
`gcc`, `binutils`, and `musl-cross` were already stripped and were
re-released under the audit with higher pkgrels; their `.a` archives are
skipped by design.

**Bootstrap closure rebuilt in the sandbox.** The six remaining host-built
bootstrap packages were rebuilt over rootfs-5 and published at pkgrel 2:

| Package | Size (bytes) | SHA-256 |
| --- | ---: | --- |
| `glibc-2.42-2` | 96,033,939 | `6eb1c846b6b73090cf4f82abc6dd8957b09b68e55eb31c5d140b7289a5f3d0b4` |
| `gettext-0.22.5-2` | 10,436,664 | `07ae857eb094e608e2ac970eb24b1fe85939389396893483308948c468a39d74` |
| `openssl-3.6.1-2` | 7,705,727 | `6d9b7221440db68a537a9a8e0bc6452a2f6f9972669192f3b17e09326d9c8a29` |
| `zstd-1.5.7-2` | 1,570,501 | `9b55b77aa791274d3c52fcf807a4b27ce34d3712f126ff7aaf158b5bd30d3d5a` |
| `gmp-6.3.0-2` | 426,293 | `64a6eac9c247d347e98673986b7686101f7e80d6e77f874c77f57876ef556acd` |
| `diffutils-3.12-2` | 213,751 | `1be05fb8698d91ed5a8abefcebaa5736a1aa32112c01257d4b0f3dc4ece3a838` |

They were built with `PEACOCK_JOBS=8` against a copy of rootfs-5 whose
`feather.conf` pointed at the local signed repository; the published rootfs
artifact was not modified. `glibc` was built last so it could install
`gettext-0.22.5-2` from that repository. Verification covered tar
readability, the manifest version, parsed ELF section headers, and a
host-path scan. All 62 artifacts referenced by the index now pass. The
`20261201-6` rootfs consumes the rebuilt `glibc-2.42-2`, `gmp-6.3.0-2`, and
`openssl-3.6.1-2`; the earlier `20261201-5` rootfs still ships
`glibc-2.42-1`.

**Go toolchain.** The repository now carries the two-package Go toolchain:

| Package | Size (bytes) | SHA-256 |
| --- | ---: | --- |
| `go-bootstrap-1.26.5-1` | 67,182,756 | `998400c485219803495c9f3a8d5870d39a51482802916726c2440211e9a1536c` |
| `go-1.26.5-1` | 65,918,207 | `966f30e04595dc629a2fc12611bd71d74496144ad0507dfd3e332e674034256d` |

`go-bootstrap` is the official upstream linux-amd64 binary distribution
installed under `/usr/lib/go-bootstrap`. It is the one allowed binary seed:
Go cannot compile itself without a prior toolchain, so the seed is
checksum-pinned, installed by ftr from the normal repository, and never
exposed as `/usr/bin/go`. It is not a host compiler and does not supply host
headers or libraries. `go` is built from the upstream source tarball in the
sandbox with that seed (`GOROOT_BOOTSTRAP=/usr/lib/go-bootstrap`,
`GOROOT_FINAL=/usr/lib/go`, `GOTOOLCHAIN=local`, `GOPROXY=off`), installs
`/usr/lib/go` plus `/usr/bin/go` and `/usr/bin/gofmt`, and depends on
`glibc`. Both packages prune upstream's intentionally unstripped
`src/debug/{elf,dwarf}/testdata` ELF fixtures, which are test inputs rather
than toolchain payload. The packaged `go` reports `go1.26.5 linux/amd64`,
builds static binaries with `CGO_ENABLED=0`, and builds cgo binaries when a
compiler is present.

**peacock-host.** `peacock-host-0.1.0-2` (3,743,034 bytes, SHA-256
`a5a5f34356df1021c08977ce471d32e8e65498b4a8a257a50cb3e6883bd9af79`) is now
built from source in the sandbox with `build_deps = ["go", "tar", "gzip"]`.
The port ships a trimmed, vendored Peacock source tarball
(`peacock-src-0.1.0.tar.gz`, 2.3 MiB, SHA-256
`b0e3cad8aca196209cf65f6afbb6f322aa3383ea5e0d3f7e7034aa4152375b83`)
containing `cmd/peacock`, `internal`,
`pkg`, `go.mod`, `go.sum`, and `vendor/`; the Wails desktop commands and
their frontend trees are not needed for the CLI and are excluded. `build.sh`
extracts the tarball and runs `CGO_ENABLED=0 go build -trimpath
-buildvcs=false -ldflags="-s -w" ./cmd/peacock` with `-mod=vendor`,
`GOPROXY=off`, and `GOTOOLCHAIN=local`, so the build is fully offline. The
artifact installs `/usr/bin/peacock-host`, is statically linked and stripped,
and its CLI surface matches the previous prebuilt release. The superseded
`peacock-host-0.1.0-1` (SHA-256
`c2a7bd2ba0bf1db7a10d7f85c0b15fbde1c437016d415070d2dfb081294b2bc8`) is
unindexed and kept in `bootstrap/rollback/unindexed-20261201`. The package
still invokes host `bwrap`, `ftr`, `tar`, and the publication tools by design.
The signed index now has 62 entries.

**aarch64 and armv7 cross toolchains.** The same repository now carries the
four host-side cross toolchains:

```
cross-gcc-aarch64-15.2.0-1        79,682,470 bytes
cross-gcc-armv7-15.2.0-1          69,995,277 bytes
musl-cross-aarch64-15.2.0-1      122,183,379 bytes
musl-cross-armv7-15.2.0-1        107,338,848 bytes
```

`cross-gcc-*` is the freestanding glibc-family kernel/bootloader compiler
(no target libc); `musl-cross-*` carries the target musl sysroot for static
recovery tools. Both families were smoke-tested by compiling a target ELF
and checking its machine and static linkage. Tidy strips the target sysroot
with the just-built `<triple>-strip` and the host gcc/binutils binaries with
the native strip; the host strip cannot parse a foreign-architecture ELF.

The minimal rootfs was assembled from that public repository with the
explicit package list and no build tools:

```
feather bash coreutils sed grep tar gzip xz curl ca-certificates glibc
```

`glibc` is explicit because the published `bash` and `coreutils` packages do
not declare it, but nothing can execute without it. The current artifact is
`peacock-build/20261201-6`, assembled from the public HTTPS repository:

- tree digest
  `d085c99b0caf82f41aedc67d1ec514214bf62323bd7c48c4a0b37a13c59730ba`;
- tarball SHA-256
  `1aa2e223602f5b3895134a56ca8e899a25a184ace623d5f6c4e605eeafc01d49`
  (50,967,869 bytes);
- 15 installed packages, including `bash-5.3-3`, `coreutils-9.7-3`,
  `curl-8.23.0-3`, `gzip-1.14-3`, and the rebuilt `glibc-2.42-2`,
  `gmp-6.3.0-2`, and `openssl-3.6.1-2`; the base set itself has no compiler,
  make, or headers;
- the manifest was signed on the signer host, so the rootfs private key never
  reached the build host; `peacock rootfs verify --full --require-signature
  --require-package feather --build` passes both on the built artifact and on
  a fresh extraction of the packed tarball, including the rootfs signature
  and the no-distro-state checks.

The previous `20261201-5` rootfs remains in the live tree for rollback. Its
tree digest was
`a520b3112bf34edf020dfea3722eefa5ddb967a3b37fa3d77af5385484ed4f31`
and its tarball SHA-256 was
`a40bcfbdfff9469ef7df6e6e4d1aba2fd4bac895732f9bbadd3da29591cf7453`
(52,007,502 bytes). The `20261201-4` rootfs also remains published; its tree
digest was
`bef8c1a5f80902740cd932a76b8665d686d1e95fe25e0696cbdca24a5b3f171c`
and its tarball SHA-256 was
`94c5984b46cc247dabda8a12cc1dd019b9a8af5de4fcf92a8e230c1e507d4a66`
(57,378,504 bytes). The `20261201-3` rootfs also remains published; its
tarball SHA-256 was
`30e1f5f2e158c37b11062b261ee11a04ee6950b5988b67ad734e804f53e62585`
and its tree digest was
`8c72bc24a2181e1534d93454f2098d7c95d4ce5d562b5ab410c3ae5b2657ce34`.

The `20261201-6` tarball was downloaded over HTTPS, its SHA-256 matched, and
the extracted tree passed full verification with the same digest. The
dependency-staging build below ran in a bwrap sandbox over a fresh
extraction of the `20261201-5` tarball and exercised `ftr`, `tar`, `sed`,
and the staged compiler.

The dependency-staging proof recorded for `20261201-5` is a temporary
`smoke-build` port with `build_deps = ["gcc", "make"]`. The rootfs lower
tree has no `gcc`, `make`, `cc`, `ld`, `as`, `patch`, `perl`, or `python3`.
The rootfs's own ftr synced the signed HTTPS repository and installed ten
packages into the overlay (the builder now adds `findutils` implicitly):

```
binutils-2.44-3  mpfr-4.2.2-1  mpc-1.3.1-1  isl-0.27-1  zstd-1.5.7-1
linux-headers-6.16.3-6.16.3-1  linux-headers-6.16.3-1
gcc-15.2.0-5  make-4.4.1-3  findutils-4.10.0-3
```

The build produced a stripped `smoke-hello` PIE, which ran (`smoke ok`) and
needed only `libc.so.6`. The lower tree still had no `gcc`, `make`, or
`cc`; all installs landed in the per-build overlay upper. The temporary
port and its artifact were removed after the test. An earlier `zlib`
sandbox build over `20261201-3` established the same property with
`gcc-15.2.0-2` and `make-4.4.1-1`.

The old `20261130-3` rootfs remains published for rollback. Its manifest
still records `package_set = ["peacock-build"]`, so the new strict
`VerifyForBuild` rejects it as a build rootfs; use `20261201-6` (current),
`20261201-5`, `20261201-4`, or `20261201-3`.

### 21.2 aarch64 repository, rootfs, and unified worker (2026-12-02)

aarch64 now uses the same minimal feather repository and `peacock-build`
rootfs model as x86_64. The closure is cross-built on the x86_64 build host;
no ALARM chroot, pacman, or aarch64 bootstrap host participates.

**Toolchain.** `cross-gcc-aarch64-15.2.0-3` is the full glibc variant
(SHA-256 `460693cc345ef20e7ecf097d161098014c008cd3d98c8e158289a25e4a91690b`).
It builds target binutils, Linux UAPI 6.16.3-r0, GCC stage 1, glibc 2.42, and
the final GCC, installing the target sysroot at `/usr/aarch64-linux-gnu` and
the standard `aarch64-linux-gnu-*` tools. `cross-gcc-armv7` and
`cross-gcc-x86_64` remain freestanding kernel/bootloader compilers. The
aarch64 userspace toolchain is `musl-cross-aarch64` for static feather
payloads and `cross-gcc-aarch64` for glibc packages.

**Repository.** Sixteen signed packages are published at
`https://genmirror.peacockos.org/peacock/aarch64/`:

```
feather-0.2.2-3        bash-5.3-3             coreutils-9.7-3
curl-8.23.0-3          sed-4.9-2              grep-3.11-1
tar-1.35-2             gzip-1.14-3            xz-5.8.1-1
ca-certificates-20261105-1                    glibc-2.42-2
gmp-6.3.0-2            ncurses-6.5-1          openssl-3.6.1-2
readline-8.3-1         zlib-1.3.1-1
```

The index has 16 entries and is signed with the normal package key
`AB68740F45487FFA`. Every artifact was checked for aarch64 ELF machine type,
manifest name/version/dependencies, escaping symlinks, and a runtime smoke
test under the target loader; the static musl `ftr`/`ftr-agent` payloads are
included. `ca-certificates` is architecture-independent and was assembled
from the vendored certificate data.

Build fixes required by the cross path:

- `binutils` builds with `make LEXLIB=` so host flex does not leak `libfl`.
- `ncurses` installs with `--disable-stripping` and without
  `--with-termlib`; the package adds `libncurses.so` and `libtinfo.so`
  compatibility symlinks so `tgetent` stays in `libncursesw` as on Arch.
- `bash` builds with `--without-bash-malloc`; its bundled allocator fails
  immediately when the binary runs under qemu-user.
- `xz` uses the GitHub release tarball (same pinned checksum) because the
  upstream mirror URL is not reliably reachable from the build host.
- `coreutils` declares `build_dep_sysroot = ["gmp", "openssl"]`,
  `bash`/`readline` declare `["ncurses"]`, and `curl` declares
  `["openssl", "zlib"]`. These dependencies are built for aarch64 and merged
  into `/usr/aarch64-linux-gnu` in the sandbox overlay only.
- Every base port with `capabilities = ["c-toolchain"]` declares
  `use_qemu = false`, so aarch64 packages cross-build with the host-arch
  x86_64 rootfs. Ports that still default to qemu (for example
  `ca-certificates`) use the aarch64 rootfs.

**Rootfs.** `peacock-build/20261202-1` was assembled from the public HTTPS
repository with the same explicit package set as x86_64:

```
feather bash coreutils sed grep tar gzip xz curl ca-certificates glibc
```

The manifest records 15 installed packages (the base set plus the resolved
`gmp`, `ncurses`, `openssl`, and `zlib`; `readline` is published but is not
pulled into the minimal rootfs). It is signed with the dedicated aarch64
rootfs key (public key
`rfJ83UxEmo1zhnoggCl7UaHbGC5UeOO/84jEQk98dE8=`), not the package key. Each
architecture has its own rootfs key; the x86_64 key (public key
`LjRRSeMpC0iB7ixaVqKf2zeUQsI5DFUU1IgsRM5I3G8=`) signed `20261201-6` and is
kept at `keys/rootfs-x86_64/`.

- tree digest
  `946b9d66d1c554f2de306735551e3ff57c51293db4f76b0f6258f5e91a395c37`;
- tarball SHA-256
  `c4a8334bedb510999ca3819fe43e601a7712389f21911d5a63187a7c06c516c8`
  (97,186,864 bytes);
- `peacock rootfs verify --full --build --require-signature` passes on the
  built artifact and on a fresh extraction of the published tarball;
- published at
  `https://genmirror.peacockos.org/peacock/rootfs/aarch64/peacock-build/20261202-1/`
  as `rootfs.toml`, `rootfs.toml.sig`, `rootfs.pub`, `rootfs.tar.zst`, and
  `rootfs.tar.zst.sha256`; `current` points at `20261202-1` only after the
  HTTPS download and hash check passed.

The earlier failed `ncurses-6.5-1` and `bash-5.3-3` artifacts are retained in
the aarch64 staging directory as `.failed-1` for diagnosis; they are not
indexed. The old ALARM symlink was removed with the legacy lane on
2026-12-02.

**Worker.** The pkgd worker runs `bin/peacock-feather` for both aarch64 and
x86_64 sandbox builds. The legacy `bin/peacock` selection, the separate
dependency-channel argument branch, and the `feather-jail` fallback were
removed. The worker binary was replaced with the build that contains
`build_dep_sysroot` (SHA-256
`eda39114c9a26590b1c983d0f409eca020ca0469a06975f1024254280435eceb`).
Job 13 rebuilt `feather-0.2.2-3-aarch64` through the unified path, signed and
published it (SHA-256
`ba7b8714b576e623de3449889a50b81311b2b42eb46fa25d415f4a49141bf8d0`), and
the resulting 16-package index was re-verified after publication. Job 14
rebuilt `sed-4.9-2-aarch64` after the legacy code was removed (SHA-256
`d4d6b810976dc1d295413c1f8634568b9d0be661b2f4895a50a8e7da7f8e6a21`);
the live index SHA-256 is
`66c6d9e969f2ee2c3e39049fa4b12014b03e17a472a190f7e1bd008db12e03f6`, and all
16 packages were independently verified. That rebuild happened after
`20261202-1` was assembled; the rootfs remains a self-consistent signed
artifact, and future rootfs builds consume the current index.

### 21.3 Legacy removal verification (2026-12-02)

The worker was restarted with only the feather environment variables; it
validated both installed rootfs artifacts and ran job 14 through
`bin/peacock-feather` with no pacman, jail, or Arch chroot in the job log.
The live queue was migrated to schema version 2: the `jobs.kind` check now
accepts only `'feather'`, and all 14 feather jobs were preserved (a
pre-migration copy is at `state/pkgd.sqlite.pre-migration-20261202`).
`pkgd` was restarted and rejects `/native/...` paths with 404 and removed
channels with 422; at the time `/peacock/aarch64/<package>` and
`/stable/aarch64/` still parsed and enqueued. Those trees were removed from
genmirror on 2026-12-08, so only `edge` is accepted now. The aarch64
repository and `20261202-1` rootfs were re-verified after publication.
Rollback archives and their hashes are listed in section 19.

## Appendix A — Bootstrap runbook commands

These commands are illustrative; exact flags follow the CLI in section 8.
They run once on the maintainer's host.

```sh
# 1. Host tools (provisioning only; not installed in the target)
make -C feather build CC=cc LDFLAGS="-static -s"
go build -C Peacock -o /usr/local/bin/peacock-host ./cmd/peacock
# No bootstrap key is generated. The normal package signer is used.

# 2. Build the initial package closure into a local build repo;
#    each package is signed with the normal package key before install
peacock-ports/tools/bootstrap-toolchain.sh \
  --arch x86_64 \
  --work "$BOOTSTRAP"

# 3. Index, sign, and publish through the normal repository path
ftr-host index --arch x86_64 --name peacock "$BOOTSTRAP/repo/x86_64"
# the normal signer signs index.toml and publishes the signed packages

# 4. Assemble the minimal shared build rootfs from the normal repo
peacock-host rootfs build \
  --arch x86_64 \
  --name peacock-build \
  --package feather --package bash --package coreutils \
  --package sed --package grep --package tar --package gzip \
  --package xz --package curl --package ca-certificates \
  --package glibc \
  --repo https://genmirror.peacockos.org/peacock/x86_64 \
  --pubkey /etc/peacock/keys/peacock.pub \
  --out /var/lib/peacock/rootfs/x86_64/peacock-build/20261201 \
  --version 20261201
peacock-host rootfs sign \
  --dir /var/lib/peacock/rootfs/x86_64/peacock-build/20261201 \
  --key /path/to/rootfs-key
# publish the rootfs and point current at it

# 5. Verify the shared rootfs
peacock-host rootfs verify \
  --dir /var/lib/peacock/rootfs/x86_64/peacock-build/20261201 \
  --full --require-signature --pubkey /etc/peacock/keys/rootfs.pub

# 6. Optional first normal toolchain refresh: build gcc with the shared
#    rootfs, publish it, and rebuild the rootfs when the update is ready.
#    There is no mass rebuild and no separate stage.
peacock-host build-packages --arch x86_64 \
  --sandbox --sandbox-rootfs /var/lib/peacock/rootfs/x86_64/peacock-build/current \
  --repo https://genmirror.peacockos.org/peacock/x86_64 \
  --repo-pubkey /etc/peacock/keys/peacock.pub \
  -p gcc --rebuild
```

## Appendix B — Bootstrap package order

The bootstrap publication builds these packages once, on the maintainer's
host, and publishes them as normal packages. This is not a separate rootfs
stage.

| Order | Packages | Built with |
| --- | --- | --- |
| 0 | host `ftr-host`, `peacock-host` | host compiler |
| 1 | `linux-headers-6.16.3` (then the `linux-headers` alias) | host compiler |
| 2 | `binutils` | host compiler |
| 3 | `glibc` | host compiler + bootstrap binutils |
| 4 | `gmp`, `mpfr`, `mpc`, `isl`, `zstd` | host compiler + bootstrap glibc |
| 5 | `gcc` (C and C++) | host compiler + bootstrap libs |
| 6 | `make`, `m4`, `bison`, `flex`, `gawk`, `sed`, `grep`, `coreutils`, `findutils`, `diffutils`, `patch`, `tar`, `gzip`, `xz` | bootstrap gcc |
| 7 | `zlib`, `libffi`, `expat`, `ncurses`, `readline`, `bash`, `libxcrypt`, `perl`, `openssl` | bootstrap gcc |
| 8 | `python`, `meson`, `ninja`, `pkgconf`, `autoconf`, `automake`, `libtool`, `gettext`, `texinfo`, `curl`, `ca-certificates` | bootstrap gcc |
| 9 | `musl-cross-x86_64` | bootstrap gcc |
| 10 | `feather` (static) | `musl-cross-x86_64` |
| 11 | publish packages and assemble the shared `peacock-build` rootfs (explicit package list, no metapackage) | normal signer + ftr-host |

Rows 9-10 exist so the bootstrap can produce a static `feather`; both packages
are published normally and can be installed later by anyone who needs a musl
cross compiler. The `musl-cross-x86_64` package is self-contained: it builds
binutils, a stage-1 GCC, the target musl, and the final GCC in one port, so it
does not depend on the native `musl` package. The native `musl` package is an
ordinary package built later in the shared rootfs. The shared rootfs carries
ftr, glibc, and the POSIX basics only. It does not carry gcc, make, qemu, or
the remaining static tools by default; a build installs its `build_deps` from
the normal repository into the sandbox overlay.

Everything after this table is normal package building: `qemu-user-static`,
the remaining `musl-cross-*` targets, static tools, `util-linux`, runtime
packages, and desktop packages are built in the shared rootfs and published
independently. `gcc`, `glibc`, and the other toolchain packages are never
rebuilt per user or per buildbot; installing them is an ftr binary install.

`go-bootstrap` and `go` follow the same rule. Once `gcc`, `bash`, and the
POSIX basics exist, `go-bootstrap` (the checksum-pinned upstream binary seed)
is published normally, then `go` is compiled from source with it. After `go`
is published, `peacock-host` is rebuilt from its vendored source with
`build_deps = ["go", "tar", "gzip"]`; the host-built copy in row 0 is only
needed to drive the first bootstrap. Go remains a build dependency, not part
of the shared rootfs or the live image.

## Appendix C — What "native build" means here

- **Not a native build:** a build that copies an Arch/ALARM rootfs, reads its
  pacman DB, installs repacked Arch binaries, or uses a host compiler.
- **Bootstrap publication:** the maintainer's host uses a compiler once to
  build the first normal PeacockOS toolchain packages; the target sysroot and
  packages are PeacockOS.
- **Native build:** the shared rootfs and every later rootfs build PeacockOS
  packages inside a PeacockOS rootfs, with published PeacockOS
  `gcc`/`glibc`/`binutils` and ftr, using normal packages from the normal
  repository.
- **Reproducibility:** repeated builds in the shared rootfs are expected to
  produce the same normalized payloads. This is a build-quality check, not
  another bootstrap generation.

The milestone is not "the build runs on a Linux host". It is "the build
runs in PeacockOS, and PeacockOS produced the tools that run it."
