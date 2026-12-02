# Design: build components — rootfs, build core, sandbox, image assembler

Status: **sandbox path implemented and validated** for `arch`/`aarch64` and
`arch`/`x86_64` (cross-compiled C, qemu-executed native packages, and
`build_dep_packages`). Local build dependencies are built recursively in
their own sandboxes and overlaid onto the consumer before its build starts.
The rootfs feather DB is the installed-package authority, and missing declared
`build_deps` are installed with the rootfs's own `ftr` in the same overlay;
the sandbox never runs `pacman`, `apk`, or `apt`. The legacy `feather-jail` +
chroot path remains the deployed fallback for non-`arch` flavors and native
producers. The jail now prefers the normalized rootfs artifacts as read-only
lowers. Native Alpine/Debian sandbox support and the image assembler are still
pending.

Update 2026-12-01: the signed `build-deps` channel, its
`peacock-ports/build-deps/` recipe tree, and `tools/build-deps/publish.py` are
removed. The minimal shared rootfs and its dependency-staging proof are
recorded in `peacockos-build-environment.md` sections 9.2 and 21.1. The rollout
evidence in section 5 predates that change and is kept as history.

Scope: `Peacock` (`internal/rootfs`, `internal/builder`, `internal/sandbox`,
`internal/pipeline`) and the `pkgd` worker.

## Context

Feather builds used to be welded to a custom jail: the worker ran
`feather-jail`, which created idmapped bind mounts of two root-owned Arch
chroots, mounted a private `/etc`, keyrings, and a per-build overlay, then
invoked `peacock build-packages`. Every new build need (a keyring, a device,
a cache, a toolchain) became another jail exception, which is a sign the
boundary sat in the wrong place. The build core also owned `sudo`, `chroot`,
mounts, and rootfs bootstrap, so it could not run under an off-the-shelf
sandbox.

The replacement splits the problem into four independent components:

```
                 ┌──────────────────┐
                 │  rootfs provider │  signed/versioned build rootfs
                 └────────┬─────────┘
                          │ digest + manifest
                          ▼
┌──────────────┐   ┌──────────────┐   ┌────────────────┐
│  build core  │──▶│    sandbox   │──▶│ image assembler│
│  (staging,   │   │  (bwrap:     │   │ (runtime base  │
│   phases)    │   │   namespaces,│   │  rootfs +      │
│              │   │   overlay,   │   │  packages)     │
└──────────────┘   │   mounts)    │   └────────────────┘
                   └──────────────┘
```

- The **rootfs provider** owns bootstrapping, normalization, versioning, and
  signing of the build rootfs. Peacock does not bootstrap rootfs trees.
- The **build core** owns manifests, source staging, the phase library, and
  artifact assembly. It never calls `sudo`, `chroot`, or `mount`.
- The **sandbox runner** owns namespaces, the overlay rootfs, `/proc`, `/dev`,
  `/sys`, DNS, the package cache, and command execution.
- The **image assembler** consumes a *runtime base rootfs* and package
  artifacts. It never reuses the build rootfs as a compiler environment.

## 1. Rootfs artifact contract

Package: `internal/rootfs`. CLI: `peacock rootfs`.

### Layout

```
<work>/rootfs/<arch>/
    rootfs.toml          manifest
    rootfs.toml.sig      optional detached Ed25519 signature
    rootfs.pub           optional public key written by `rootfs sign`
    tree/                normalized rootfs, owned by the build user
    tree/.peacock-rootfs digest marker
```

`rootfs.toml`:

```toml
[rootfs]
name = "peacock-build-rootfs"
arch = "aarch64"
version = "20261129"
format = "directory"       # only supported format today
sha256 = "<64 hex chars>"
created = "2026-11-29T17:29:00Z"
packages = ["qemu-user-static", "base-devel"]
```

The manifest deliberately omits the host source path: it is deployment
specific, not part of the artifact identity, and must not leak the
provisioning layout.

### Normalization

