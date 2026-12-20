// A flash owns the animation across USB mode changes until recovery or setup takes over.
export function hubStage(state, minkernel, flash, install, setup, booting) {
  if (flash.error || flash.phase === "unlock_required") return "attention";
  if (flash.active) {
    switch (flash.phase) {
      case "download":
        return "download";
      case "verify":
        return "verify";
      case "unlock-check":
        return "unlock";
      case "done":
        return "success";
      case "wait":
      case "boot":
      case "reboot":
        return "wait";
      default:
        return "flash";
    }
  }
  if (state === "oobe") return setup || "oobe";
  if (state === "prp") return install || "prp";
  // The USB watcher can still report MinKernel while recovery starts.
  if (flash.done && flash.stage !== "minkernel-update") return "success";
  if (minkernel) return booting ? "wait" : "minkernel";
  if (flash.done) return "success";
  if (state === "adb_unauthorized") return "authorize";
  return ["adb", "fastboot", "mtp"].includes(state) ? state : "none";
}

// Keep the authored loop running across blueprint changes until the phone sends finish.
export function setupStage(page, error) {
  if (error || page?.error || page?.action === "retry") return "attention";
  if (page?.action === "finish") return "oobe_ready";
  if (!page) return "oobe";
  if (page.progress >= 0) return "oobe_desktop";
  if (/online|network/i.test(page.title)) return "network";
  if (!page.back || page.fields?.some(field => field.type === "password") || /account|user/i.test(page.title)) return "oobe";
  return "oobe_config";
}

export function installStage(step, taskState) {
  if (taskState === "done") return "done";
  if (taskState === "error" || taskState === "cancelled" || step === 4) return "attention";
  if (taskState) return "install";
  return ["network", "disk", "confirm", "install"][step];
}
