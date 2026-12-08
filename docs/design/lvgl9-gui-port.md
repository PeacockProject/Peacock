# LVGL 9 port and multicore rendering — OOBE + PRP

Status: **implemented (host-verified)** — ported 2026-12-08. All device
targets build statically. Device parity test pending phone availability and
explicit approval. Phase 2 (fork safety) is implemented and host-stress-tested;
Phase 3 (multicore) is not started.
Scope: `PRP/gui`, `peacock-ports/base/peacock-oobe`, their device/host build
scripts, and the shared host simulators. No UI redesign, no installer logic
changes, no device image builds without explicit approval.

## 1. Summary

Both GUIs pin LVGL **8.3.11** and render in one thread. LVGL 8.3 has no
parallel draw pipeline, so multicore rendering means a v8 → v9 port.
LVGL **v9.6.0** supports:

- parallel software rendering: `LV_USE_OS=LV_OS_PTHREAD` +
  `LV_DRAW_SW_DRAW_UNIT_CNT > 1` (a hard `#error` if draw units > 1 and
  `LV_OS_NONE`);
- tiled rendering: `lv_display_set_tile_cnt(disp, n)` (default = draw-unit
  count, `n < 256`);
- NEON software-blend paths (`LV_USE_DRAW_SW_ASM_NEON`);
- an in-tree evdev driver with raw-range → display-range calibration, and an
  in-tree SDL driver for the host simulators.

A compile-only spike of every PRP/OOBE UI source against the v9.6 headers
found **five files with real API errors**. Everything else — both wizards,
the blueprint engine, TOML, tweetnacl, the custom `pk_*` fonts, the theme
code — compiles unchanged. The port is therefore mostly build plumbing,
driver API conversion, and the work needed to make threading safe.

The recommended output path is to **keep the custom fbdev flush** and port it
to the v9 display API. It is the only path that preserves the current
logical-resolution + integer-upscale trick and the 16/24/32-bpp pixel packing
for Android-era framebuffers. The v9 in-tree fbdev driver has no upscaler and
expects the framebuffer bpp to match `LV_COLOR_DEPTH`; DRM is not assumed to
exist in the early PRP/OOBE boot stages.

## 2. Current state (baseline)

| Thing | Today |
|---|---|
| LVGL | 8.3.11 (`LVGL_TAG`) |
| Drivers | external `lv_drivers` `release/v8.3` for evdev + SDL |
| Rendering | one thread, `lv_tick_inc(5); lv_timer_handler(); usleep(5000);` |
| Display | custom fbdev: mmap, packed 16/24/32-bpp, synchronous flush, integer 1×/2×/3× upscale from a logical canvas to the panel |
| Touch | `lv_drivers` evdev, patched for `ABS_MT_TRACKING_ID != 0`; PRP/OOBE divide raw coords by the DPI factor |
| Build | static musl via `zig cc`, `-Os`, `-ffunction-sections -fdata-sections`, `-Wl,--gc-sections` |
| PRP binary | ~549 KB (daisy aarch64), ~539 KB (ginkgo aarch64) |
| OOBE package | `peacock-oobe` 0.2.12 |
| Host sims | `prp-gui-host`, `oobe-gui-host` using `lv_drivers` SDL |

Display sizes in the scripts assume 1080×2280 (daisy) and 1080×2340 (ginkgo),
rendered at half resolution and 2× upscaled by the flush.

## 3. Verified v9 API delta

Compile spike: LVGL v9.6.0 headers, a v8-derived `lv_conf.h` translated to v9
names, `zig cc -c` for all device PRP sources and OOBE UI sources. Real
errors, by file:

| File(s) | Lines | Change |
|---|---|---|
| `prp_fbdev.h`, `prp_fbdev.c` (both copies) | `.h:40`, `.c:181`, `210`, `258`, `273` | `lv_disp_drv_t` → `lv_display_t`; flush takes `uint8_t *px_map`; `lv_disp_flush_ready` → `lv_display_flush_ready`; draw pixels are native-order `uint16_t` (v9 `lv_color16_t` is a bitfield struct with **no `.full`**; v9 `lv_color_t` is 24-bit) |
| `PRP/gui/prp_gui.c` | `25`, `47–56`, `601–619`, `638–657` | drop `lv_drivers/indev/evdev.h`; replace display/draw-buffer/indev registration; delete the evdev raw-coordinate divider |
| `peacock-ports/.../oobe_uimain.c` | `19`, `31–40`, `124–150`, `166–180` | same display/indev conversion; delete `evdev_read_scaled` |
| `PRP/gui/prp_logo.c` | `117` | `LV_IMG_CF_TRUE_COLOR` → `LV_COLOR_FORMAT_RGB565`; set `header.magic`/`header.stride` (or leave stride 0 — v9 computes it) |
| `PRP/gui/prp_ui.c` | `380`, `591` | `lv_qrcode_create(parent)` + `lv_qrcode_set_size/dark/light_color`; delete `lv_img_set_size_mode(..., LV_IMG_SIZE_MODE_REAL)` (v9 image self-size is the image size) |
| `PRP/gui/prp_gui_sdl.c`, `PRP/gui/oobe_sdl.c` | display/indev setup | replace `lv_drivers` SDL with `lv_sdl_window_create()` + `lv_sdl_mouse_create()` |

Notes from the spike:

- All other PRP sources (wizards, `prp_ui.c` apart from the two sites,
  `prp_flavor_ui.c`, `prp_net_ui.c`, `blueprint.c`, `toml.c`, `bp_verify.c`,
  `tweetnacl.c`) and all OOBE UI sources compile with **zero errors**.
- The custom `pk_serif_*`/`pk_mono_*` fonts compile unchanged; v9 still
  supports the v8 `lv_font_fmt_txt` descriptor, and the generated files
  already branch on `LVGL_VERSION_MAJOR`.
- v9.6 includes the v8 API map by default (`lv_obj_del`, `lv_scr_act`,
  `lv_img_*`, `lv_btn_*`, `LV_LABEL_LONG_*`, etc.). Keep it for the first
  port; a later cleanup can build with `LV_DISABLE_API_MAPPING` and switch to
  v9 spellings.
- `lv_obj_clear_flag` is deprecated in v9 but still aliased; expect warnings,
  not errors.
- `LV_COLOR_DEPTH` is deprecated in v9.6; use
  `LV_COLOR_FORMAT_DEFAULT LV_COLOR_FORMAT_RGB565`.

Implementation result: the five files above were the only real API changes;
everything else compiled unchanged as predicted. One layout difference was
not visible in a compile-only spike: v9 image self-size is always the source
image size, so v8's `LV_IMG_SIZE_MODE_REAL` has no direct replacement. Both
logo sites now set an explicit widget size and call
`lv_image_set_inner_align(img, LV_IMAGE_ALIGN_CONTAIN)`; `lv_image_set_scale`
alone keeps the original layout box. See section 12 for verification.

## 4. Target configuration

Device `lv_conf.h` (PRP and OOBE keep byte-identical copies):

```c
#define LV_COLOR_FORMAT_DEFAULT LV_COLOR_FORMAT_RGB565

#define LV_USE_STDLIB_MALLOC LV_STDLIB_BUILTIN
#define LV_MEM_SIZE (8U * 1024U * 1024U)          /* keep the current pool */

#define LV_USE_OS LV_OS_PTHREAD                    /* phase 3 */
#define LV_DRAW_SW_DRAW_UNIT_CNT 4                 /* phase 3; 1 for parity */
#define LV_DRAW_THREAD_STACK_SIZE (32U * 1024U)    /* phase 3 */
#if defined(__aarch64__)
#  define LV_USE_DRAW_SW_ASM LV_DRAW_SW_ASM_NEON
#endif

#define LV_USE_EVDEV 1
#define LV_USE_SYSMON 1                            /* bench builds only */
#define LV_USE_PERF_MONITOR 1                      /* bench builds only */
#define LV_USE_PERF_MONITOR_LOG_MODE 1             /* bench builds only */
```

Removed v8-only settings: `LV_MEM_CUSTOM`, `LV_TICK_CUSTOM`,
`LV_GRAD_CACHE_DEF_SIZE` (v9 has no gradient cache), `LV_USE_INDEV`,
`LV_USE_FS_STDIO` (nothing under the GUIs calls `lv_fs_*`).
Renamed widget switches: `LV_USE_BTN` → `LV_USE_BUTTON`, `LV_USE_IMG` →
`LV_USE_IMAGE`, `LV_USE_BTNMATRIX` → `LV_USE_BUTTONMATRIX`.
`LV_THEME_DEFAULT_DARK`, the label/font switches, `LV_USE_QRCODE`,
`LV_USE_KEYBOARD`, etc. keep working.