bwrap maps the invoking user to uid/gid 0 inside its user namespace. A
root-owned chroot copied verbatim cannot be used directly: overlayfs exposes
unmapped gids as `65534`, and fake root cannot modify lower files. The
provider therefore:

1. Refuses a source or destination with a mounted pseudo-filesystem
   (`/proc/self/mountinfo` check).
2. Copies the tree with `cp -a`, falling back to `sudo` only when the source
   is root-owned (provisioning, not build-time).
3. `chown -R` to the build user and makes the tree root writable.
4. Clears `proc/ sys/ dev/ run/ tmp/` so no stale pseudo-files are copied.
5. Computes a deterministic tree digest and writes it to
   `tree/.peacock-rootfs`.
6. Writes `rootfs.toml`, optionally signs it.

The digest hashes relative path, mode, size, and file content (or symlink
target). It excludes `proc/`, `sys/`, `dev/`, `run/`, `tmp/`, the pacman
cache and sync databases, `var/log/`, `etc/resolv.conf`, `etc/mtab`, and the
manifest/signature files. Execute-only files (for example
`dbus-daemon-launch-helper`, mode `0110`) cannot be read by the build user;
their content is replaced by an `unreadable` marker, so tampering with them
is detected only through metadata. Everything else is content-addressed.

### Verification and trust

- Every sandbox build calls `rootfs.Verify(dir, false)`: manifest parse plus
  marker/manifest digest agreement. This is cheap and catches an accidentally
  replaced or half-prepared tree.
- `peacock rootfs verify --full` recomputes the whole tree digest. Use it
  after provisioning and before publishing.
- `peacock rootfs verify --require-signature` (or `--pubkey`) verifies the
  Ed25519 signature over `rootfs.toml`.
- The rootfs provider is trusted infrastructure. The signature authenticates
  the manifest; the digest authenticates the tree. A compromised provider can
  produce a malicious rootfs, just as a compromised compiler can produce a
  malicious binary. Build scripts are jailed from the *host*, not from the
  rootfs they are given.

### Build rootfs vs runtime base rootfs

These are deliberately separate artifacts:

| | Build rootfs | Runtime base rootfs |
| --- | --- | --- |
| Purpose | compiler environment | bootable userspace |
| Contents | toolchain, qemu, keyrings, pacman state | init, libc, runtime packages |
| Consumer | sandbox runner | image assembler |
| Mutability | overlay, discarded per build | assembled into an image |
| Signing | manifest + tree digest | image/artifact signatures |

Using the runtime base as a compiler environment would drag build-only
packages into the image and make the runtime base mutable. Using the build
rootfs as the runtime base would ship compilers and qemu to devices. Do not
cross the streams.

### CLI

```sh
peacock rootfs keygen --out ~/.config/peacock/rootfs-keys
peacock rootfs prepare --from <chroot> --out <artifact> --arch aarch64 \
    --version 20261129 --packages qemu-user-static,base-devel \
    --sign-key ~/.config/peacock/rootfs-keys/rootfs.key
peacock rootfs verify --dir <artifact> --full --require-signature
peacock rootfs show --dir <artifact>
```

`prepare` defaults `--from` to `<work>/build-chroot/<arch>` and `--out` to
`<work>/rootfs/<arch>` when `peacock init` has configured a work dir.

## 2. Build core contract

Package: `internal/builder`.

### Inputs

- A parsed `manifest.Package` (package.toml plus `ManifestDir`).
- Target architecture (`aarch64` today), flavor (`arch`), and `BuildOptions`
  (`UseQemu`, `CrossCompile`, extra include/lib paths, flavor).
- A `BuildEnvironment` implementation.

### `BuildEnvironment`

```go
type BuildEnvironment interface {
    Kind() string
    WorkRootInEnv() string
    PrepareBuildDir(name string) (string, error)
    InstallPackages(packages []string) error
    Run(argv []string) error
    Close() error
}
```

Implementations:

- `chrootBuildEnv` — legacy: `EnsureBuildChroot`, `sudo mount`, `sudo
  chroot`. Kept byte-for-byte compatible with the deployed path, including
  the historical fact that the qemu master-root branch never fired. It
  provisions DNS best-effort before the build script.
