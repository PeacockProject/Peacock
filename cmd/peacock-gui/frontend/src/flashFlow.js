/* flashFlow.js: pure helpers shared by the MinKernel / PRP UI cards.
 *
 * Kept free of React so node --test can verify the flow guards and copy
 * directly. */
import { isMinkernelProduct } from "./catalogMatch.js";

export function catalogUsesMinkernel(dev) {
  return !!(dev && dev.bootloader && String(dev.bootloader.kind || "").toLowerCase() === "minkernel");
}

/* MinKernel fastboot reports a product or serial that identifies MinKernel
 * itself. The remembered minkernelFlashed flag is a separate guard and does
 * not mean the phone is currently in MinKernel fastboot. */
export function resolveMinkernelMode({ fastboot, product } = {}) {
  const fb = fastboot || {};
  const prod = String(product || fb.product || "");
  return !!(fb.minkernel || isMinkernelProduct(prod));
}

/* A flash task blocks card actions for its port while active, and after done
 * until the device view changes or the panel is dismissed. */
export function flashWorkingFor(flash, dev) {
  if (!flash || typeof flash !== "object") return false;
  if (!flash.active && !flash.done) return false;
  const flashPort = String(flash.port || "").trim().toLowerCase();
  const devPort = String((dev && dev.port) || "").trim().toLowerCase();
  if (flashPort && devPort && flashPort !== devPort) return false;
  return true;
}

/* Flash MinKernel is offered only before stage 1 has run for this device: never
 * in MinKernel mode, never after MinKernel was flashed, and never mid-workflow. */
export function canOfferMinkernelFlash({ catalogMinkernel, minkernelMode, minkernelFlashed, flashWorking }) {
  return !!(catalogMinkernel && !minkernelMode && !minkernelFlashed && !flashWorking);
}

/* Install PRP recovery is offered for legacy recipes from their supported
 * mode, and for MinKernel recipes only once MinKernel fastboot is running.
 * It is never offered while a flash owns the phone. */
export function canOfferPrpFlash({ catalogMinkernel, minkernelMode, flashWorking }) {
  if (flashWorking) return false;
  return catalogMinkernel ? !!minkernelMode : true;
}

/* Status lines from MinKernel fastboot OEM probes: whether the PRP recovery
 * marker footer is present and which version it carries, and whether
 * peacock_boot holds a bootable PeacockOS entry. Only entries the phone
 * answered appear; older MinKernel builds leave them unchecked. */
export function fastbootInstallStatus(fastboot) {
  const fb = fastboot || {};
  const lines = [];
  if (fb.prpChecked) {
    const version = String(fb.prpVersion || "").trim();
    if (fb.prpInstalled) {
      if (version) {
        lines.push(`PRP recovery ${version} is installed on this phone.`);
      } else if (fb.prpVersionUnreadable) {
        lines.push("PRP recovery is installed on this phone, but its version marker is malformed. Reinstall PRP recovery from Peacock to repair it.");
      } else {
        lines.push("PRP recovery is installed on this phone. Its version could not be read.");
      }
    } else {
      lines.push("No PRP recovery image is installed on this phone yet.");
    }
  }
  if (fb.osChecked) {
    lines.push(fb.osInstalled
      ? "A bootable PeacockOS installation is present on this phone."
      : "No bootable PeacockOS installation is present on this phone yet.");
  }
  return lines;
}

export function flashWorkflowTitle(flash) {
  const f = flash || {};
  if (f.stage === "minkernel-update") return f.done ? "MinKernel updated" : "Updating MinKernel";
  if (f.done) return f.stage === "minkernel" ? "MinKernel flashed" : "PRP recovery flashed";
  if (f.phase === "wait") return f.message || "Waiting for phone restart";
  if (f.stage === "minkernel") return "MinKernel flash in progress";
  return "PRP recovery install in progress";
}