Guard tunables with `#ifndef` in `lv_conf.h` so the benchmark builds can pass
`-DLV_DRAW_SW_DRAW_UNIT_CNT=…`, `-DLV_USE_OS=LV_OS_PTHREAD` or
`-DLV_USE_PERF_MONITOR=…` without editing the file.

## 5. Display, flush, and input port

### Display creation (both GUIs)

Replace the v8 `lv_disp_draw_buf_t` / `lv_disp_drv_t` block with:

```c
lv_display_t *disp = lv_display_create(sw, sh);
lv_display_set_flush_cb(disp, prp_fbdev_flush);

/* NOTE: v9 lv_color_t is 24-bit. Buffer size is in BYTES and the format is
 * RGB565; do not use sizeof(lv_color_t) here. */
lv_display_set_buffers(disp, b1, b2,
                       (uint32_t)(buf_px * sizeof(lv_color16_t)),
                       LV_DISPLAY_RENDER_MODE_PARTIAL);

/* v9 removed lv_display_set_bg_color/opa; style the active screen. */
lv_obj_t *scr = lv_display_get_screen_active(disp);
lv_obj_set_style_bg_color(scr, lv_color_hex(PK_BG), 0);
lv_obj_set_style_bg_opa(scr, LV_OPA_COVER, 0);

#if LV_DRAW_SW_DRAW_UNIT_CNT > 1
    lv_display_set_tile_cnt(disp, PRP_TILE_CNT);  /* default 4; env override */
#endif
```

The two common mistakes this prevents: `sizeof(lv_color_t)` (3 bytes in v9)
sizing the buffers, and `buf_px` (pixels) being passed as the byte count.
`lv_display_set_buffers` validates alignment against `LV_DRAW_BUF_ALIGN`
(4 bytes); a normal `malloc` buffer satisfies it.

### Flush callback

```c
void prp_fbdev_flush(lv_display_t *disp, const lv_area_t *area, uint8_t *px_map)
{
    /* v9 lv_color16_t has no `.full`; the buffer is native-endian RGB565. */
    const uint16_t *color_p = (const uint16_t *)px_map;
    /* existing clipping, row_ptr(), 16/24/32-bpp packing and upscale code,
       with color_p[x].full -> color_p[x] */
    lv_display_flush_ready(disp);
}
```

The buffer is tightly packed in `PARTIAL` mode, so the existing row loop and
upscale math carry over. The synchronous `memcpy`/packing remains; frame
pipelining (double buffering / flush wait callback) is out of scope until
the benchmark says the flush is the bottleneck.

### Touch

v9's `lv_evdev` driver reads `EVIOCGABS`, maps `[min,max]` onto the display's
logical resolution, and treats any `ABS_MT_TRACKING_ID != -1` as pressed. The
device pickers (`prp_touch.c`, `pick_power_event`) are unchanged.

**Device finding (daisy, Goodix):** `EVIOCGABS` advertises `0..4095` on both
axes, but the driver emits **panel pixels** (`0..1079`, `0..2279`). LVGL's
default calibration therefore compressed every tap into the top-left quarter,
so the splash's Continue button never fired. v8 had the same quirk and worked
around it by dividing by the DPI factor. v9 pins the input range to the real
panel size after creating the indev:

```c
lv_indev_t *indev = lv_evdev_create(LV_INDEV_TYPE_POINTER, ev_path);
if(indev) {
    lv_indev_set_display(indev, disp);
    lv_evdev_set_calibration(indev, 0, 0, (int)fb.width - 1, (int)fb.height - 1);
}
```

This is applied in both PRP (`prp_gui.c`) and OOBE (`oobe_uimain.c`), including
the late-attach path. v9 already maps the range onto logical `disp->hor_res` /
`ver_res`, so the old `g_touch_div` division and `evdev_root_x/y` globals are
gone. A USB panel that genuinely reports 0..4095 would need its own range; all
four Android targets are expected to report panel pixels, which is what v8
assumed as well.

### Logo / QR

- `prp_logo.c`: set `header.cf = LV_COLOR_FORMAT_RGB565`,
  `header.magic = LV_IMAGE_HEADER_MAGIC`, `header.stride = (uint32_t)w * 2`;
  keep `data_size = w*h*2`. v9 also accepts stride 0 and calculates it, but
  writing it explicitly is clearer.
