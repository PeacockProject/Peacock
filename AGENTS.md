# AGENTS.md

This file is for people and coding agents working in the **Peacock** repository,
the Go build front-end for PeacockOS. It also explains the sibling repos well
enough to keep changes in the correct place and to stop a task from drifting
into an unrelated rewrite.

## Read first

The public docs are the quickest orientation:

- [Architecture](https://wiki.peacockos.org/architecture)
- [Storage and boot files](https://wiki.peacockos.org/architecture/storage)
- [Packages, mirrors and blueprints](https://wiki.peacockos.org/architecture/packages)
- [Port a phone](https://wiki.peacockos.org/porting)
- [Build packages and iterate on the kernel](https://wiki.peacockos.org/porting/build)
- [Test an unpublished port over USB](https://wiki.peacockos.org/porting/development)

Repo-local references:

- `README.md` — scope, build commands, project layout.
- `BACKLOG.md` — cross-repo work still in flight. Check it before assuming
  something is implemented.
- `peacock-ports/SCHEMA.md` — canonical `package.toml` contract (also in the
  sibling `../peacock-ports` checkout).
- `peacock-ports/blueprints/SCHEMA.md` — install/OOBE blueprint schema.
- `peacock-ports/docs/adding-a-device.md` — porting background and examples.
- `feather/README.md` — the on-device package manager.

Where docs disagree, trust in this order:

1. Explicit maintainer decisions recorded in this file (including deprecations).
2. Current source and tests, plus the README/SCHEMA contracts.
3. The wiki's `/porting`, `/architecture`, and `/architecture/packages` pages.
4. Repo docs and design records.

Some `docs/design/` files are proposals or historical; read their `Status:`
line. Older notes may still show a `build-packages` loop instead of the current
`peacock port` workflow. The checked-out `peacock` binary and some help text
can also predate the source; rebuild `./peacock` before relying on `--help`.

Ignore the old "Arch Linux-based" wording in the root command help. Arch is
one flavor and the primary build host, not the definition of PeacockOS.

## What PeacockOS is

Keep these invariants in mind before changing anything:

- **Base layer (L1).** PeacockOS owns the root filesystem (`LABEL=ROOT`):
  kernel, firmware, base userland, `peacock-init` (PID 1), `/etc/peacock`,
  `/data`, and `/flavors/<flavor>`.
- **Flavor (L2).** A conventional distro (Arch, Debian, Alpine, Fedora, Kali,
  openSUSE, Void) installed under `/flavors/<flavor>` with its own init,
  userspace, and package manager. `peacock-init` enters it as a namespaced
  guest. The base kernel is shared.
- **Boot chain.** Factory bootloader → MinKernel → menu/fastboot → PRP recovery
  (`prp-install`) or normal boot (extlinux → kernel + initramfs →
  `peacock-init` → flavor init).
- **Storage.** The factory `boot` partition holds MinKernel, not the installed
  Linux `/boot`. The installer creates a nested GPT inside a data partition
  with `peacock_boot` (ext2, label `BOOT`) and `peacock_root` (ext4, label
  `ROOT`). Never format firmware or calibration partitions.
- **Package ownership.** `ftr` installs the base layer. Each flavor's native
  package manager owns its own tree. PRP installs `peacock-base` and
  `device-<port>` with `ftr`, then the flavor blueprint lays down
  `/flavors/<flavor>`.

## Deprecated paths

`/apps` and `/compat` are **deprecated**. Legacy support still exists: `ftr`
still parses the `app` and `compat` layouts, and runtime/install code may still
create or bind those trees. Do not add packages, features, or documentation
that rely on them. Base packages should use `layout = "system"` or `"meta"`;
distribution software belongs to the flavor's package manager. Do not delete
the remaining compatibility code as a drive-by change; remove it only as part
of a coordinated migration.

Several current docs still describe the shared trees as active: the feather
README, `peacock-ports/SCHEMA.md` examples, and parts of the wiki architecture
pages. Treat those passages as legacy until they are updated. `/data` is not
covered by this deprecation.

## Repository map

PeacockOS is split across repos. Put a change in the layer that owns it, not in
this repo because it is convenient.

| Changing... | Repository |
| --- | --- |
| Build front-end, sandbox/chroot builds, package and image orchestration, port CLI | **Peacock** (this repo) |
| `package.toml`, `device.toml`, `status.toml`, blueprints, toolchains, build harness | **peacock-ports** |
| On-device base package manager `ftr`, `ftr-agent`, `peacock-install` | **feather** |
| Initramfs builder (`/init`, cpio) | **peacock-mkinitfs** |
| Recovery image, `prp-install`, PRP config, on-device installer | **PRP** |
| MediaTek/Qualcomm chainloaders and board profiles | **MinKernel**, **lk2nd_peacock** |
| Public site and generated device data | **peacock-site** (data comes from `status.toml`) |

Notes:

- This repo contains no device manifests, no ftr implementation, and no
  bootloader source. Do not copy those in.
- `peacock-ports` is a git submodule here, but port work normally uses a
  sibling checkout selected by `PEACOCK_PORTS_DIR`. `peacock port init` expects
  `MinKernel` and `PRP` checkouts next to the `peacock-ports` checkout. Do not
  bump the submodule pointer as a side effect of another change.
- Schema changes cross repo boundaries. Land coordinated commits and update
  every consumer (Peacock CLI, feather, PRP/OOBE where affected) and the SCHEMA
  docs. Keep schema changes back-compatible unless the change is deliberate and
  coordinated.

## Peacock CLI

Go 1.25+ (see `go.mod`). The primary build host is Arch; Debian and Alpine build
paths exist. `peacock doctor` audits host prerequisites. The CLI may invoke
passwordless `sudo` for chroot and loop-device work (tracked tech debt), and the
sandbox path needs working user namespaces.

```sh
git clone --recurse-submodules https://github.com/PeacockProject/Peacock.git
cd Peacock
go build -o peacock ./cmd/peacock
./peacock doctor
./peacock init
```

`peacock init` selects the work directory (default `~/.local/var/peacock`).

Commands and what they are for:

| Command | Purpose |
| --- | --- |
| `peacock build` | Full system image (`<workdir>/<device>.img`, plus `boot.img` when configured). It does **not** build the bootloader or PRP recovery; the GUI flash-set path builds those separately. |
| `peacock build-packages` | General package builds. Writes `.feather` archives to `<workdir>/packages/<arch>/`. |
| `peacock port build` | Development workflow: rebuild named packages, sign a local development set, report MK/PRP image paths. |
| `peacock build-native` | Build a port for a flavor's own package manager (`.pkg.tar.zst`, `.apk`, `.deb`, `.rpm`, `.xbps`). |
| `peacock bootstrap-flavor` | Build a flavor rootfs for builder/assemble flows. Not what the on-device installer consumes. |
| `peacock rootfs` | Prepare and verify the normalized build rootfs for the Bubblewrap sandbox (`build`, `prepare`, `show`, `sign`, `verify`, `keygen`). |
| `peacock port check/init/test/logs` | Device-port workflow helpers. |
| `peacock chroot` | Enter the build chroot. |

Ports tree discovery order is `$PEACOCK_PORTS_DIR`, `./peacock-ports`,
`<workdir>/peacock-ports`, then executable-relative fallbacks; `Ensure` can
auto-clone. In a porting workspace, clone it explicitly and export
`PEACOCK_PORTS_DIR`.

Outputs to know:

- `<workdir>/packages/<arch>/*.feather` — base/device packages.
- `<workdir>/native-packages/<flavor>/<arch>/` — native flavor packages.
- `<workdir>/<device>.img`, `<workdir>/boot.img` — full system image.
- `<workdir>/ports/<port>/work/packages/<arch>/`, `shared/<arch>/`, `port.pub`
  — development port workspace. MK/PRP images are staged under
  `stage/usr/share/peacock/{bootloaders,recovery}/`.
- A `.feather` archive is a package, never a fastboot image. Use the staged
  `.img` for flashing.

`peacock build` is image assembly. The porting inner loop is
`peacock port build`; it does not produce a system image. Do not run a full
image build just to test a kernel change.

Checks when changing Go code:

```sh
gofmt -w ...
go vet ./...
go test ./...
go build -o /tmp/peacock ./cmd/peacock
```

For GUI changes, `cmd/peacock-gui` is a Wails app. The frontend tests are
`node --test src/*.test.js` plus `npm run build` in
`cmd/peacock-gui/frontend`; see `.github/workflows/gui.yml` for the Go test set
and packaging flow.

## peacock-ports

The ports repo is manifests plus a shell build harness, blueprints, and tools.
It is not Go or C build logic. The layout:

```
base/<name>/package.toml         base packages, toolchains, flavor markers
device/<name>/package.toml       device-<name> dependency set
device/<name>/device.toml        build/flash parameters and quirks
device/<name>/status.toml        curated public support matrix (optional)
device/linux-<name>/             kernel package (normal + -prp)
device/minkernel-<name>/         MinKernel bootloader package
device/prp-<name>/               PRP recovery package
device/firmware-<name>/          firmware package (when required)
compat/<runtime>/package.toml    legacy /compat/<runtime> shims (deprecated)
flavors/<flavor>/aliases.toml    build-dep and native runtime dependency maps
blueprints/<flavor>/             install.toml, configure.toml, signed scripts
blueprints/catalog/              shared desktop/login catalog
lib/build/                       phase library (default, kernel, bootloader, ...)
tools/                           validation, publishing, CI helpers
toolchains.toml                  libc/arch cross-toolchain matrix
```

Read `peacock-ports/SCHEMA.md` before editing. Key rules:

- Every manifest has `[package]`, `[install]`, and `[build]`. `[install].layout`
  is mandatory: `system` lands at the base root `/`; `meta` installs no files.
  The legacy `app` (`/apps/<name>`) and `compat` (`/compat/<runtime>`) layouts
  are deprecated; do not add new packages using them. The old `peacock` layout
  is retired.
- `[build].type` selects the harness; per-port logic goes in `build.sh` phase
  functions (`prepare`, `build`, `check`, `package`). The shared library is
  `lib/build/default.sh` plus the type library.
- Every tool a recipe invokes must be declared. Base builds run in a feather
  rootfs sandbox; they do not run `pacman`, `apk`, or `apt` and must not depend
  silently on host tools.
- `libc` (`glibc` default or `musl`) selects the toolchain family from
  `toolchains.toml`.
- Linux ports build both the normal OS kernel (`linux-<id>`) and a slimmed
  recovery kernel (`linux-<id>-prp`) from one source tree, like
  `device/linux-xiaomi-ginkgo`. Set `kernel_config` and `prp_kernel_config`;
  stage the normal payload in `$pkgdir` and the PRP payload in `stage-prp/`;
  provide the `linux-prp` virtual. The harness packages the second tree as the
  `-prp` subpackage, which PRP uses through `KERNEL_PACKAGE` and
  `build_dep_packages`. Do not create a separate `linux-<id>-prp` port, and do
  not copy older single-kernel recipes.
- `device-<id>` depends on `linux-<id>` and `minkernel-<id>` (plus firmware
  when needed). Bootloader packages stay dependency-managed so the installed
  system can update them. PRP's `TARGET_NAME` and the PRP recipe must use the
  full port ID.
- `status.toml` is editorial data and must contain measured results, not
  inferred features. It must not carry build or flash geometry. It feeds the
  public site and wiki device pages.
- A complete phone port set is `device/<id>/`, `device/linux-<id>/`,
  `device/minkernel-<id>/`, and `device/prp-<id>/`. Legacy `lk2nd-*` ports exist
  only for historical devices such as Samsung jflte.

Validation from the ports checkout:

```sh
python3 tools/phase1-verify.py       # parse and validate every manifest/layout
python3 tools/verify-blueprints.py   # catalog and blueprint consistency
# tests/buildlib_test.sh and tools/test_*.py for harness/tooling changes
```

## Package management

There are three package paths. Do not mix them.

1. **feather (`ftr`) handles the base layer.** It is the on-device package
   manager for `layout = "system"` and `meta`; the legacy `app` and `compat`
   layouts remain only for compatibility (see "Deprecated paths"). Peacock
   builds `.feather` archives; `ftr` installs, upgrades, and removes them. The
   base rootfs is L1. `ftr` does not replace a flavor's package manager.
   - Commands: `ftr install`, `remove`, `sync`, `upgrade`, `search`, `info`,
     `list`, `files`, `flavor`, `index`, `key`.
   - `--root <path>` installs into a staged tree. `--allow-unsigned` is valid
     only for local `.feather` files, never for configured repositories.
   - Verify repository, index, and archive signatures and checksums. Never
     disable verification, skip a checksum, or add `--allow-unsigned` to get
     past a repository error.
   - `ftr-agent` (started by `peacock-init` in L1) and `peacock-install` (copied
     into each flavor) let a flavor user manage base packages through a fixed
     protocol. The flavor's own tree remains under its distro's control.
2. **Flavor native package managers own `/flavors/<flavor>`.** Each distro keeps
   its own package manager there. `peacock build-native` generates and runs that
   distro's recipe (`makepkg`, `abuild`, `dpkg-deb`, `rpmbuild`, `xbps-create`)
   against a rootfs from the flavor's blueprint. Local runs are for development;
   each distro's CI is the publisher and signer of record.
   `flavors/<flavor>/aliases.toml` maps build-dep aliases and native runtime
   names.
3. **Flavor setup uses signed blueprints.** `blueprints/<flavor>/install.toml`
   drives PRP's install into `/flavors/<flavor>`;
   `blueprints/<flavor>/configure.toml` drives first-boot OOBE configuration.
   The installer fetches the flavor rootfs archive, verifies its digest,
   extracts it, and runs signed scripts. `peacock bootstrap-flavor` is for
   builder/assemble workflows, not the on-device installer. The `native` and
   `mobile` stages configure that flavor's native repository and mobile
   helpers. Blueprint and script signatures are verified; never bypass them.

Development overrides (`peacock port build` plus `peacock port test`) are for
unpublished packages. They require a matching development PRP build, a matching
Peacock GUI, the same workspace and user, and the per-port public key. Public
recovery does not accept an arbitrary workstation key. Only the public key
(`ports/<port>/port.pub`) belongs on the phone. Keep the private key in the
work directory and out of source control, logs, release artifacts, and support
requests.

## Porting a device

All new phone ports use **MinKernel**, for MediaTek and Qualcomm alike. Do not
add new lk2nd targets. A port needs real hardware and a tested way back to the
factory bootloader.

### Required order

Bring up and land a port in this order:

1. **Get PRP working with a kernel.** Bring up the recovery stack on the device
   first: a kernel in PRP (the recovery kernel that becomes the
   `linux-<id>-prp` subpackage), recovery userspace, display and touch, USB,
   logs, `prp-targets`, and at least one download path. Working recovery is the
   debugging channel for everything that follows.
2. **Get MinKernel working with a kernel.** Bring up the bootloader next:
   stage0 boot-image geometry, storage access, boot search, menu input, USB
   fastboot, and loading the recovery and kernel paths.
3. **Write the relevant peacock-ports packages.** Turn the proven setup into
   reproducible recipes and board configurations: the `device`, `linux`,
   `minkernel`, and `prp` ports for this device, plus
   `MinKernel/devices/<id>/profile.mk`,
   `MinKernel/devices/layouts/<id>.env`, and `PRP/configs/<id>.env`.
4. **Commit to all three repos, or open pull requests.** A complete port is a
   coordinated change in **PRP**, **MinKernel**, and **peacock-ports**. If you
   are not part of the PeacockProject organization, open a pull request in each
   repository instead of pushing. A port that exists only in local checkouts or
   only in one repo is not finished.
5. **Optional: start porting the device into mainline Linux.** If the board is
   not already supported upstream, work on mainline device tree and driver
   support as a follow-up. Keep Peacock-specific boot glue, layout, and
   packaging out of the mainline series; do not block the PeacockOS port on
   upstream acceptance.

The wiki's `/porting` pages have most of the detailed boundary checks, but this
file is the ordering authority. A generated `peacock port init` draft is
scaffolding, not a substitute for bring-up on hardware.

### Before stage 1

- **Gather evidence first.** Record the exact variant, codename, SoC,
  architecture, bootloader unlock state, USB identities in each mode, storage
  type, partition names and sizes, slot behavior, and stock boot image header.
  Keep clean factory boot/recovery images and a restore path off the phone.
  Preserve calibration and firmware partitions. Use read-only evidence and
  compare it with stock images. These details vary by hardware revision.
- **Pick a reference with the same SoC.** Daisy is MSM8953, ginkgo is SM6125,
  A16 is MT6765. A vendor match is not enough. For a new SoC, implement and
  validate early platform support first; a copied profile cannot supply missing
  clock, memory, storage, USB, or reset support. Do not add speculative device
  ports.
- **Prepare a workspace.** Clone `Peacock`, `peacock-ports`, `MinKernel`, `PRP`,
  and `feather` side by side. Build the CLI and `ftr`, export
  `PEACOCK_PORTS_DIR`, run `peacock init`, then
  `peacock doctor --device <reference>`.

### Stage 1: PRP with a kernel

Bring up the recovery stack before the chainloader. Validate the recovery boot
image layout, appended versus separate DTB, decompressor and ramdisk limits,
kernel modules, ramdisk contents, display/touch, USB recovery session, clock,
network, logs, and `prp-targets`. Confirm the recovery target and its maximum
size against the board partition map before enabling writes; never borrow
another phone's partition commands. Local/manual builds and staging are
expected at this point. Keep the working recovery image and the exact path that
produced it as the reference for packaging.

#### Recovery drivers and firmware

Design PRP to boot and bring up storage, USB, display, touch, and networking
even after Android has been removed. Use stock recovery as a reference for
hardware dependencies and verify which ones PRP actually needs.

- **Kernel drivers.** Start with a minimal PRP config and build required
  drivers and their dependencies into the kernel (`=y`). A vendor GKI config
  or stock `modules.load.recovery` list alone does not justify copying the
  module set into PRP. If a driver must remain modular, document the specific
  build or probe constraint. Ship only the required modules and dependencies
  built against the PRP kernel in `linux-<id>-prp`. Load a module early only
  when a boot step requires it. Load other modules when their feature starts.
- **Shared firmware.** Identify the firmware and static configuration shared
  by each supported hardware revision. Stage the recovery subset under
  `/lib/firmware` in the initramfs from the same pinned, checksum-verified
  source as `firmware-<id>`. See `device/firmware-xiaomi-ginkgo` and
  `FIRMWARE_INCLUDE` in `PRP/configs/xiaomi-ginkgo.env`. Do not mount Android
  `super` or `vendor` at runtime to fetch these files. Keep any userspace
  helpers needed to initialize the hardware with the bundled files.
- **Per-device data.** For hardware initialization, read factory partitions
  such as `efs`, `nvdata`, or `persist` only for required data unique to that
  physical unit, such as Wi-Fi calibration or a factory MAC address. Verify
  the path on the target. Use read-only access, prevent journal replay, and
  unmount promptly. Never include one phone's factory data in a shared image
  or package.

Test with a recovery build that has no fallback to Android's firmware files.
Leave the phone's partitions intact. Measure the final recovery image including
footers and signing metadata against the partition limit. If it does not fit,
report the size breakdown and review the driver and firmware selection.

### Stage 2: MinKernel with a kernel

Bring up MinKernel against the working kernel. Compare the MK boot image header
and placement with the stock image, then validate reserved memory, load
addresses, partition capacity, storage reads, boot search, menu input, USB
fastboot, recovery loading, and normal kernel loading. Prove a read-only product
query distinguishes MK from factory fastboot. Confirm the recovery destination
and its capacity before enabling writes, and keep clean stock images for
restore.

### Stage 3: Packages, testing, and acceptance

Write the `peacock-ports` packages now that PRP and MinKernel are proven:

- `device/<id>/` with `device.toml`, `package.toml`, and measured
  `status.toml` results;
- `device/linux-<id>/` with the kernel source pin, normal and PRP configs,
  DTB selection, modules, and the two-pass build that emits both
  `linux-<id>` and the slimmed `linux-<id>-prp` subpackage;
- `device/firmware-<id>/` when firmware is required, with the shared files
  for PeacockOS and a verified subset bundled into PRP;
- `device/minkernel-<id>/` and `device/prp-<id>/`;
- `MinKernel/devices/<id>/profile.mk`,
  `MinKernel/devices/layouts/<id>.env`, and `PRP/configs/<id>.env`.

`peacock port init <vendor-codename> --from <same-soc-reference>` can scaffold
the files. It refuses to overwrite, copies the reference's Linux source and
checksum, and leaves `PORT_TODO` guards and no flash hooks. Review every
inherited value (source, checksum, SoC, slots, recovery area, calibration
paths, offsets) and remove each guard only after review. Set the PRP target and
recipe to the full port ID. The generator produces a draft, not a port.
The kernel port must follow the ginkgo dual-kernel pattern; a port that emits
only the normal kernel is incomplete.

Iterate with:

```sh
peacock port check <reference>
peacock port init <id> --from <reference>
peacock port check <id>
peacock port build linux-<id> --sandbox
peacock port build device-<id> --sandbox
peacock port build minkernel-<id> --source ./MinKernel --sandbox
peacock port build prp-<id> --sandbox
peacock port test <id>
peacock port logs <id>
```

`--source` accepts one package per command. `--with-deps` includes local
runtime dependencies. `--rebuild` reruns the recipe while keeping reusable
kernel objects; `--clean` resets the retained Kbuild tree. The kernel build
emits both archives; build it before PRP. Edit the local source checkout, not
the staging tree. The porting loop has no system-image step; `peacock build` is
image assembly, not port validation.

For unpublished packages, test through the development recovery flow: matching
development PRP and GUI, the same workspace and user, a valid per-port public
key, and the GUI's "Use this computer's signed development packages" option.
Public recovery rejects an arbitrary workstation key. After installation, test
features individually, confirm firmware and calibration survived, and verify
recovery plus factory restore.

`peacock port check` and `peacock port test` only check local manifests,
signatures, and metadata. They cannot prove the board boots or the flash layout
is safe. Keep the port experimental until recovery, installation, and factory
restore are repeatable. Populate `device/<id>/status.toml` only with measured
results. Before publishing, pin reproducible sources and checksums, audit
package hooks, remove local-key injection from release artifacts, and verify
the published device/MK/PRP recipes together.

## Guardrails

- Stay in the right repository and layer. A device bring-up should not start by
  redesigning the CLI; fix the missing boundary instead. Do not mix refactors
  into a port.
- Do not change the base/flavor model, the `peacock-init` contract, or the
  storage layout as incidental work. Those are cross-repo contracts.
- Never invent hardware values (offsets, partitions, GPIOs, clocks, checksums,
  source pins). Derive them from stock images or dumps, or leave a TODO.
- Never weaken or skip signature/checksum verification, and never use
  `--allow-unsigned` for a configured repository.
- Never commit private keys, tokens, work directories, logs, build artifacts,
  or local package sets. Only public keys belong on a device.
- Agents must not unlock bootloaders, format, wipe, or flash a phone. Produce
  artifacts and instructions; the human performs the hardware step unless they
  explicitly ask you to do it. Never suggest partition commands copied from
  another board.
- Never format firmware, calibration, or slot metadata. Preserve the ability to
  restore factory software.
- Do not claim a feature works because a package builds, a check passes, or a
  service enumerates. Hardware validation is required; record the exact variant
  and observed result.
- Do not hand-edit generated site/wiki status blocks. Edit `status.toml` and let
  the generator refresh them. `peacock-site` and the wiki are separate.
- Do not treat `docs/design/` or old checklists as current specifications when
  their status line or commands predate the implementation. Check the code and
  the SCHEMA.
- Do not use a flavor's package manager for the base, put base files in a
  flavor's tree, or build base recipes against host packages.
- Do not extend `/apps` or `/compat`, or add packages/features around the legacy
  `app` and `compat` layouts. Keep existing compatibility paths working until a
  coordinated migration removes them.
- Follow the required porting order: PRP with a kernel, MinKernel with a kernel,
  then the peacock-ports packages. A generated recipe, a passing check, or a
  built package is not a substitute for bring-up on hardware.
- A port is not finished until the coordinated changes are committed to PRP,
  MinKernel, and peacock-ports, or pull requests are open in all three.
- Do not use the normal OS kernel as the PRP kernel and do not add a separate
  `linux-<id>-prp` directory. Build both from the one `linux-<id>` port, with
  the PRP pass producing the slimmed `-prp` subpackage.

## Documentation to update

- Change to CLI behavior or commands: `README.md`, and the relevant wiki page
  (`/porting`, `/porting/build`, `/architecture`, ...).
- Change to manifest or blueprint fields: `peacock-ports/SCHEMA.md`,
  `peacock-ports/blueprints/SCHEMA.md`, plus the consumers.
- Change to a device port: `peacock-ports/device/<id>/status.toml` with measured
  results, and the porting notes if the procedure changed.
- Porting docs: if you edit them, align the order with this file (PRP →
  MinKernel → peacock-ports → coordinated commits/PRs; mainline is optional).
- Cross-repo work that is not finished: `Peacock/BACKLOG.md`. `task.md` is a
  working checklist, not a specification.
- Public device status: edit `peacock-ports/device/<id>/status.toml`;
  `peacock-site/scripts/gen-devices.py` generates the site and wiki status
  output from it. Do not edit the generated block by hand.

## Change checklist

- [ ] The change is in the correct repository and layer.
- [ ] `gofmt`, `go vet ./...`, and `go test ./...` pass for this repo.
- [ ] Manifest changes pass `python3 tools/phase1-verify.py`; blueprint/catalog
      changes pass `python3 tools/verify-blueprints.py`.
- [ ] Any coordinated changes in sibling repos are identified.
- [ ] Tests or checks cover the changed behavior.
- [ ] README/SCHEMA/wiki notes are updated when commands or contracts change.
- [ ] No hardware claim goes beyond measured results; `status.toml` matches the
      evidence.
- [ ] For a device port: the required order was followed (PRP → MinKernel →
      peacock-ports), and changes are committed or PR'd in all three repos;
      mainline work, if any, is a separate optional series.
- [ ] For a kernel port: both the normal and slimmed `-prp` subpackages build
      from one source tree (ginkgo pattern), and PRP uses the `-prp` package.
- [ ] For a device port, essential PRP drivers are built in. The port notes
      explain any required modules and when they load.
- [ ] For a device port, PRP bundles the required shared firmware and fits the
      recovery partition. Hardware initialization reads only unit-specific data
      from factory partitions and works without Android's `super` or `vendor`.
- [ ] No keys, logs, build outputs, work directories, or generated site data are
      staged.