- `sandboxBuildEnv` — new: bwrap + overlay rootfs. No `sudo`, no `chroot`,
  no `mount`. It merges the rootfs feather DB with the overlay upper to
  decide which declared build dependencies are already present, then installs
  only the missing ones with the rootfs's own `ftr` and `feather.conf` in the
  same overlay (see §2.1). It never runs a distro package manager.

### Build plan

`resolveBuildPlan` is the privilege-free half of the old
`BuildPackageInChroot`:

1. Detect `build.sh` / non-`raw` build type; reject packages with no build
   definition.
2. Decide qemu vs cross: `use_qemu` wins; otherwise cross when
   `targetArch != HostArchString()`. `type = "binary"` is never cross: it only
   unpacks a distro package, so it runs in the host rootfs with no target
   compiler.
3. Resolve abstract capabilities through
   `peacock-ports/toolchains.toml` (mode × target arch × flavor), deriving
   `CROSS_COMPILE` unless the port sets it explicitly.
4. Fail fast when a cross build has no toolchain.
5. Pick the environment arch: target arch under qemu, host arch for cross and
   binary builds.
6. Resolve `build_deps` through the flavor alias table and append capability
   packages.

### Staging and outputs

The shared core (`buildPackageInEnv`):

1. `InstallPackages(plan.Deps)`.
2. `PrepareBuildDir(name)` — clears and creates the build dir.
3. Copies auxiliary files from `ManifestDir` (except `package.toml`).
4. Downloads the source (host-side), stages it into the build dir, and
   stages the shared phase library (`.peacock-buildlib`).
5. Writes `peacock-build.sh` and `peacock-env.sh` (`PATH`, `ARCH`,
   `CROSS_COMPILE`, kernel config names, `PEACOCK_JOBS`).
6. Runs `/bin/sh -c 'cd <build dir> && . ./peacock-env.sh && /bin/sh
   ./peacock-build.sh'` through the environment.
7. `pipeline.finishPackageBuild` writes the build-complete marker and calls
   `PackageArtifact` to emit the `.feather`.

The build core does **not** own privilege, mounts, `/proc`, `/dev`, `/sys`,
rootfs bootstrap, or the package-manager context. Those belong to the
environment.

### Sandbox dependency staging

`build_dep_packages` is supported for the Arch flavor. Before the consumer
runs, `prepareSandboxBuildDeps` walks the list recursively:

1. Resolve the local port (or the parent kernel port for a `-prp`
   subpackage).
2. Pick the dependency arch with the same rule as the legacy path: explicit
   `target_arch` wins, a `c-toolchain` target artifact follows the consuming
   target, and everything else follows the consuming build chroot.
3. Reuse a cached `.feather` when present; otherwise build the dependency in
   its own sandbox, recursively staging its own deps first.
4. Resolve the rootfs for the dependency's chroot arch. An explicit
   `--sandbox-rootfs` is reused when its manifest arch matches; otherwise the
   sibling `<rootfs-dir>/<arch>` artifact is used. A missing sibling fails
   loudly instead of running the dependency in the wrong rootfs.
5. Install each dependency `.feather` into the consumer's overlay by running
   `ftr install --root / --apps-prefix /apps --compat-prefix /compat
   --data-prefix /data` inside the same sandbox, with the artifact and the
   static `ftr` binary bound read-only and
   `FTR_DB_ROOT=/var/lib/feather`. The explicit layout prefixes are required
   because `--root` only applies to `layout = "system"`; without them a
   non-system dependency would fall back to ftr's default prefixes instead
   of the layout the sandbox root exposes. Package hooks therefore execute
   against the rootfs, not the host.

`ftr` and the package hooks run inside the sandbox, so a dependency `.feather`
cannot execute host code. The overlay upper is seeded with the rootfs's
relative `bin`, `sbin`, `lib`, and `lib64` links before the install, so a
package that writes `/sbin/foo` or `/lib/libfoo.so` lands in the merged `/usr`
tree instead of shadowing the rootfs symlink with a real directory. Absolute
links are skipped, and a relative link that escapes the overlay is rejected.