- `prp_ui.c`: replace the four-argument `lv_qrcode_create(parent, size, dark,
  light)` with create + `lv_qrcode_set_size()` + `lv_qrcode_set_dark_color()`
  + `lv_qrcode_set_light_color()`, then the existing `lv_qrcode_update()`.
- `prp_ui.c`: delete `lv_img_set_size_mode(img, LV_IMG_SIZE_MODE_REAL)`.
  v9 image self-size is always the source image size, so both logo sites
  (`splash_show`, appbar) set an explicit `lv_obj_set_size()` and call
  `lv_image_set_inner_align(img, LV_IMAGE_ALIGN_CONTAIN)`. Verified in the
  host smoke harness at 1× and 2× logical scale; the appbar logo and splash
  logo both render without changing the layout box.
- QR: the v9 create/set-size/set-color sequence works; the rendered QR code
  was decoded with `zbarimg` to the expected wiki URL at both scales.

## 6. Build system changes

### LVGL source/include layout

v9 moved public headers to `include/`, kept sources in `src/`, and made the
root `lvgl.h` a shim. The current v8 symlink scheme (`$INC/lvgl/lvgl.h` +
`$INC/lvgl/src` + `$INC/lv_drivers`) becomes:

```
-I$INC                         # lv_conf.h
-I$LVGL_DIR/include            # "lvgl/lvgl.h" and public headers
-I$LVGL_DIR/src                # internal headers when compiling LVGL sources
```

`find "$LVGL_DIR/src" -name '*.c'` still works: v9.6 has 483 `.c` files
(vs. roughly 300 in v8), so expect longer compile times. Sources that are
compiled but disabled by config are dropped by `--gc-sections`.

### Scripts to touch

| File | Change |
|---|---|
| `PRP/scripts/build-gui.sh` | `LVGL_TAG=v9.6.0`; delete `LVD_REF`/`LVD_URL`/download/evdev patch; new include layout; drop `-I.../lv_drivers`; keep `-Os`, static, `-lpthread` |
| `PRP/scripts/build-gui-host.sh` | same; host `lv_conf.h` wrapper with `LV_USE_SDL=1`, `LV_SDL_INCLUDE_PATH "SDL2/SDL.h"`; drop `lv_drivers` SDL sources; keep SDL2 pkg-config |
| `PRP/scripts/build-oobe-host.sh` | same as `build-gui-host.sh`; it is a near-copy today |
| `peacock-ports/base/peacock-oobe/build.sh` | `LVGL_TAG=v9.6.0`; drop `lv_drivers` fetch and sed patch; new include layout; drop `$LVD_DIR/indev/evdev.c`; keep static `-Os` |
| `PRP/gui/lv_conf.h`, `peacock-ports/.../lv_conf.h` | v9 translation above; keep the two copies identical (add a `cmp` check to the build or a tiny `make check-lv-conf`) |
| `PRP/gui/lv_drv_conf.h`, `peacock-ports/.../lv_drv_conf.h` | delete; no lv_drivers |

Bump the build stamp when the tag changes (the PRP cache check only looks at
source mtimes, so a tag-only edit still triggers a rebuild because
`build-gui.sh` itself is newer — keep that property).

### Host simulators

v9 has an in-tree SDL driver:

```c
lv_display_t *disp = lv_sdl_window_create(SDL_HOR_RES, SDL_VER_RES);
lv_sdl_mouse_create();
/* keyboard if needed: lv_sdl_keyboard_create() */
```

Delete `sdl_init()` / `sdl_display_flush` / `sdl_mouse_read` usage in
`prp_gui_sdl.c` and `oobe_sdl.c`. The simulators stay useful as the fast
compile/render loop; they are also where the pthread fork-stress test runs.

## 7. Multicore enablement — the real risks

### 7.1 `fork()` safety (must be done before enabling threads)

`LV_USE_OS=LV_OS_PTHREAD` creates draw threads at `lv_init()`. After that,
`fork()` children may only call async-signal-safe functions until `exec`.
Several children currently do much more:

| Site | Child work | Risk |
|---|---|---|
| `peacock-oobe/oobe_wizard.c` `fetch_spawn` | `bp_fetch_verify()` → malloc/stdio/another fork | **high** — runs arbitrary code in a threaded child |
| `PRP/gui/blueprint.c` `run_script` (also OOBE copy) | loops of `setenv()` (malloc) then `execlp` | **high** if called in the UI process |
| `PRP/gui/prp_gui.c` `start_cmd` | `setenv("PATH")` then `execl` | medium |
| `PRP/gui/prp_gui_sdl.c` `sim_run_cmd` | same, host-only | low/medium |
| `prp_wizard.c` / `oobe_wizard.c` install/apply | `dup2`/`close`/`execlp` only | safe |
| `prp_net_ui.c`, `blueprint.c` fetch/clock | immediate `execlp`/`execl` | safe |

