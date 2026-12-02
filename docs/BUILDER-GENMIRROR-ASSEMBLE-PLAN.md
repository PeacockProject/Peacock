# Plan: PeacockBuilder assembles from genmirror (not compile-from-scratch)

**Status:** design only — not implemented.  
**Goal:** desktop PeacockBuilder builds installable artifacts by **fetching signed packages from genmirror**, so the same app can ship on **Linux, Windows, and macOS**. Compile-from-ports stays a Linux/CI path.

Related docs:

- `docs/LIVE-ISO-AND-INSTALLER-PLAN.md` — PC live ISO; already prefers genmirror + `prp-install`-style install
- On-device install today: `PRP/initramfs/rootfs/usr/bin/prp-install` (feather/genmirror, no local compile)
- Package manager: sibling `feather/` (`ftr`), repo layout under `https://genmirror.peacockos.org/`

---

## 1. Problem

PeacockBuilder (`cmd/peacock-builder`) is a Wails GUI over `internal/pipeline`, which today:

- bootstraps **host/build chroots**
- **compiles** ports (`BuildPackageInChroot`) including kernels
- installs into a rootfs via **pacman-in-chroot** + bind mounts
- assembles disk images with **`sudo` / `losetup` / `mkfs` / mounts**

That model requires Linux + root + loop devices. It will not become a good Windows/macOS product.

Meanwhile **on-device install already does the right thing**: `prp-install` pulls prebuilt, signed packages from genmirror with `ftr` and never compiles.

---

## 2. Product split

| Mode | Audience | Host | Behaviour |
|------|----------|------|-----------|
| **Assemble (default UI)** | End users, demos, OE-style flash | Linux / Windows / macOS | Resolve package set → download + verify feathers → stage or flash prebuilt artifacts |
| **Compile from ports** | Developers, build farm | Linux only | Current `pipeline.Runner` / `peacock build` / `build-packages` |

Rule: **the desktop app must never fall back to local compile** when a package is missing. Missing on genmirror = clear error (“not published for &lt;device&gt; yet”).

---

## 3. Target user flows

### 3.1 Phone (primary for multi-OS Builder)

1. User picks device + flavor (and any UI options that map to published packages).
2. App resolves the **package set** (same rules as `prp-install` where possible).
3. App syncs genmirror index, downloads `.feather` + signatures, verifies with `genmirror.pub`.
4. App produces a **flash-set** (preferred) and/or stages a rootfs tree for advanced use.
5. App flashes with **bundled** `fastboot` / `heimdall` (no Alpine flash-chroot required on Win/mac).

### 3.2 PC image (secondary; align with live-ISO plan)

- Prefer **CI-published** `peacockos-*.img` / ISO downloads, or genmirror install onto a live target (like `prp-install`).
- Do **not** require Win/mac to `losetup` + `mkfs` a GPT image in v1.

### 3.3 Developer compile (unchanged)

- `peacock build` / doctor “Compile from ports” remains Linux-only.
- Build farm is the only path that publishes new feathers to genmirror.

---

## 4. Package set (mirror `prp-install`)

Keep names and roles consistent with on-device install:

| Layer | Packages (illustrative) | Target |
|-------|-------------------------|--------|
| Base | `peacock-base` | `/` |
| Device | `device-<codename>` (+ kernel/boot bits as published) | `/` + boot partitions as defined by device flash-set |
| Flavor | `flavor-<flavor>-base` | `/flavors/<flavor>` (or whatever layout base already uses) |
| Optional | desktop/DM/extras only if published as feathers or handled by OOBE blueprints | prefer first-boot OOBE over baking every combo |

Flavor list and install blueprints already come from genmirror (`blueprints/`); reuse that index in the GUI (same idea as PRP wizard + live-ISO plan).

**Trust:** same anchor as PRP — `genmirror.pub` / feather signatures. No unsigned “download a zip from somewhere.”

---

## 5. Artifacts the Assemble path may produce

Prefer forms that **do not need loop mounts on the host**:

| Artifact | When | Host requirements |
|----------|------|-------------------|
| **Flash-set** (boot.img, recovery.img, sparse system, etc.) | Phone install (default) | Disk write + USB; bundled flash tools |
| **Staged rootfs directory** | Debug, offline pack, advanced | Normal filesystem only |
| **Prebuilt full disk image / ISO** | PC / QEMU | Download only; produced by CI |
| Full GPT `.img` built on client via losetup | **Out of scope for Win/mac v1** | Linux-only if kept at all |

Kernel/initramfs must be **fully prepared on the farm** (no host `mkinitcpio` / chroot hooks in Assemble mode).

---

## 6. Architecture (proposed)

```
cmd/peacock-builder          UI: Assemble = default; Compile = Linux-only tab/flag
        │
        ▼
internal/assemble            NEW: resolve → fetch → verify → stage/flash-set
        │
        ├── genmirror client   HTTPS index + feathers + .sig
        ├── feather install    ship ftr per GOOS/GOARCH OR pure-Go extract matching .feather format
        └── flash frontend     bundled fastboot/heimdall; drop flash-chroot on non-Linux

internal/pipeline            UNCHANGED role: compile-from-ports (Linux/CI)
build farm / CI              build-packages → sign → publish genmirror
```