`Builder.BuildPackageInSandbox` rejects a dependency-bearing package unless
the caller sets `SandboxOptions.BuildDepsStaged`; the pipeline sets it only
after every dependency has been built and passed through
`SandboxOptions.ExtraInstalls`. This prevents a silent build without deps.

The consumer's build invocation never runs a distro package manager. The
rootfs feather DB is the authority for "already provided"; missing declared
`build_deps` are installed with the rootfs's own `ftr` and `feather.conf` in
the same overlay, so a rootfs-provided file cannot be overwritten by a distro
sync. The rootfs itself is never modified.

### 2.1 Build dependency contract

Build dependencies are ordinary PeacockOS packages from the same per-arch
repository as everything else. There is no separate build-deps channel,
recipe tree, index, URL, or trust root.

- The rootfs artifact records its feather DB (`var/lib/feather`) and the
  repository plus public key in `/etc/feather/feather.conf`. The sandbox uses
  that config and keyring unchanged; signing keys never enter the sandbox.
- Installed-package authority is the rootfs DB lower merged with the overlay
  upper, so a package already installed in the rootfs is not reinstalled.
- Immediately before the build script, the sandbox runs the rootfs's
  `/usr/bin/ftr sync` and `ftr install` for the port's declared `build_deps`.
  Installs land in the overlay upper; the rootfs lower is never modified.
- A `file://` repository named by the rootfs config is bound read-only at the
  same absolute path inside the sandbox, so local and offline builds use the
  same code path as HTTPS.
- `build_dep_packages` remains the separate mechanism for local PeacockOS
  ports. Each dependency is built recursively in its own sandbox, then its
  `.feather` artifact is installed into the consumer overlay before the
  consumer runs.
- `ftr` is never setuid and never gains file capabilities. Artifacts are
  signed outside the sandbox after the build exits.

- Only `flavor = "arch"` is supported by the sandbox. Alpine/Debian keep the
  legacy flavor chroot, where `apk` / `apt`+`dpkg` run natively; they need
  their own rootfs artifacts and package-manager adapters before moving here.
- The sandbox path is selected process-wide by `pipeline.SetSandboxConfig`
  (CLI `--sandbox`), or directly via `Builder.BuildPackageInSandbox`.

## 3. Sandbox runner contract

Package: `internal/sandbox`. Binary: `bwrap` 0.13.1 or newer.

### Invocation

```
bwrap
  --die-with-parent --new-session --unshare-all [--share-net]
  --uid 0 --gid 0 --hostname peacock-build
  --clearenv --setenv PATH=... HOME=/root TMPDIR=/tmp LANG=C.UTF-8
             TAR_OPTIONS=--no-same-owner ...
  --overlay-src <rootfs> --overlay <upper> <work> /
  --proc /proc --dev /dev --ro-bind /sys /sys
  --tmpfs /tmp --tmpfs /run
  --bind <host-work>/build /work
  [--bind <cache> /var/cache/pacman/pkg]
  [--ro-bind <host-resolv> <sandbox target>] [--ro-bind <host-hosts> ...]
  [extra binds]
  --setenv ... --chdir <dir> -- argv...
```

Why each piece:

- `--unshare-all` gives private user, PID, IPC, UTS, cgroup, and mount
  namespaces. `--share-net` is opt-in because dependency downloads need the
  network; see the residual risk below.
- `--uid 0 --gid 0` maps the host build user to fake root. The rootfs tree
  is user-owned, so overlay copy-up works without privilege.
- `--overlay-src` + `--overlay` (bwrap 0.13.1) make the rootfs a read-only
  lower layer and keep all writes in a per-build upper/work pair.
- `--proc`, `--dev`, and `--ro-bind /sys /sys` give the build a normal
  process/device/sysfs view without exposing host mounts.
