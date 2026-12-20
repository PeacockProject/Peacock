import test from "node:test";
import assert from "node:assert/strict";
import { hubStage, installStage, setupStage } from "./motion/stage.js";

test("active flash phases take precedence across USB transitions", () => {
  const active = { active: true, stage: "prp" };
  for (const [phase, expected] of Object.entries({
    download: "download",
    verify: "verify",
    "unlock-check": "unlock",
    recovery: "flash",
    boot: "wait",
    reboot: "wait",
  })) {
    assert.equal(hubStage("none", false, { ...active, phase }), expected);
  }
  assert.equal(hubStage("fastboot", true, { ...active, stage: "minkernel-update" }), "flash");
  assert.equal(hubStage("none", false, { error: "failed" }), "attention");
});

test("recovery and first boot supersede a completed flash", () => {
  const flash = { done: true, stage: "prp" };
  assert.equal(hubStage("none", false, flash), "success");
  assert.equal(hubStage("fastboot", true, flash), "success");
  assert.equal(hubStage("mtp", true, flash), "success");
  assert.equal(hubStage("prp", false, flash, "network"), "network");
  assert.equal(hubStage("oobe", false, flash), "oobe");
});

test("MinKernel, PRP flashing and installation hand off in order", () => {
  const active = (stage, phase) => ({ active: true, stage, phase });
  assert.equal(hubStage("fastboot", false, active("minkernel", "bootloader")), "flash");
  assert.equal(hubStage("none", false, active("minkernel", "wait")), "wait");
  assert.equal(hubStage("fastboot", true, active("prp", "download")), "download");
  assert.equal(hubStage("fastboot", true, active("prp", "recovery")), "flash");
  assert.equal(hubStage("fastboot", true, active("prp", "boot")), "wait");
  const finished = { done: true, stage: "prp" };
  assert.equal(hubStage("fastboot", true, finished), "success");
  assert.equal(hubStage("prp", false, finished), "prp");
  assert.equal(hubStage("prp", false, finished, installStage(3, "running")), "install");
  assert.equal(hubStage("prp", false, finished, installStage(4, "done")), "done");
});

test("idle MinKernel uses the phone logo on both USB transports", () => {
  for (const state of ["mtp", "fastboot"]) {
    assert.equal(hubStage(state, true, {}), "minkernel");
    assert.equal(hubStage(state, true, {}, null, null, true), "wait");
    assert.equal(hubStage(state, true, { done: true, stage: "minkernel-update" }), "minkernel");
  }
});

test("only successful installs show the installation checkmark", () => {
  assert.deepEqual(
    [0, 1, 2, 3].map((i) => installStage(i)),
    ["network", "disk", "confirm", "install"],
  );
  assert.equal(installStage(4, "done"), "done");
  assert.equal(installStage(4, "error"), "attention");
  assert.equal(installStage(4, "cancelled"), "attention");
});

test("setup follows phone pages and never infers success from progress", () => {
  for (const [page, expected] of [
    [null, "oobe"],
    [{ title: "Get online" }, "network"],
    [{ back: true, title: "Create your account" }, "oobe"],
    [{ back: true, title: "Choose a desktop", progress: -1 }, "oobe_config"],
    [{ progress: 0 }, "oobe_desktop"],
    [{ progress: 10, description: "Create your account" }, "oobe_desktop"],
    [{ progress: 20, description: "Choose a desktop" }, "oobe_desktop"],
    [{ progress: 100, description: "Mobile session" }, "oobe_desktop"],
    [{ action: "finish", progress: 100 }, "oobe_ready"],
    [{ action: "retry", progress: 100 }, "attention"],
  ]) {
    assert.equal(hubStage("oobe", false, {}, null, setupStage(page)), expected);
  }
});

test("connection stages and authorization use the authored event names", () => {
  for (const state of ["none", "mtp", "adb", "fastboot", "prp"]) {
    assert.equal(hubStage(state, false, {}), state);
  }
  assert.equal(hubStage("adb_unauthorized", false, {}), "authorize");
  assert.equal(hubStage("adb", false, { active: true, phase: "unlock_required" }), "attention");
});
