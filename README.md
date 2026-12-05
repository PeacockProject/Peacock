# Peacock

The Peacock CLI: a Go tool that builds PeacockOS from a `peacock-ports/` tree.

PeacockOS is the **base layer**. It owns the root filesystem (`LABEL=ROOT`),
the kernel, firmware, init (`peacock-init`, PID 1), the persistent `/apps`,
`/compat`, and `/data` trees, and base configuration under `/etc/peacock`.
A conventional distro (Arch,
Debian, Alpine, Fedora, Void, Kali, openSUSE, ...) is installed as a *flavor*
under `/flavors/<flavor>` and entered as a namespaced guest by `peacock-init`.
The base provides the boot chain and supervision; the flavor provides the
service manager, desktop, and distro userland.

The CLI builds the base and its boot artifacts: it compiles ports in a distro
chroot, builds the initramfs via `peacock-mkinitfs`, assembles the base rootfs
with the active flavor under `/flavors/<flavor>`, and writes a per-device disk
image plus `boot.img`. The flash-set path (used by the builder GUI) adds the
bootloader and PRP recovery images (`mk` chainloader, `lk2nd`).
`peacock build-packages` produces standalone `.feather` packages for the base
layer, `peacock build-native` turns a port into a package for a target
flavor's own package manager (pacman/apk/apt/dnf/zypper/xbps), and
`peacock bootstrap-flavor` produces the prebuilt distro rootfs for
builder/assemble flows. The on-device installer uses the flavor's signed
`install.toml` blueprint instead.