- `--tmpfs /tmp` and `--tmpfs /run` provide writable volatile state.
- `--bind <host-work>/build /work` is the only shared writable directory. It
  holds per-build dirs only; the rootfs artifact, package store, sandbox
  state, and logs stay outside the bind. The host can package the result
  after the sandbox exits.
- The pacman cache is bound read-write so repeated builds do not re-download
  packages. It is the only persistent sandbox-writable path.
- `/etc/resolv.conf` and `/etc/hosts` are host policy. If the rootfs path is
  a symlink, the bind targets the resolved path because bwrap refuses to
  mount over a symlink destination. The host CA bundle is **not** bound; the
  rootfs must carry `ca-certificates`.
- `--clearenv` prevents host secrets (`GNUPGHOME`, proxy credentials, signing
  keys) from leaking into the build by accident.
- `TAR_OPTIONS=--no-same-owner` normalizes source extraction. Build tarballs
  often carry a maintainer uid (for example `1000`) that is not mapped in the
  user namespace; GNU tar would otherwise fail to restore ownership with
  `EINVAL`.

### Rootfs requirements

- Absolute path to a normalized, user-owned tree (or an artifact dir whose
  `tree/` passes `rootfs.Verify`).
- No mounted pseudo-filesystems under it.
- `etc/pacman.conf` must exist. The sandbox binds a sanitized copy at
  `/etc/pacman.conf` (comments out `DownloadUser`, which names an unmapped
  uid).
- `ca-certificates`, the toolchain, qemu, and keyrings are expected to be
  preinstalled by the rootfs provider. The sandbox does not bootstrap them.

### Lifecycle

One `Runner` is one package build:

1. `New` validates the rootfs, resolves `bwrap`, creates the state dir,
   `upper/`, and `overlay-work/`.
2. `Run` / `RunOutput` serialize on a mutex, reset the overlay work dir,
   start bwrap, and stream output to the Peacock log.
3. `Close` removes the upper and work trees. The rootfs and host build root
   are never removed.

bwrap's namespace teardown leaves `<overlay-work>/work` behind with mode
`000`; the runner removes it before each mount and retries `EBUSY` overlay
mount failures with bounded backoff (the previous superblock is still being
destroyed). The pacman install and the build script run in the **same**
bwrap invocation, so a normal build mounts the overlay once.

### Security boundary

Jailed:

- The package build script and everything it executes.
- Filesystem writes: only the per-build overlay, `/tmp`, `/run`, `/work`
  (the build root), and the pacman cache are writable. The rootfs lower
  layer, the rootfs artifact and package store on the host, host `/usr`,
  host `/etc`, and the original chroots are not.
- Process, IPC, UTS, cgroup, and (optionally) network namespaces.
- Signing keys and the genmirror key are never mounted. Signing happens
  outside the sandbox, in the worker, after the artifact is produced.

Not jailed / residual risks:

- **Network exfiltration.** `--share-net` keeps the host network namespace
  so pacman and source downloads work. A malicious build script can reach
  any host-reachable endpoint, including the LAN and cloud metadata
  services. Mitigations are a proxy allowlist, an offline cache, or a
  per-build network namespace with a filtering bridge; none are implemented
  yet. Document this risk for every new port until then.
- **Kernel attack surface.** bwrap relies on user namespaces and overlayfs.
  A kernel bug can escape the sandbox. Keep the host kernel patched; do not
  run untrusted ports on a host with secrets beyond the build account.
- **Rootfs trust.** The build runs as fake root over a provider-supplied
  rootfs. A malicious rootfs can ship a trojaned compiler or shell. The
  signature/digest chain authenticates the provider's artifact, not the
  provider's intent.
- **Shared `/work`.** The host build root (`<work>/build`) is writable by the
  sandbox and shared by builds, so a build script can modify sibling build
  dirs. The rootfs artifact, package store, and sandbox state are outside the
  bind and not reachable; packaging happens after the sandbox exits.
  Per-build work roots are a future hardening step.
