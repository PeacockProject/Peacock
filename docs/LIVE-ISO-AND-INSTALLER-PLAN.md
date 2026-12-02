# Plan: PeacockOS live ISO, a working installer, and (after that) custom bootloaders

## Context
PeacockOS installs on a **phone** (PRP recovery runs `prp-install`) but there is no way to install it
on a **PC**. Investigation changed the shape of this work in three ways worth stating up front:

1. **The installer's GUI is a mock.** The backlog marks `Phase 7+ peacock-installer` as done, and the
   **Go backend genuinely is** (`Peacock/internal/installer/`, ~2000 LOC: partition/format/copy/
   bootloader/user/system, all real shell-outs). But the **UI never calls it** — so an ISO built
   today would boot into an animation that installs nothing. This is Phase 0.
2. **Flavors have no kernel, and must never have one.** Verified: the Debian and Fedora flavor
   tarballs ship an **empty `/boot` and no `/lib/modules`**. Per the user's rule, that is also the
   intended design — *PeacockOS owns the kernel, flavors are purely the user's choice of userland.*
3. **The builder has never produced a bootable x86_64 image.** It makes a partitioned `.img` (GPT,
   ext2 boot + ext4 root) but installs **no bootloader at all** — `build.go`'s own help text claims
   "4. Installing the bootloader", which never happens. GRUB is supplied at *run* time by
   `run-qemu.sh`'s throwaway rescue ISO.

**Outcome:** `peacockos-live-x86_64.iso` boots on a PC or in QEMU into an XFCE live desktop, runs a
**real** installer, and lays down a PeacockOS (base + device + chosen flavor) that first-boots into
the existing OOBE.

## Decisions (user)
- **One ISO, bootstrap any flavor.** The ISO is not the installed system. The installer picks a
  flavor and lays down `peacock-base` + `device-pc-x86_64` + the flavor's `install.toml` from
  genmirror — the same path `prp-install` uses on the phone. Reuses the 7 published flavors instead
  of hosting a ~2 GB ISO per flavor on the (flaky-USB) mirror.
- **x86_64 only.** Phones are covered by PRP. The installer's layout autodetect is x86-only today
  and ARM bootloader layouts are unimplemented.
- **DE: XFCE on X11.** The installer is a Wails app = CGO + GTK3 + **WebKit2GTK**, so a console
  image cannot work. X11 avoids Wayland webview failure modes; XFCE keeps the ISO ~1 GB, is already
  a known-good option in the flavor blueprints, and gives a real "try before install" desktop.
- **Kernel ownership.** The kernel comes from the **device layer**, never the flavor.

---

## Phase 0 — wire the installer GUI to its backend
Without this nothing else matters. Concrete breaks found:
- `InstallFlow.jsx:24-28` hard-codes a fake disk list; `:71` runs the simulated `installScript`.
  The built bundle has **zero** occurrences of `StartInstall`/`ListDisks`/`GetLog`.
- **Root cause:** `cmd/peacock-installer/frontend/src/{InstallFlow,Run,shared}.jsx` are **symlinks
  into the builder tree** and `vite.config.js` has `preserveSymlinks` OFF, so their `./api.js`
  resolves to the *builder's* api.js — never the installer's, the only file defining `StartInstall`.
- `installer.Progress` has no JSON tags → Wails emits `{"Phase","Percent"}`, `Run.jsx:129` reads
  `p.phase`/`p.percent`. Also `Percent` is per-phase while `Run.jsx` treats it as overall.
- `Run.jsx:153` calls `GetLog()`, which exists in the builder (`logbuf.go:56`) but **not** in the
  installer binary.
Fix the api.js resolution (stop sharing via symlink, or make the shared components take their API
as props/context), add JSON tags, add a log buffer + `GetLog` binding to the installer.

## Phase 1 — the kernel/device layer for PCs
    device-pc-x86_64  depends = [linux-pc-x86_64, firmware-linux, grub-x86_64]
mirroring ARM's `device-xiaomi-daisy → linux-xiaomi-daisy + firmware-xiaomi-daisy + lk2nd`. GRUB
must land **in the target** because `installer/bootloader.go` runs `chroot <target> grub-install`.
Name the kernel `/boot/vmlinuz-*`: `bootloader.go:143` hard-fails on a rootfs whose kernel is a bare
`vmlinuz` (Arch style), and `grub-mkconfig`'s `10_linux` scans for that pattern too — **verify this
in the target chroot early**, it is the most likely silent failure.
Publish so `ftr info device-pc-x86_64` resolves (the install gate aborts loudly otherwise).
*Rejected:* per-flavor `apt install linux-image-amd64` stages. *Legacy not to copy:* the builder's
`qemu-x86_64` path pacman-installs `linux`+`mkinitcpio` into the **flavor** and boots
`/flavors/arch/boot/vmlinuz-linux` — predates the kernel-ownership rule.

## Phase 2 — the live root
Build with the existing pipeline, reusing `bootstrap-flavor` (`pipeline/flavor.go`) for an x86_64
rootfs with XFCE + webkit2gtk + shadow/e2fsprogs/dosfstools/rsync/parted + the installer binary.
The live tree must satisfy what the installer already assumes:
- mounted at **`/run/live`** and **one filesystem** (`copy.go` rsyncs with `-x`), and
  `boot=live` on the kernel cmdline — `disks.go:207` needs it to exclude the USB from install
  targets, and `root_check.go:56` refuses to start without `/run/live`.