export function actionableFlashError(message, stage) {
  const m = String(message || "");
  const l = m.toLowerCase();
  if (stage === "minkernel-update") return m;
  const mk = stage === "minkernel";
  if (!l) return "";
  if (l.includes("cancelled") || l.includes("canceled")) {
    return `${mk ? "The MinKernel flash" : "The PRP recovery flash"} was cancelled before it finished. Keep the phone connected, check its current mode on this screen, and press Retry to continue.`;
  }
  if (l.includes("minkernel is already running")) {
    return "MinKernel is already running on this phone. Keep the phone connected and use the PRP recovery options on the device screen.";
  }
  if (/reboot recovery|fastboot continue|oem boot|minkernel mode/.test(l)) {
    return "Check that the phone is still in MinKernel fastboot and connected over USB, then try again.";
  }
  if (l.includes("already running")) {
    return "A flash is already running on this phone. Wait for it to finish or cancel it, then press Retry.";
  }
  if (l.includes("already flashed")) {
    return "MinKernel has already been flashed on this phone. Keep the phone connected; once it is in MinKernel fastboot, use Install PRP recovery on the device screen below.";
  }
  if (l.includes("running prp recovery") || l.includes("in prp recovery")) {
    return "The phone is already in PRP recovery. Continue with installing PeacockOS from the PRP dashboard.";
  }
  if (l.includes("does not use minkernel")) {
    return "This phone's signed recipe doesn't use MinKernel. Refresh the device list and check the device screen.";
  }
  if (l.includes("locked") || l.includes("unlock")) {
    return "The bootloader is still locked. Unlock it first: enable OEM unlocking in Developer options, run the fastboot unlock command, then press Retry.";
  }
  if (l.includes("no minkernel image") || l.includes("no bootloader image") ||
    l.includes("no boot_partition") || l.includes("has no boot_partition")) {
    return "The signed device list has no complete bootloader recipe for this phone. Refresh the device list and press Retry.";
  }
  if (l.includes("is not minkernel") || l.includes("not minkernel") ||
    l.includes("not in minkernel") || l.includes("flash minkernel first")) {
    return "The phone isn't in MinKernel fastboot yet. Keep the phone connected and let it restart into MinKernel so Peacock can continue. If MinKernel hasn't been flashed on this phone yet, use Flash MinKernel on the device screen.";
  }
  if (l.includes("cannot use lk2nd") || l.includes("minkernel recipe")) {
    return "The signed device recipe has a conflicting bootloader setup. Refresh the device list and press Retry.";
  }
  if (l.includes("signature") || l.includes("sha256") || l.includes("verify") || l.includes("minisign")) {
    return "The downloaded image failed signature or checksum verification. The file was rejected and nothing was flashed. Check your network or mirror and press Retry.";
  }
  if (l.includes("could not boot recovery")) {
    return "Recovery didn't start after flashing. Keep the phone connected, check that the phone powers on, and press Retry.";
  }
  if (l.includes("flash tools") || l.includes("provision") || l.includes("chroot") || (l.includes("heimdall") && l.includes("unavailable"))) {
    return "The flash tools aren't ready yet. The first run downloads fastboot and heimdall into a chroot. Check internet access and admin (sudo) rights, then press Retry.";
  }
  if (l.includes("permission") || l.includes("denied") || l.includes("operation not permitted") || l.includes("udev")) {
    return "USB permission was denied. Check your udev rules on Linux, or your driver and admin permissions on Windows and macOS, reconnect the phone, and press Retry.";
  }
  if (l.includes("download mode") || l.includes("heimdall")) {
    return "No Samsung device was found in Download Mode. Power off, boot into Download Mode, connect USB, and press Retry.";
  }
  if (l.includes("download") || l.includes("catalog") || l.includes("index.toml") || l.includes("network") || l.includes("no such host")) {
    return `Peacock couldn't download or verify the ${mk ? "MinKernel" : "PRP recovery"} image. Check the internet connection and press Retry.`;
  }
  if (l.includes("did not appear") || l.includes("did not reappear") ||
    l.includes("did not start") || l.includes("did not restart")) {
    if (mk || l.includes("minkernel")) {
      return "The phone didn't come back in MinKernel after restarting. Keep the USB cable connected, check that the phone powers on, and press Retry.";
    }
    return "The phone didn't come back after restarting. Check the USB cable, keep the phone connected, and press Retry.";
  }
  if (l.includes("product") || l.includes("bootloader")) {
    return "Fastboot reported a different product than this phone's signed recipe expects. Put the phone in the required bootloader mode, then press Retry.";
  }
  if (l.includes("fastboot") || l.includes("no fastboot")) {
    return "The phone isn't visible over fastboot. Connect it with a data-capable USB cable in fastboot mode, and press Retry.";
  }
  if (l.includes("adb")) {
    return "ADB couldn't find an authorized device. Unlock the phone, approve the USB debugging prompt, and press Retry.";
  }
  return "Check the flash log for the last completed step. Keep the phone connected and press Retry to review the device.";
}

export function minkernelPlatform({ product, serial } = {}) {
  if (isMinkernelProduct(product)) {
    return /mimkermel23$/i.test(product.trim()) ? "mtk" : "qcom";
  }
  return /^minkernel(-|$)/i.test(String(serial || "").trim()) ? "qcom" : "unknown";
}

export function isMinkernelState(st) {
  if (!["mtp", "fastboot"].includes(st?.state)) return false;
  const usb = st[st.state] || {};
  return !!usb.minkernel || minkernelPlatform({ product: usb.product, serial: usb.serial || st.serial }) !== "unknown" ||
    (st.state === "mtp" && /^minkernel$/i.test((usb.manufacturer || "").trim()));
}

export function prpRecoveryDecision(info, fb = {}) {
  const boot = ["current", "unavailable"].includes(info?.status);
  const upgrade = info?.status === "outdated";
  // installedos is independent of the PRP version and mirror availability.
  const preferContinue = fb.osChecked === true && fb.osInstalled === true;
  return {
    boot,
    preferContinue,
    canContinue: preferContinue || (boot && !fb.osChecked),
    label: boot ? "Reboot into PRP recovery" : upgrade ? "Upgrade PRP recovery" : "Install PRP recovery",
  };
}

export function prpProbeMessage(fb) {
  if (fb.prpChecked) return "";
  if (/not implemented in stage0|unknown command|unsupported command/i.test(fb.prpProbeError || "")) {
    return "This MinKernel build can’t check the installed PRP version. Version detection requires a newer MinKernel build and a PRP image with a version marker.";
  }
  return "Couldn’t read PRP recovery status yet. Keep the phone connected and check again.";
}