Concrete library work:

1. **`internal/assemble`**
   - Package-set resolver shared conceptually with `prp-install` (Go port of the set rules, or a small shared spec file later).
   - Genmirror URL/channel config (default `https://genmirror.peacockos.org`, channel `stable`).
   - Cache under a cross-platform work dir (e.g. user cache, not only `~/.local/var/peacock` on Unix — define Win/mac paths).
2. **Verify + extract**
   - Prefer calling shipped `ftr` for install/sync so on-device and desktop stay identical.
   - Alternative: pure-Go unpack of `.feather` (already partially done for flash-set materialize) + signature verify in Go.
3. **Flash-set publishing convention**
   - Document how CI names and indexes per-device flash payloads on genmirror (paths, checksums, which partitions).
   - Builder only consumes that index; it does not invent partition layout.
4. **GUI**
   - Default flow: Assemble.
   - Explicit “Developer: build from ports” only when `runtime.GOOS == "linux"` (or doctor reports compile deps OK).
   - Errors: “package X not on genmirror for arch/device” with link/hint, never silent compile.

---

## 7. What becomes portable vs what does not

| Capability | Assemble on Win/mac | Notes |
|------------|---------------------|--------|
| HTTPS fetch + cache | Yes | Pure Go |
| Signature verify | Yes | Go crypto or ftr |
| Unpack feathers / stage tree | Yes | tar/gzip |
| Flash prebuilt boot/system images | Yes | Bundle tools; USB stack per OS |
| Compile kernel/ports | No | Farm only |
| losetup + mkfs GPT image | No (v1) | CI publishes images |
| pacman/apk chroot install | No | Replaced by ftr + prebuilt flavor bases |

---

## 8. Genmirror / farm prerequisites

Before Assemble is useful for a device:

- [ ] Complete signed set: `peacock-base`, `device-<codename>`, flavor bases, any required firmware/boot packages
- [ ] Stable index layout under genmirror (document exact paths; today at least `stable/<arch>/` exists)
- [ ] Flash-set (or equivalent boot + system images) published per device where “one click flash” is promised
- [ ] Trust anchor distributed with the app (and updatable carefully)
- [ ] Channel story: `stable` for UI default; optional `testing` later

Incomplete devices: show in catalog as “not published” rather than offering compile.

---

## 9. Phased delivery

### Phase 0 — Spec lock

- Write package-set parity table vs `prp-install`.
- Define genmirror flash-set index schema (JSON/TOML) for one pilot device.
- Cross-platform work/cache dir rules.

### Phase 1 — Linux Assemble backend

- Implement `internal/assemble` used by CLI: e.g. `peacock assemble --device … --flavor …`.
- Builder GUI option “Assemble from genmirror” on Linux, no chroot compile.
- Prove bit-comparable install to `prp-install` package set for one device (e.g. daisy or ginkgo when published).

### Phase 2 — Flash-set UX

- CI publishes flash-set for pilot device.
- Builder downloads set + flashes; no rootfs chroot on host.

### Phase 3 — Windows / macOS app

- Wails (or retained stack) builds for windows/darwin.
- Bundle `ftr` + fastboot (+ heimdall if needed) per arch.
- USB permissions/docs (WinUSB/Zadig notes, macOS notary if required).
- Compile UI hidden or disabled.

### Phase 4 — Hardening

- Offline cache / “download for later”.
- Mirror mirror selection / integrity failure UX.
- Align live-ISO installer with the same assemble client code.

---

## 10. Explicit non-goals (v1)

- Porting build chroots, qemu-user package builds, or pacman rootfs install to Windows/macOS.
- Compiling unpublished ports inside the GUI.
- Client-side full disk image creation via loop devices on Win/mac.
- Replacing the Linux compile pipeline for developers.

---

## 11. Success criteria

1. On Linux, **Assemble** installs/flashes a supported device using **only** genmirror (network on, empty local ports build tree).
2. Same Assemble path builds and runs on **Windows and macOS** for that device’s flash-set.
3. Compile-from-ports remains available on Linux and is clearly separated in UI/docs.
4. Trust: every installed feather verifies against the shipped genmirror trust anchor.
5. Missing packages fail loud; never invoke local compile from the Assemble path.

---

## 12. Open decisions (resolve in Phase 0)

1. **Ship `ftr` binary** vs pure-Go feather install for desktop?
2. **Default artifact:** flash-set only vs stage rootfs + flash-set?
3. **Work dir** on Windows/macOS (`%LOCALAPPDATA%\Peacock` / `~/Library/Caches/Peacock`)?
4. Which **pilot device** is fully published first?
5. Does Assemble ever write a **sparse system.img** on the client, or only consume CI images?

---

## 13. One-line summary

**Farm compiles and publishes; PeacockBuilder only verifies, assembles, and flashes — so Windows and macOS can ship the same product path `prp-install` already uses on the phone.**