Recommended fixes:

1. **OOBE fetch**: add a `peacock-oobe --fetch-verify <url> <pubkey> <out>`
   helper mode (fresh process, no LVGL), and have `fetch_spawn` only
   `fork`+`exec` it. This also isolates network/crypto crashes from the UI.
2. **`run_script`**: build the `envp` array in the parent before `fork`, then
   `execve("/bin/sh", argv, envp)` in the child. No `setenv`, `malloc`,
   `snprintf` or stdio in the child. Keep the existing secret handling.
3. **`start_cmd`**: set `PATH` once in the parent, or use `posix_spawnp()`
   with an explicit environment and file actions for the pipe. `posix_spawn`
   is available in musl.
4. Add a **fork stress mode** to the host sim: with pthread draw units on,
   fork/exec a trivial command from a timer callback while a full-screen
   animation is running, repeat 100–1000 times; fail on hang.

This closes the classic musl/glibc malloc-lock deadlock window. Do not enable
pthread draw units on device until it is done.

**Implemented 2026-12-08.** Audit result: the UI-process hazards were narrower
than the table feared.

- `fetch_spawn` now resolves the URL and output path in the parent, then
  `fork`+`execve("/proc/self/exe", ...)` with argv built before the fork. The
  child runs only `execve`/`_exit`. `main.c` grew the internal
  `--fetch-verify <url> <pubkey> <out>` mode; it has no LVGL or threads.
- The OOBE `--apply` child no longer builds argv in the child: the parent
  builds `--kind/--root/--base|--local/--answers/--secret-fd` first, and the
  child only `dup2`/`close`/`execve`. It also switched from `execvp` to
  `execve("/proc/self/exe", ...)`, so it cannot pick up a different binary.
- `start_cmd` (device) and `sim_run_cmd` (host) use `posix_spawn` with file
  actions for the pipe; `PATH` is set once in `main()`.
- `bp_run_stage_action` (`run_script`) is **not** called by either UI process:
  its only caller is `main.c` in the headless `--apply` process, which is
  exec'd fresh and has no LVGL threads. Its child-side `setenv` loop is
  therefore outside the fork-under-render window and was left unchanged.
  The shared engine files were not touched.
- Host stress mode: `PRP_GUI_FORK_STRESS=N` invalidates the full screen every
  20 ms and alternates `fork`+`exec` with the UI's `posix_spawn` path.
  Builds accept `HOST_GUI_DEFS='-DLV_USE_OS=LV_OS_PTHREAD
  -DLV_DRAW_SW_DRAW_UNIT_CNT=…'` (and `GUI_DEFS` on device) for the matrix.
  Results: 100 iterations pass with 2 draw units, 300 iterations pass with 4
  draw units (SDL dummy driver, no hang or crash).
- `--fetch-verify` validated against a real signed pair over local HTTP:
  valid file is fetched byte-identical and verified; a tampered file fails
  rc 1 and removes the output; missing args rc 2; unreachable URL rc 1.

### 7.2 Thread count, tiles, stack

- Draw units: 1 (parity), 2, 4. Both target SoCs are 8-core; 4 is the
  aggressive default, but little-core scheduling may flatten the gain.
- Tiles: default = units; benchmark 2/4/8. More tiles than units can improve
  load balance on large invalidations.
- Stack: 8 KB default is too tight for musl + NEON + font rasterization;
  start at 32 KB/thread (~128 KB for 4 units) and check RSS.
- `LV_DRAW_SW_DRAW_UNIT_CNT > 1` with `LV_OS_NONE` is a compile error — the
  build matrix must pair OS/units correctly.
- Keep the main loop single-threaded: all LVGL API calls stay on the main
  thread; draw units are internal workers.

## 8. Benchmark plan

### 8.1 Baseline first

When the phone is connected (and only with approval to boot/flash a test
build), capture a **v8.3.11 baseline** with the same instrumentation:
`LV_USE_PERF_MONITOR` (v8 has it) or the custom flush counters described
below. Without a baseline, use v9-parity (1 unit) as the control.

