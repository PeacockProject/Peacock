import test from "node:test";
import assert from "node:assert/strict";

import {
  actionableFlashError,
  minkernelPlatform, isMinkernelState, prpRecoveryDecision, prpProbeMessage,
  canOfferMinkernelFlash,
  canOfferPrpFlash,
  catalogUsesMinkernel,
  fastbootInstallStatus,
  flashWorkflowTitle,
  flashWorkingFor,
  resolveMinkernelMode,
} from "./flashFlow.js";

test("catalogUsesMinkernel only matches minkernel bootloader recipes", () => {
  assert.equal(catalogUsesMinkernel({ bootloader: { kind: "minkernel" } }), true);
  assert.equal(catalogUsesMinkernel({ bootloader: { kind: "MinKernel" } }), true);
  assert.equal(catalogUsesMinkernel({ bootloader: { kind: "lk2nd" } }), false);
  assert.equal(catalogUsesMinkernel({ bootloader: {} }), false);
  assert.equal(catalogUsesMinkernel(null), false);
});

test("resolveMinkernelMode recognizes MinKernel fastboot identifiers", () => {
  assert.equal(resolveMinkernelMode({ fastboot: { minkernel: true }, product: "" }), true);
  assert.equal(resolveMinkernelMode({ fastboot: {}, product: "MinKernel" }), true);
  assert.equal(resolveMinkernelMode({ fastboot: {}, product: "OKAYMimKermel23" }), true);
  assert.equal(resolveMinkernelMode({ fastboot: { product: "MinKernel" } }), true);
  assert.equal(resolveMinkernelMode({ fastboot: {}, product: "daisy" }), false);
  assert.equal(resolveMinkernelMode({ fastboot: null, product: "" }), false);
});

test("canOfferMinkernelFlash blocks MinKernel re-flash mid-flow and after flash", () => {
  const base = {
    catalogMinkernel: true,
    minkernelMode: false,
    minkernelFlashed: false,
    flashWorking: false,
  };
  assert.equal(canOfferMinkernelFlash(base), true);
  assert.equal(canOfferMinkernelFlash({ ...base, minkernelMode: true }), false);
  assert.equal(canOfferMinkernelFlash({ ...base, minkernelFlashed: true }), false);
  assert.equal(canOfferMinkernelFlash({ ...base, flashWorking: true }), false);
  assert.equal(canOfferMinkernelFlash({ ...base, catalogMinkernel: false }), false);
});

test("canOfferPrpFlash waits for MinKernel fastboot on MinKernel recipes", () => {
  assert.equal(canOfferPrpFlash({ catalogMinkernel: true, minkernelMode: true, flashWorking: false }), true);
  assert.equal(canOfferPrpFlash({ catalogMinkernel: true, minkernelMode: false, flashWorking: false }), false);
  assert.equal(canOfferPrpFlash({ catalogMinkernel: true, minkernelMode: true, flashWorking: true }), false);
  assert.equal(canOfferPrpFlash({ catalogMinkernel: false, minkernelMode: false, flashWorking: false }), false);
  assert.equal(canOfferPrpFlash({ catalogMinkernel: false, minkernelMode: false, flashWorking: true }), false);
});

test("fastbootInstallStatus reports answered MinKernel OEM probes only", () => {
  assert.deepEqual(fastbootInstallStatus({}), []);
  assert.deepEqual(fastbootInstallStatus({ prpChecked: false, osChecked: false }), []);
  assert.deepEqual(
    fastbootInstallStatus({ prpChecked: true, prpInstalled: true, prpVersion: "0.0.46", osChecked: true, osInstalled: true }),
    [
      "PRP recovery 0.0.46 is installed on this phone.",
      "A bootable PeacockOS installation is present on this phone.",
    ],
  );
  assert.deepEqual(
    fastbootInstallStatus({ prpChecked: true, prpInstalled: true, prpVersion: "", osChecked: true, osInstalled: false }),
    [
      "PRP recovery is installed on this phone. Its version could not be read.",
      "No bootable PeacockOS installation is present on this phone yet.",
    ],
  );
  assert.deepEqual(
    fastbootInstallStatus({ prpChecked: true, prpInstalled: true, prpVersion: "", prpVersionUnreadable: true }),
    ["PRP recovery is installed on this phone, but its version marker is malformed. Reinstall PRP recovery from Peacock to repair it."],
  );
  assert.deepEqual(
    fastbootInstallStatus({ prpChecked: true, prpInstalled: false, osChecked: false }),
    ["No PRP recovery image is installed on this phone yet."],
  );
});