This is the build front-end for the wider PeacockOS project. It is not the
on-device package manager (that's [feather](../feather/) — `ftr`); it is not
the initramfs builder (that's [peacock-mkinitfs](../peacock-mkinitfs/)); it is
not the package source (that's [peacock-ports](../peacock-ports/)). Peacock
orchestrates all of them.

The repo also ships two Wails front-ends: `cmd/peacock-builder` (desktop
build/flash GUI over `internal/pipeline`) and `cmd/peacock-installer` (the
live-ISO install-to-disk GUI over `internal/installer`).

## How it fits in

```
  peacock-ports/         manifests: base/, device/, compat/, flavors/, blueprints/
        │
        ▼
  Peacock (this repo)    build-packages → .feather archives
        │                build-native → .pkg.tar.zst/.apk/.deb/.rpm/.xbps
        │                bootstrap-flavor → flavor-<name>-base rootfs
        │                build → base rootfs + /flavors/<flavor> + disk image
        ├──► peacock-mkinitfs      builds /init + cpio.gz (hands off to peacock-init)
        ├──► MinKernel / lk2nd     device-side bootloader staging
        ▼
   boot.img + <device>.img ─────► fastboot stage / flash → device
                                                              │
                                                              ▼
                                                          peacock-init (PID 1)
                                                          mounts base trees,
                                                          enters /flavors/<active>
                                                              │
                                                              ▼
                                                          flavor's own init,
                                                          service manager, desktop

  PRP (on-device installer) ──► ftr install peacock-base + device-<name> at /
                                flavor install blueprint → /flavors/<name>
```

Sibling repos under `PeacockProject/`:

- **[peacock-ports](../peacock-ports/)** — `package.toml` manifests for every
  base-layer package, device port, compat shim, and flavor marker, plus the
  per-flavor install/OOBE blueprints. See `peacock-ports/SCHEMA.md`.
- **[peacock-mkinitfs](../peacock-mkinitfs/)** — standalone CLI that builds the
  initramfs `cpio.gz`. Invoked by `peacock build` via `exec.Command`. It is
  build-time only: at boot `/init.sh` mounts the base root and `switch_root`s
  to `/sbin/init`, i.e. `peacock-init`. It does not launch the flavor itself.
- **[feather](../feather/)** — `ftr`, the on-device package manager for the
  Peacock base layer (`layout = "system"` at `/`), user apps (`/apps`),
  compat shims (`/compat`), and per-app state (`/data`). Flavors use their
  own distro package manager.
- **MinKernel** — MTK chainloader (`mk`) that stages the real kernel from a
  recovery boot.img. Built via `peacock-ports/device/minkernel-<device>/`.
- **lk2nd_peacock** — Qualcomm secondary bootloader fork. Built via
  `peacock-ports/device/lk2nd-<soc>/`; one image auto-detects the devices on
  that SoC.
- **PRP** — Peacock Recovery Partition. A minimal recovery rootfs used to
  stage kernels, debug failed boots, and read `ramoops`. It also carries the
  on-device installer (`prp-install`), which installs `peacock-base` +
  `device-<name>` at `/` with ftr, then runs the selected flavor's signed
  `install.toml` blueprint to lay its rootfs down under `/flavors/<name>`.

The base/flavor model and install layouts are documented in
`peacock-ports/SCHEMA.md`; the on-device install and first-boot OOBE stages are
documented in `peacock-ports/blueprints/SCHEMA.md`. `BACKLOG.md` tracks the
remaining migration work.

## Quick start

Host prerequisites (Arch is the primary host; Debian and Alpine build paths
exist but are newer):

- Go 1.25+ (see `go.mod`)
- `pacman`, `pacstrap`, `arch-install-scripts`
- `mkbootimg`, `cpio`, `mtools`, `dosfstools`, `e2fsprogs`
- `qemu-user-static-binfmt` for cross-arch ports
- Passwordless `sudo` (used by chroot + loop-device steps; tracked as
  tech-debt in `BACKLOG.md`)
- `fastboot` on the host for staging / flashing

`peacock doctor` audits the host for these prerequisites and exits non-zero
when a required tool is missing or broken:

```sh
git clone --recurse-submodules \
  https://github.com/PeacockProject/Peacock.git
cd Peacock
go build -o peacock ./cmd/peacock

./peacock doctor                  # read-only host audit
./peacock init                    # choose the work directory
./peacock build --device oppo-a16 --init openrc

# Or rebuild one port end-to-end and stop.
./peacock build-packages --device oppo-a16 -p linux-oppo-a16

# Build a port for a flavor's own package manager (here: Alpine aarch64).
./peacock build-native --flavor alpine --arch aarch64 \
  --keep-recipe peacock-sddm-theme-peacock-phone

# Bootstrap a distro flavor rootfs for builder/assemble flows.
./peacock bootstrap-flavor --flavor arch --arch aarch64 --out /tmp/arch-rootfs
```

Build outputs land in the work directory selected by `peacock init` (default
`~/.local/var/peacock`). `peacock build` writes the disk image to
`<workdir>/<device>.img`, plus `<workdir>/boot.img` when the device profile
requests an Android boot image. `build-packages` writes `.feather` archives to
`<workdir>/packages/<arch>/`. `build-native` writes native packages to
`<workdir>/native-packages/<flavor>/<arch>/`; it runs the port's phases in a
rootfs made from the flavor's pinned `install.toml` archive, then generates
and runs that distro's recipe. The bootloader and PRP recovery images are built
by the flash-set path used by the builder GUI.

`peacock-ports/tools/pack-flavor-base.sh` wraps `bootstrap-flavor` into a
`flavor-<name>-base` feather for ftr/assemble flows. The on-device installer
uses the flavor's `install.toml` blueprint instead: it fetches the mirrored
rootfs tarball, verifies its digest, and extracts it under `/flavors/<name>`.

For non-Arch build flavors: `peacock build --flavor debian --device oppo-a16`
uses `debootstrap`; `--flavor alpine` uses `apk`. These paths are real but
newer than the Arch path; expect rougher edges.

## Project layout

```
Peacock/
├── cmd/
│   ├── peacock/           CLI: build, build-packages, bootstrap-flavor, chroot,
│   │                      doctor, init
│   ├── peacock-builder/   Wails desktop builder/flash GUI
│   └── peacock-installer/ Wails live-ISO install-to-disk GUI
├── internal/
│   ├── builder/           chroot orchestration, port builds, image assembly
│   ├── pipeline/          build pipeline: setup → packages → initramfs →
│   │                      rootfs (base + flavor) → image
│   ├── installer/         live-ISO install-to-disk pipeline
│   ├── manifest/          package.toml parser + ResolvedLayout / ResolvedPrefix
│   ├── ports/             peacock-ports discovery, auto-clone, flash-set
│   ├── toolchain/         cross-toolchain resolution via toolchains.toml
│   ├── pacman/ apt/ apk/  per-flavor distro bootstrap + package helpers
│   ├── feather/           wrapper around `ftr`
│   ├── host/              host-prereq probes + host chroots
│   ├── image/             boot.img + disk-image assembly
│   ├── chroot/ runner/    low-level mount/exec helpers
│   ├── userland/          rootfs config (desktop, init system, users)
│   └── guidto/            JSON DTOs shared by the two GUIs
├── pkg/buildconfig/       pipeline config shared by the CLI and GUIs
├── peacock-ports/         git submodule; auto-cloned by ports.Ensure when absent
├── tools/                 qemu helpers for rootfs smoke tests
├── assets/                baked-in images (conspiracy.png)
├── task.md                per-device porting checklist
└── BACKLOG.md             cross-repo improvement backlog
```

## Where to go next

- **Porting a new device** —
  [`peacock-ports/docs/adding-a-device.md`](../peacock-ports/docs/adding-a-device.md).
- **Manifest schema reference** — `peacock-ports/SCHEMA.md`.
- **Install/OOBE blueprint schema** — `peacock-ports/blueprints/SCHEMA.md`.
- **Per-port porting checklist** — `task.md` (this repo).
- **Cross-repo improvement backlog** — `BACKLOG.md` (this repo).
- **On-device package manager design** —
  [`feather/README.md`](../feather/README.md).
- **Initramfs build pipeline** —
  [`peacock-mkinitfs/README.md`](../peacock-mkinitfs/README.md).
- **Recovery / on-device installer** — [`PRP/README.md`](../PRP/README.md).

## License

TODO. No `LICENSE` file ships in this repo today; treat the source as
all-rights-reserved until the project picks a license (most likely GPL-3.0 to
match feather).

## Contributing

TODO. No `CONTRIBUTING.md` yet. Until one lands:

- Commits use a `<area>: <subject>` prefix (`peacock:`, `docs:`, `tools:`).
- Don't push to `master` directly while the project is pre-release; open a
  PR and tag the maintainer.
- `gofmt`, `go vet`, `go test ./...` should all pass.
- Cross-repo changes (peacock-ports schema bumps, feather surface changes)
  should land coordinated commits in each repo.