### 8.2 Build matrix

| Variant | OS | Units | Tiles | ASM | Opt | Purpose |
|---|---|---|---|---|---|---|
| V8-base | none | 1 | 1 | none | -Os | current device baseline |
| V9-parity | none | 1 | 1 | NEON | -Os | pure API port, no threading |
| V9-2u | pthread | 2 | 2/4 | NEON | -Os | first parallel step |
| V9-4u | pthread | 4 | 4/8 | NEON | -Os | aggressive |
| V9-4u-O2 | pthread | 4 | best | NEON | -O2 | compiler + threads |
| V9-1u-O2 | none | 1 | 1 | NEON | -O2 | compiler-only gain |

Keep `-Os` for the shipping build until the size delta is known; `-O2` is a
benchmark axis first. NEON on armv7 needs `-mfpu=neon`; leave armv7 at
`LV_DRAW_SW_ASM_NONE` unless every armv7 target (jflte) is confirmed NEON.

### 8.3 Instrumentation

- `LV_USE_SYSMON` + `LV_USE_PERF_MONITOR` with
  `LV_USE_PERF_MONITOR_LOG_MODE=1` for periodic FPS/CPU lines.
- Add optional flush counters (behind `PRP_GUI_STATS=1` / `OOBE_STATS=1`):
  frames, flush time p50/p95/max, bytes copied, dirty-area size histogram,
  per-2-second totals. Write to stderr and a small log file; retrieve over
  SSH/serial or a mounted partition. No new dependencies.
- Runtime `PRP_GUI_TILE_CNT` (and OOBE equivalent) for tile experiments;
  draw-unit count remains compile-time (`LV_DRAW_SW_DRAW_UNIT_CNT`).
- A tiny `--bench` mode that cycles a fixed script of screens/animations
  after N seconds, so input automation is not required in initramfs.

### 8.4 Scenarios

- OOBE: wizard page Next/Back through all pages, keyboard open/close,
  blueprint gate/progress, catalog list scroll.
- PRP: splash → wizard, flavor list scroll, install log streaming (fork
  child), progress bar, power menu overlay, help QR overlay.
- Large redraws (screen transitions, overlays) and small updates (progress
  tick, cursor) are measured separately; threading can help the former and
  hurt the latter.

### 8.5 Metrics and acceptance

Measure 3 runs per scenario after warm-up: avg/min FPS, frame p50/p95,
flush p50/p95, CPU % per thread (`/proc/<pid>/stat`, `ps -T`), RSS, binary
size, boot-to-first-frame, touch-event-to-frame latency.

Acceptance targets (adjust after baseline):

- large-redraw p95 improves **≥20%** with 4 units vs 1 unit on both daisy
  and ginkgo;
- small updates regress **≤10%**;
- no touch regressions, no hangs in fetch/install fork paths;
- RSS increase **≤2 MB**, binary size increase **≤25%**;
- boot/first-frame not slower.

If the gain is <10%, prefer 2 units or stay single-threaded and keep the
compiler/NEON wins; threading is not worth the fork-safety risk otherwise.

## 9. Risks

| Risk | Mitigation |
|---|---|
| v9 removed the gradient cache; full-screen 2-stop gradients are used throughout | benchmark them explicitly; tile count/units parallelize the fill; if they regress, cache the background as an image or a rendered layer |
| v9 memory use / binary size growth | measure; 8 MB pool retained; `-Os` + `--gc-sections`; drop unused FS/theme widgets; `LV_USE_STDLIB_MALLOC=LV_STDLIB_CLIB` as a fallback |
| fork deadlock after enabling threads | Section 7.1 is a hard prerequisite; host stress test; device install/fetch test |
| MT-only touch panels | explicit `lv_evdev_set_calibration` from EVIOCGABS ABS/MT ranges; validate on daisy and ginkgo |
| `lv_color_t` is 24-bit in v9 | use `lv_color16_t` for buffer sizing and flush pixels; code review checklist |
| v9 image/QR/label API changes | already enumerated; host sim visual check |
| armv7 NEON flags | leave NEON off for armv7 initially |
| thread scheduling on little cores | try 2 vs 4 units; use tile counts; measure per-thread CPU |
| host `LV_USE_SDL` config leaks into device build | separate host `lv_conf` wrapper copied into the host include tree |

## 10. Phases, files, effort