- **No setuid `ftr`.** `ftr` must never be setuid or gain file capabilities;
  it is a client, not a privilege boundary.
- **qemu binfmt.** Native foreign-arch builds depend on a host-registered
  `qemu-<arch>` binfmt handler. The sandbox does not register it.

## 4. Image assembler contract

The assembler is the remaining component. It consumes:

- a **runtime base rootfs** (init system, libc, base packages; eventually
  the PeacockOS base layer), and
- package artifacts: native `.apk` / `.pkg.tar.zst` and feather `.feather`.

It does not consume the build rootfs and does not run package build scripts.
It resolves dependencies, assembles the root filesystem, applies
device/port overlays, and emits the image. Native producers (Alpine `abuild`,
Arch `makepkg`/repo-add) are pending; feather artifacts are already produced
by the build core and served by genmirror.

## 5. Deployment and migration

Current production:

- `pkgd` authenticates, validates paths, and enqueues.
- `pkg-worker` claims jobs, runs `feather-jail` around
  `peacock build-packages`, signs with `ftr-sign`/genmirror key, and publishes
  with rsync.
- The jail mounts the normalized rootfs artifacts read-only as its lowers
  (plain bind, because they are already owned by the build user) and falls
  back to the original root-owned chroots with idmapped binds. Both paths use
  a per-build overlay; the original chroots and rootfs artifacts are never
  writable.
- The jail's persistent host-arch build-dep chroot lives at
  `<feather-work>/build-dep-chroot/x86_64`. It is a normalized copy of the
  x86_64 rootfs, provisioned outside the jail because an unprivileged user
  namespace cannot bootstrap arbitrary uids/gids.

New path:

- `peacock rootfs prepare` produced normalized artifacts at
  `<root>/peacock-var/rootfs/aarch64` (digest `244b4035…`, 2.9 GB) and
  `<root>/peacock-var/rootfs/x86_64` (digest `80374cf8…`) for cross builds.
  The x86_64 artifact still carries 128 MB of inert `/build` output from
  earlier cross-builds; sandbox builds use `/work`, and the jail's build-dep
  chroot has `/build` empty, so it is not on any build path. It will be
  removed on the next rootfs re-prepare, when the digest is re-sealed and
  re-verified.
- `peacock rootfs verify --full` on both artifacts after the rollout jobs
  matched those digests.
- `peacock build-packages --sandbox --arch aarch64 --flavor arch` built
  `peacock-splash` (cross-compiled C, x86_64 rootfs) and
  `peacock-fb-logger` (qemu-executed native, aarch64 rootfs) without sudo,
  without the jail, and without touching either rootfs.
- The rootfs full digest still matches after both builds.
- The worker writes `<state>/peacock-sandbox.json` with
  `work_dir=<feather work>` and selects per feather flavor:
  - sandbox for `arch`, including ports with `build_dep_packages` (the
    sandbox recursively builds each local dependency and overlays it);
  - `<rootfs-dir>/<host-arch>` for cross builds and
    `<rootfs-dir>/<target-arch>` for qemu/native builds;
  - `feather-jail` for non-arch flavors, native producers, or when
    `PKGD_SANDBOX=0`.
- The worker refuses to start with sandbox enabled unless both rootfs
  artifacts and the generated config exist.
- `wpa_supplicant` (`build_dep_packages: libnl`) ran through the sandbox:
  `libnl` was built in its own aarch64 sandbox, installed into the consumer's
  overlay, and both `wpa_supplicant` and `wpa_cli` came out as statically
  linked aarch64 ELF. The job was signed, indexed, and published through the
  normal worker path.
- A throwaway work tree with no cached `libnl` forced a fresh recursive
  dependency build; it succeeded, the consumer linked against the staged
  dependency, and no sandbox state dirs were left behind.
- Overlay usr-merge seeding was validated by unit tests and by installing a
  synthetic `.feather` that writes through `/sbin` and `/lib`: files landed
  under `usr/` and the overlay kept the relative symlinks.