test("flashWorkingFor is scoped to the flash port", () => {
  const active = { active: true, done: false, port: "Xiaomi-Daisy" };
  assert.equal(flashWorkingFor(active, { port: "xiaomi-daisy" }), true);
  assert.equal(flashWorkingFor(active, { port: "other-port" }), false);
  assert.equal(flashWorkingFor({ active: false, done: true, port: "xiaomi-daisy" }, { port: "xiaomi-daisy" }), true);
  assert.equal(flashWorkingFor({ active: false, done: false, error: "failed", port: "xiaomi-daisy" }, { port: "xiaomi-daisy" }), false);
  assert.equal(flashWorkingFor(null, { port: "xiaomi-daisy" }), false);
});

test("flashWorkflowTitle reflects MinKernel wait and PRP completion", () => {
  assert.equal(flashWorkflowTitle({ stage: "minkernel" }), "MinKernel flash in progress");
  assert.equal(flashWorkflowTitle({ stage: "prp", phase: "wait", message: "Waiting for MinKernel" }), "Waiting for MinKernel");
  assert.equal(flashWorkflowTitle({ stage: "prp", done: true }), "PRP recovery flashed");
  assert.equal(flashWorkflowTitle({ stage: "minkernel", done: true }), "MinKernel flashed");
});

test("actionableFlashError gives continuous-flow guidance without MinKernel screen retries", () => {
  const forbidden = [
    "minikernel screen",
    "minikernel fastboot screen",
    "right screen",
    "previous step",
    "from minkernel",
    "then flash minkernel again",
  ];
  const messages = [
    "cancelled by user",
    "a flash is already running on this phone; wait for it to finish or cancel it",
    "MinKernel is already running on this phone; continue with PRP recovery",
    "MinKernel is already running on this phone; install PRP recovery instead",
    "MinKernel was already flashed on this phone; install PRP recovery instead",
    "the phone is already in PRP recovery; install PeacockOS from the PRP dashboard",
    "bootloader is locked; unlock it first, then retry",
    "device has no MinKernel image in the signed catalog",
    "phone is not in MinKernel fastboot; start Flash MinKernel for this phone in Peacock GUI so it can continue to PRP recovery",
    "phone is not in MinKernel fastboot; keep it connected so it can restart into MinKernel, then retry",
    "fastboot product \"daisy\" is not MinKernel; start Flash MinKernel in Peacock GUI so it can continue to PRP recovery",
    "fastboot product \"daisy\" is not MinKernel; let the phone restart into MinKernel fastboot and retry",
    "fastboot could not boot recovery: timeout",
    "download PRP recovery image: no such host",
    "flash tools unavailable: chroot missing",
    "no Samsung device in Download Mode detected; put the phone into Download Mode and retry",
    "device did not appear in fastboot mode after rebooting",
    "phone did not restart in MinKernel fastboot; keep the phone connected and retry",
    "fastboot reported a different product than this phone's signed recipe expects",
    "fastboot device not visible",
    "adb devices: no authorized device",
    "something unexpected",
  ];
  for (const stage of ["minkernel", "prp", ""]) {
    for (const msg of messages) {
      const copy = actionableFlashError(msg, stage);
      assert.ok(copy.length > 0, `empty guidance for ${msg}`);
      const lower = copy.toLowerCase();
      for (const bad of forbidden) {
        assert.equal(lower.includes(bad), false, `misleading copy for ${msg}: ${copy}`);
      }
    }
  }
  assert.match(
    actionableFlashError("phone did not restart in MinKernel fastboot; keep the phone connected and retry", "prp"),
    /didn't come back in MinKernel/,
  );
  assert.match(
    actionableFlashError("phone is not in MinKernel fastboot; start Flash MinKernel for this phone in Peacock GUI so it can continue to PRP recovery", "prp"),
    /isn't in MinKernel fastboot yet/,
  );
  assert.doesNotMatch(
    actionableFlashError("MinKernel was already flashed on this phone; install PRP recovery instead", "minkernel"),
    /Flash MinKernel|Press Retry/,
  );
  assert.doesNotMatch(
    actionableFlashError("MinKernel is already running on this phone; continue with PRP recovery", "minkernel"),
    /A flash is already running|Press Retry/,
  );
  assert.match(
    actionableFlashError("phone is not in MinKernel fastboot; keep it connected so it can restart into MinKernel, then retry", "prp"),
    /isn't in MinKernel fastboot yet/,
  );
  assert.match(
    actionableFlashError("no Samsung device in Download Mode detected; put the phone into Download Mode and retry", "prp"),
    /Download Mode/,
  );
  assert.doesNotMatch(
    actionableFlashError("no Samsung device in Download Mode detected; put the phone into Download Mode and retry", "prp"),
    /download or verify/,
  );
  assert.match(actionableFlashError("something unexpected", "prp"), /press Retry/);
});