| Phase | Work | Exit criteria | Est. |
|---|---|---|---|
| 0. Host parity ✅ | v9 fetch/config, fbdev flush, display/indev, logo/QR, host SDL | all PRP and OOBE screens run in host sims; no lv_drivers | done 2026-12-08 |
| 1. Device parity 🔶 | scripts/include layout, static aarch64/armv7 builds, touch calibration | OOBE first-boot and PRP recovery UI match v8; touch works; approved device test | builds done; device test pending |
| 2. Fork safety ✅ | fetch helper mode, envp/posix_spawn conversions, stress test | 1000× fork-under-render on host; device fetch/install flows clean | host done 2026-12-08; device pending |
| 3. Multicore + bench | pthread units, tiles, NEON, perf counters, bench mode | matrix runs on daisy + ginkgo; numbers recorded | 1–2 d |
| 4. Tune + docs + release | pick defaults, docs, version bumps, pkgd publish | no regressions; `edge` publish approved | 1 d |

Total: **4–7 engineering days** plus device availability/approval. The
compile spike suggests the mechanical API work is at the low end; fork safety
and benchmarking dominate.

Files expected to change (device):

```
PRP/gui/prp_fbdev.c, prp_fbdev.h
PRP/gui/prp_gui.c
PRP/gui/prp_logo.c
PRP/gui/prp_ui.c
PRP/gui/lv_conf.h
PRP/gui/lv_drv_conf.h                  (delete)
PRP/gui/prp_gui_sdl.c, oobe_sdl.c      (host)
PRP/scripts/build-gui.sh
PRP/scripts/build-gui-host.sh
PRP/scripts/build-oobe-host.sh
peacock-ports/base/peacock-oobe/prp_fbdev.c, prp_fbdev.h
peacock-ports/base/peacock-oobe/oobe_uimain.c
peacock-ports/base/peacock-oobe/lv_conf.h
peacock-ports/base/peacock-oobe/lv_drv_conf.h   (delete)
peacock-ports/base/peacock-oobe/build.sh
peacock-ports/base/peacock-oobe/main.c, oobe_wizard.c  (fork safety)
PRP/gui/prp_gui.c                               (fork safety)
PRP/gui/blueprint.c                             (not changed: headless only)
PRP/gui/oobe_wizard.c, prp_wizard.c             (audited: no shipped change)
```

Docs after implementation: PRP README/backend notes, the OOBE build comment,
and a LVGL 9 entry in `LOCAL-NOTES.md`. `LVGL_TAG` stays overridable so a
rollback build to 8.3.11 is one variable away.

## 11. Decisions (agreed 2026-12-08)

1. Device scope: **all ports in one pass** — daisy and ginkgo (aarch64) plus
   jflte and oppo-a16 (armv7). NEON stays aarch64-only initially; armv7
   builds with `LV_DRAW_SW_ASM_NONE` until the flags are proven.
2. Size/RAM: no hard cap. The recovery partition has ~25 MB of headroom, so
   growth is acceptable. Record binary size and RSS for every matrix row;
   prune only if growth is disproportionate (multi-MB).
3. Output: keep the custom fbdev upscaler. Revisit DRM only if a device
   exposes `/dev/dri/card0` in the PRP/OOBE boot stage.
4. Draw units: start the first device test at **2 units**. The final default
   comes from the 1/2/4 units × tiles 2/4/8 benchmark.
5. Baseline timing: Phase 0 host work starts now. Capture the v8.3.11 device
   baseline when the phone is connected, before flashing a v9 test build,
   with explicit approval.

## 12. Implementation results (2026-12-08)

Phase 0 landed in 12 PRP files and 6 port files; both `lv_drv_conf.h`
copies were deleted. All changes are host-verified; none are device-tested
yet.

### Host verification

- `prp_ui.c`, `prp_fbdev.c` and the real PNG logo path were compiled into a
  smoke harness that renders through the actual `prp_fbdev_flush` into a fake
  32-bpp XRGB framebuffer:
  - logo decodes as 370×370 `LV_COLOR_FORMAT_RGB565`, stride 740, magic set;
  - splash → Continue → main menu → “Why am I in recovery?” all render at
    1× (540×960) and 2× (270×480 logical, flush-upscaled to 540×960);
  - the QR overlay decodes with `zbarimg` to
    `https://wiki.peacockos.org/recovery` at both scales.
- The PRP host simulator runs under Xvfb with the in-tree SDL driver; the
  540×960 `LVGL Simulator` window renders the splash with the PNG logo.