- autologin to a **root** session (the installer refuses non-root) + an XDG autostart entry.
**`peacock-installer` has no build path today** — no Makefile, no `wails build` invocation anywhere.
Phase 2 must add one (mirror `cmd/peacock-builder/Makefile`) and stage the binary into the live root.
Deliberately a plain flavor rootfs, **not** a Peacock base+flavor guest: `peacock-init` expects a
read-write `LABEL=ROOT`, and a read-only ISO root is outside its model.

## Phase 3 — ISO assembly (`peacock build-iso`)
- Add `xorriso`/`libisoburn`, `squashfs-tools`, `dosfstools`, `mtools`, `grub` to
  `internal/builder/image_chroot.go:134 installImageTools` — the image-build chroot already owns
  this class of tooling, so the host needs nothing new. Add matching `peacock doctor` probes
  (`GroupBootloader` currently means ARM `arm-none-eabi-*` only).
- `mksquashfs` the live root → `/live/filesystem.squashfs`.
- **A live init does not exist anywhere** — neither `peacock-mkinitfs` nor `PRP/scripts/build-initramfs.sh`
  understands `boot=live`, ISO9660 detection, squashfs loop-mount or overlayfs. This is new code
  (busybox + `losetup`/`blkid` are already in `peacock-mkinitfs`'s toolset, so extend that).
- Hybrid UEFI+BIOS via `xorriso`: BIOS needs a `grub-i386-pc` core + `isohdpfx`; UEFI needs an ESP
  FAT image with `/EFI/BOOT/BOOTX64.EFI` (`grub-mkimage --format=x86_64-efi` + `mmd`/`mcopy`).
  **Start from `run-qemu.sh:78-104`** — its GRUB config shape works, including the
  `gfxpayload` → sysfb → simpledrm framebuffer trick.
- New phase-5 branch in `internal/pipeline/image.go:21 runImageAssemblyPhase`, which already forks on
  `dev.Boot.GenerateBootImg`; a `live-iso-x86_64` device port makes it appear in the CLI + GUI picker.

## Phase 4 — installer: flavor step + bootstrap install
- **UI:** add a Flavor step to `InstallFlow.jsx`, fed by the genmirror blueprint index — reuse the
  same verified fetch the PRP wizard uses (`bp_fetch_flavors`) so new flavors need no rebuild.
- **Backend:** `CopyLiveRootfs` is the copy-live model and is NOT what we want (keep it for a future
  offline mode). Add a bootstrap path mirroring `prp-install`: partition/format (existing) →
  `ftr install --root <target>` `peacock-base` + `device-pc-x86_64` → run the flavor's
  `install.toml` via `peacock-oobe --apply --kind install` → flavor-ready glue → write
  `active-flavor` **and `blueprints-base`** (the file whose absence caused the empty-OOBE bug) →
  `bootloader.go`. The installer today has no `/peacock`, `/flavors` or `active-flavor` handling.
- Leave the OOBE alone; first boot reuses the phone's flow.

## Phase 5 — verification (see below), then clean up the legacy x86 path
Once the ISO installs correctly, retire the `qemu-x86_64` kernel-in-flavor pattern so there is one
kernel story.

## Phase 6 — custom bootloaders (AFTER a working live ISO)
Deferred by the user until the ISO is solid. Scope to settle then, not now:
- **ARM:** the existing `lk2nd_peacock` / MinKernel forks — branding, boot-time UX, recovery entry.
- **x86:** whether to ship a themed GRUB or a Peacock-branded EFI boot manager, and whether the base
  should own boot entries directly (which fits "the base is what boots") rather than delegating to
  a distro `grub-mkconfig`.
- Secure Boot / shim is the open question that decides how far this can go on retail PCs.

---

## Critical files
- `Peacock/cmd/peacock-installer/` (frontend wiring, `wails.json`, new Makefile) +
  `Peacock/cmd/peacock-builder/frontend/src/{InstallFlow,Run}.jsx` — Phase 0 + the Flavor step
- `peacock-ports/device/pc-x86_64/` + a `linux-pc-x86_64` (and `grub-x86_64`) port — Phase 1
- `Peacock/internal/builder/image_chroot.go` (`installImageTools`) + `internal/host/probe.go` — Phase 3
- `Peacock/internal/pipeline/image.go` (+ new `iso.go`) and `Peacock/cmd/peacock/` — Phase 3
- `peacock-mkinitfs/` — extend for `boot=live` + squashfs + overlayfs
- `Peacock/internal/installer/{pipeline.go,bootloader.go}` — Phase 4 bootstrap path
- `peacock-ports/device/qemu-x86_64/run-qemu.sh` — working GRUB/framebuffer reference to copy
- `PRP/initramfs/rootfs/usr/bin/prp-install` — **reference to mirror, do not modify**

## Verification
1. `go test ./internal/installer/...` still passes; the built installer bundle now contains
   `StartInstall`/`ListDisks` (the Phase-0 regression test: grep the bundle).
2. `peacock build-iso` produces an ISO; `xorriso -indev … -report_el_torito` shows **both** an EFI
   and a BIOS boot record.
3. Boot in QEMU under **both** BIOS/SeaBIOS and UEFI/OVMF: XFCE comes up, the installer autostarts
   as root, and `ListDisks` shows real disks with the live medium excluded.
4. Full install to a blank QEMU disk for a systemd flavor (Debian) and a non-systemd one
   (Void/Alpine): the `ftr info device-pc-x86_64` gate passes, blueprint stages run, and
   `blueprints-base` + `active-flavor` land on the target.
5. Reboot **without** the ISO: PeacockOS boots from disk (proving the kernel + GRUB story), and the
   OOBE runs its network gate and real stages.

Commit hygiene: no Claude/Anthropic co-author or "Generated with" trailers.