test("MinKernel USB fallback avoids the Android walkthrough", () => {
  for (const mtp of [{ minkernel: true }, { product: "MinKernel" }, { product: "MimKermel23" },
    { product: "OKAYMimKermel23" }, { serial: "MinKernel-msm8953" }, { manufacturer: "MinKernel" }]) {
    assert.ok(isMinkernelState({ state: "mtp", mtp }));
    assert.ok(!isMinkernelState({ state: "adb", mtp }));
  }
  assert.ok(isMinkernelState({ state: "fastboot", fastboot: { minkernel: true } }));
  assert.ok(!isMinkernelState({ state: "mtp", mtp: { vid: "18d1", pid: "4ee0", product: "Android" } }));
  assert.equal(minkernelPlatform({ product: "OKAYMimKermel23" }), "mtk");
  assert.equal(minkernelPlatform({ serial: "MinKernel-daisy" }), "qcom");
  assert.equal(minkernelPlatform({ product: "stock" }), "unknown");
});

test("PRP recovery decision respects installed state and OS probe", () => {
  for (const status of ["not_installed", "unknown", "unreadable"]) {
    assert.equal(prpRecoveryDecision({ status }).label, "Install PRP recovery");
  }
  assert.equal(prpRecoveryDecision({ status: "outdated" }).label, "Upgrade PRP recovery");
  for (const status of ["current", "unavailable"]) {
    assert.deepEqual(prpRecoveryDecision({ status }), {
      label: "Reboot into PRP recovery", boot: true, canContinue: true, preferContinue: false,
    });
    assert.ok(!prpRecoveryDecision({ status }, { osChecked: true, osInstalled: false }).canContinue);
  }
  for (const msg of ["MinKernel mode", "MinKernel is already running", "fastboot reboot recovery", "fastboot continue", "fastboot oem boot", "images/index.toml"]) {
    assert.doesNotMatch(actionableFlashError(msg, "prp"), /debugging|adb/i);
  }
});

test("only a confirmed bootable OS makes Continue boot primary, independently of PRP", () => {
  for (const info of [null, ...["unknown", "not_installed", "outdated", "current", "unavailable"].map(status => ({ status }))]) {
    const installed = prpRecoveryDecision(info, { osChecked: true, osInstalled: true });
    assert.ok(installed.canContinue && installed.preferContinue);
    const absent = prpRecoveryDecision(info, { osChecked: true, osInstalled: false });
    assert.ok(!absent.canContinue && !absent.preferContinue);
    assert.ok(!prpRecoveryDecision(info, { osChecked: false, osInstalled: true }).preferContinue);
  }
});

test("unsupported stage0 probes explain the firmware requirement", () => {
  const copy = prpProbeMessage({ prpProbeError: "installedprp: FAILED (remote: 'not implemented in stage0')" });
  assert.match(copy, /newer MinKernel/);
  assert.doesNotMatch(copy, /check again|not installed/i);
  assert.match(prpProbeMessage({ prpProbeError: "timeout" }), /check again/);
});