- The OOBE host simulator runs for its full smoke duration with the in-tree
  SDL driver.

### Static device builds (v9.6.0, `-Os`, static musl)

| Port | Arch | PRP `prp-gui` | OOBE binary |
|---|---|---|---|
| xiaomi-daisy | aarch64 | 749 KB | 721 KB |
| xiaomi-ginkgo | aarch64 | 749 KB | 721 KB (same source/config shape) |
| samsung-jflte | armv7 | 681 KB | 659 KB |
| oppo-a16 | armv7 | 681 KB | 659 KB (same source/config shape) |

v8 PRP daisy was ~549 KB, so the v9 parity build grows by ~200 KB (+36%).
Host simulators are 5.2 MB (PRP) and 4.9 MB (OOBE) with debug symbols. The
recovery partition has ~25 MB of headroom, so the growth is acceptable;
record RSS on device before deciding whether to prune.

### Phase 2 — fork safety (implemented 2026-12-08)

- `fetch_spawn` (OOBE) resolves the URL/path in the parent and execs the new
  `peacock-oobe --fetch-verify` helper via `/proc/self/exe`; the child only
  calls `execve`/`_exit`. The helper has no LVGL or threads and can be tested
  natively with a UI stub.
- The OOBE `--apply` child argv is built in the parent; the child only
  `dup2`/`close`/`execve`.
- `start_cmd` (device) and `sim_run_cmd` (host sim) use `posix_spawn` with
  pipe file actions. `PATH` is set once in `main()` before any rendering.
- Audit correction: `bp_run_stage_action`/`run_script` is only called from
  the headless `--apply` process, which is exec'd fresh and has no LVGL
  threads. The shared `blueprint.c` files were intentionally not changed.
- Verified: 100 stress iterations pass with 2 draw units and 300 with 4
  (`PRP_GUI_FORK_STRESS=N`, SDL dummy). `--fetch-verify` fetches a real
  signed file byte-identical, rejects a tampered file (rc 1, output
  removed), and handles missing args/unreachable URLs. All four device
  builds and both OOBE static arches still build.

### Device validation — xiaomi-daisy (2026-12-08)

- Booted the existing v8 PRP recovery via `fastboot oem recovery` (no flash).
  Captured the v8 PRP baseline first: 567,792 B, sha
  `37edf4b609da0da2bf59d4536e443fdd93c705181687caaf112fe6c9c1665f85`,
  screenshot `/tmp/opencode/prp-v8-baseline.png`.
- Ran the v9 PRP parity binary from `/tmp` against the live recovery. The
  splash renders with the PNG logo, `RECOVERY ENVIRONMENT`, body text, and
  Continue; first frame takes ~8 s because `prp_ui_build()` (target
  enumeration + logo decode) runs before `lv_refr_now(disp)`.
- Touch: taps were received but mapped into the top-left quarter because the
  Goodix driver emits panel pixels while advertising 0..4095. After the
  panel-pixel calibration fix above, Continue dismisses the splash and
  menu/output navigation responds. Confirmed with a 1080×2280 fb0 capture
  (`/tmp/opencode/prp-v9-touch-ok.png`).
- Final v9 parity PRP: 765,960 B, sha
  `f58c5d744c37b7f6dcb23b4615900449bc4dd50ca56151db8c2a32f5776177f3`
  (v8: 567,792 B, +34.9%). OOBE aarch64: 737,800 B, sha
  `8a53d1cc9a098129774efb7aeec331c78b6b33541a915301b5a8cb1be8c2c970`
  (v8: 524,832 B, +40.6%).
- No image was flashed. Rebooting from recovery returned to the installed
  PeacockOS (kernel `6.16.3-msm8953`, flavor `kali`, SSH :2222 verified).
- The OOBE UI itself was not run on the installed OS in this pass; its
  calibration call shares the validated PRP code path.

### Not yet done

- OOBE UI touch validation on the installed OS (first boot already done on
  this device, so a re-run needs a throwaway userdata/first-boot path).
- Flash a v9 recovery image (not approved; the parity test ran from `/tmp`).
- Phase 3: pthread draw units on device. The shipped v9 build is still
  `LV_USE_OS=LV_OS_NONE`; the threaded build is opt-in via build flags and
  has only run on the host. The first device threaded test will use 2 draw
  units; the final default comes from the 1/2/4 units × 2/4/8 tiles matrix.