- A synthetic dependency with a `pre-install.sh` hook confirmed the hook runs
  inside the sandbox: it wrote to the overlay (the consumer build saw the
  file) and its attempt to write a host path left no host file.
- Rootfs verification still matched both digests after the sandbox builds.
- `lvm2` (`build_dep_packages: util-linux`) and an earlier `wpa_supplicant`
  were validated through the jail before sandbox dependency staging landed;
  the jail remains the fallback for non-arch flavors.
- Build-time distro installs were removed from the sandbox. It reads the
  rootfs feather DB (lower plus overlay upper), skips every package name or
  capability already present, and installs only the delta with the rootfs's
  own `ftr` and `feather.conf` in the same overlay. No `pacman`/`apk`/`apt`
  invocation remains on the build path. The signed `build-deps` channel and
  recipe tree were removed on 2026-12-01; dependencies are ordinary packages
  from the one per-arch repository.
- The minimal public rootfs `peacock-build/20261201-5` and its `smoke-build`
  dependency-staging proof are recorded in
  `peacockos-build-environment.md` section 21.1. An earlier `zlib` sandbox
  build over `20261201-3` established the same property.
- A final `peacock-splash` sandbox build after deploying the updated binary
  confirmed the sandbox path still works.
- Final review narrowed the writable bind from the whole host work tree to
  `<work>/build`. A synthetic `bind-probe` package confirmed that `/work`
  contains only its own build dir (`bind-probe-1.0-x86_64`): `rootfs`,
  `packages`, `sandbox`, `logs`, and `distro-cache` are absent, and no
  write-through reached the host. The per-build sandbox state dir was empty
  after the build.
- The cross-build `ARCH` fix (`buildPlan.TargetArch`) was validated by
  building `peacock-init` for aarch64 with `use_qemu=false` against the
  x86_64 rootfs. The build log reported `ARCH=arm64` and `GOARCH=arm64`, and
  the packaged `files/sbin/peacock-init` is a statically linked ELF64 AArch64
  executable. Before the fix the env inherited the host chroot arch.
- The deployed binary (SHA-256 `c9a820a3…`) contains both the narrowed bind
  and the `ARCH` fix. A direct sandbox `wpa_supplicant` build with the
  bind-only binary (`50ec60d6…`) completed (artifact `9cff889f…`) and left no
  sandbox state behind. Full `peacock rootfs verify --full` still matches both digests
  (`244b4035…`, `80374cf8…`) after these builds.

Rollout order:

1. Deploy the new `peacock` binary and both rootfs artifacts alongside the
   existing jail (no behavior change until the worker is flipped).
2. Route `arch` feather builds (including `build_dep_packages`) through
   `peacock build-packages --sandbox`; keep `feather-jail` for non-arch
   flavors and native producers.
3. Validate representative jobs end-to-end (build, sign, index, publish),
   including a dependency-bearing port. Done: `peacock-splash` (sandbox,
   cross), `peacock-fb-logger` (sandbox, qemu), `lvm2` (jail before sandbox
   dep staging), and `wpa_supplicant` (sandbox with `libnl`).
4. Remove the jail path once the remaining flavors and native producers are
   supported and hardened.
5. Roll back by setting `PKGD_SANDBOX=0` and restarting the worker; the
   chroots and jail remain provisioned until step 4.

## 6. Open work

- PeacockOS base-layer rootfs to replace the Arch runtime base.
- Native Alpine/Arch producers and their signing/publishing path; Alpine and
  Debian also need sandbox rootfs artifacts plus `apk` / `apt`+`dpkg`
  package-manager adapters before leaving the legacy chroot.
- Tarball rootfs format (`format = "tarball"`) for distribution; the current
  format is a directory tree plus manifest.
- Network policy: proxy allowlist or per-build netns; document residual
  exfiltration risk until then.
- Per-build `/work` roots to remove cross-build interference.
- Deeper worker integration coverage for sandbox dependency staging, in
  addition to the unit tests for rootfs resolution, dependency-manifest
  resolution, usr-merge seeding, and the unstaged-dependency guard.
