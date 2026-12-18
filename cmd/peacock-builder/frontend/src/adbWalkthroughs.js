/* adbWalkthroughs.js: device-specific guidance copy.
 *
 * All per-OEM/per-Android-version walkthrough steps, notes, unlock guides and
 * troubleshooting text live here so the JSX components stay generic.
 */

/* Generic troubleshooting shared by the fallback walkthrough and the
 * unauthorized / not-detected states. */
export const ADB_TROUBLESHOOTING = [
  {
    id: "cable",
    title: "Try a different USB cable or port",
    body: "Many USB cables are charge-only and never carry data. Use the cable that came with the phone and plug directly into the computer (avoid hubs and front-panel ports).",
  },
  {
    id: "usb-mode",
    title: "Change the USB connection mode",
    body: "Unlock the phone, pull down the notification shade, tap the USB notification, and choose File transfer or MTP. On some phones Developer options also has a \"Default USB configuration\" setting.",
  },
  {
    id: "drivers",
    title: "Windows drivers",
    body: "On Windows, install the manufacturer's USB driver or Google's USB Driver package. If the device shows in Device Manager with a warning, update the driver there and reconnect.",
  },
  {
    id: "revoke",
    title: "Revoke stale USB debugging authorizations",
    body: "In Developer options, tap \"Revoke USB debugging authorizations\", then unplug and reconnect the phone. Approve the new \"Allow USB debugging\" prompt on the phone.",
  },
  {
    id: "fingerprint",
    title: "Unauthorized or missing RSA fingerprint prompt",
    body: "If the status is unauthorized, unlock the phone and look for \"Allow USB debugging?\" with this computer's RSA fingerprint. If no prompt appears, toggle USB debugging off and on, revoke authorizations, and reconnect. On Android 11 and newer, enable \"Wireless debugging\" only for wireless ADB. USB debugging is still required here.",
  },
  {
    id: "oem",
    title: "Developer options missing",
    body: "Tap Build number (or MIUI, HyperOS, or ColorOS version) seven times in About phone. Enter your lock screen PIN if prompted. On some carrier-locked phones the OEM unlocking toggle is greyed out until the phone is carrier-unlocked.",
  },
];

/* ===== ADB enable walkthroughs, keyed by OEM + Android major ============ */

function stockSteps(major) {
  const older = major != null && major <= 11;
  const path = older
    ? "Settings, then System, then Advanced, then Developer options"
    : "Settings, then System, then Developer options";
  return {
    path,
    steps: [
      "Open Settings, then About phone (on some builds: About device).",
      "Find Build number at the bottom and tap it 7 times. Enter your PIN or pattern if asked. A toast says \"You are now a developer!\"",
      `Go back and open ${path}. If you don't see Developer options, use the search icon in Settings and search for \"Developer options\".`,
      "Turn on USB debugging. Leave \"Verify apps over USB\" alone.",
      "Plug the phone into the computer with a data-capable USB cable.",
      "On the phone, tap the USB notification and choose File transfer or MTP (not \"Charging only\").",
      "Watch the phone screen for \"Allow USB debugging?\" and tap Allow (check \"Always allow from this computer\" if you trust the PC).",
    ],
    notes: older
      ? ["Android 8 to 11 builds usually hide Developer options behind System, then Advanced. Android 9 and newer can also find it via Settings search."]
      : ["Android 12 to 16 builds place Developer options directly under Settings, then System on Pixel and AOSP. Some OEM skins rename System to Additional settings."],
  };
}

function samsungSteps() {
  return {
    path: "Settings, then Developer options",
    steps: [
      "Open Settings, then About phone, then Software information.",
      "Tap Build number 7 times. Enter your phone PIN or pattern when asked (One UI asks once after the first few taps).",
      "Go back to Settings, then Developer options (it appears near the bottom of Settings).",
      "Turn on USB debugging.",
      "Plug the phone into the computer. On Samsung, change the USB configuration notification to File transfer or MTP (or keep it on the default and approve debugging).",
      "Unlock the phone screen and accept the \"Allow USB debugging?\" prompt with this computer's RSA fingerprint.",
    ],
    notes: [
      "Samsung One UI also has \"USB debugging (Security settings)\". That is only needed for simulating input; leave it off unless asked.",
      "If the RSA prompt is hidden behind the lock screen, unlock the phone while connected and reconnect.",
    ],
  };
}

function xiaomiSteps() {
  return {
    path: "Settings, then Additional settings, then Developer options",
    steps: [
      "Open Settings, then About phone.",
      "Tap MIUI version (MIUI) or HyperOS version (HyperOS) 7 times until developer mode is enabled.",
      "Go back to Settings, then Additional settings, then Developer options (on HyperOS it may be under Settings, then Additional settings).",
      "Turn on USB debugging.",
      "Also enable \"USB debugging (Security settings)\" and \"Install via USB\" if those toggles are present. Xiaomi may ask you to sign in to a Mi account and wait briefly before they enable.",
      "Plug the phone into the computer, choose File transfer or MTP in the USB notification, and approve the RSA debugging prompt on the phone.",
    ],
    notes: [
      "Xiaomi phones may require a Mi account signed in and Wi-Fi connected to enable Install via USB. This is a Xiaomi restriction, not a Peacock requirement.",
      "If Developer options asks for a Mi account password, follow the on-screen sign-in; it only unlocks the debugging toggles.",
    ],
  };
}

function oppoSteps() {
  return {
    path: "Settings, then System settings, then Developer options",
    steps: [
      "Open Settings, then About device.",
      "Tap Version (ColorOS 12 and newer) or Build number (older ColorOS) 7 times. Enter your lock screen PIN when prompted.",
      "Go back to Settings, then System settings, then Developer options (on some builds: Additional settings, then Developer options).",
      "Turn on USB debugging.",
      "If the option exists, also enable \"Disable permission monitoring\". ColorOS uses it to block some ADB operations otherwise.",
      "Plug the phone into the computer, choose File transfer or MTP, and accept the \"Allow USB debugging?\" RSA prompt on the phone.",
    ],
    notes: [
      "OPPO and Realme both use ColorOS or realme UI with the same Developer options layout. OnePlus OxygenOS 12 and newer follows a similar path under System settings.",
      "If USB debugging won't stay on, turn off \"Disable permission monitoring\", reboot, and re-enable it.",
    ],
  };
}

function genericSteps() {
  return {
    path: "Settings, then System, then Developer options",
    steps: [
      "Open Settings, then About phone (or About device).",
      "Find Build number, or the MIUI, ColorOS, or One UI version entry, and tap it 7 times.",
      "Return to Settings and look for Developer options (try System, Additional settings, or the Settings search bar).",
      "Turn on USB debugging, then plug the phone in and choose File transfer or MTP.",
      "Approve the \"Allow USB debugging?\" RSA prompt on the phone screen.",
    ],
    notes: [
      "Every Android phone hides the same Developer options toggle somewhere in Settings; the Settings search box finds \"Developer options\" on almost all builds.",
    ],
  };
}

/* OEM table: `variants` are checked in order against the Android major
 * version. `make` returns the explicit step/note block. */
export const OEM_WALKTHROUGHS = {
  google: {
    label: "Google / stock Android",
    matchers: ["google", "pixel", "aosp", "android"],
    variants: [
      { min: 12, max: 16, make: () => stockSteps(13) },
      { min: 8, max: 11, make: () => stockSteps(10) },
    ],
    fallback: () => ({ ...stockSteps(null), steps: stockSteps(13).steps, notes: [...stockSteps(13).notes, "Android version unknown. These steps match Android 12 and newer; on Android 8 to 11 look under System, then Advanced."] }),
  },
  samsung: {
    label: "Samsung One UI",
    matchers: ["samsung"],
    variants: [
      { min: 8, max: 20, make: samsungSteps },
    ],
    fallback: samsungSteps,
  },
  xiaomi: {
    label: "Xiaomi MIUI / HyperOS",
    matchers: ["xiaomi", "redmi", "poco", "mi "],
    variants: [
      { min: 8, max: 20, make: xiaomiSteps },
    ],
    fallback: xiaomiSteps,
  },
  oppo: {
    label: "OPPO / Realme ColorOS",
    matchers: ["oppo", "realme", "oneplus", "coloros"],
    variants: [
      { min: 8, max: 20, make: oppoSteps },
    ],
    fallback: oppoSteps,
  },
  generic: {
    label: "Android device",
    matchers: [],
    variants: [],
    fallback: genericSteps,
  },
};

/* detectOem maps manufacturer/model strings to an OEM key. */
export function detectOem(manufacturer, model) {
  const hay = `${manufacturer || ""} ${model || ""}`.toLowerCase();
  if (!hay.trim()) return "generic";
  if (/\b(google|pixel)\b/.test(hay)) return "google";
  if (/samsung/.test(hay)) return "samsung";
  if (/xiaomi|redmi|poco/.test(hay)) return "xiaomi";
  if (/oppo|realme|oneplus/.test(hay)) return "oppo";
  return "generic";
}

/* androidMajor parses "13", "Android 13", "14.0" to 13/14; null if unknown. */
export function androidMajor(version) {
  if (version == null) return null;
  const m = String(version).match(/(\d{1,2})/);
  if (!m) return null;
  const n = parseInt(m[1], 10);
  return Number.isFinite(n) && n >= 5 && n <= 30 ? n : null;
}

/* pickAdbWalkthrough returns the guidance for a connected MTP device. */
export function pickAdbWalkthrough({ manufacturer, model, androidVersion } = {}) {
  const major = androidMajor(androidVersion);
  const oem = detectOem(manufacturer, model);
  const entry = OEM_WALKTHROUGHS[oem] || OEM_WALKTHROUGHS.generic;
  let variant = null;
  if (major != null) {
    variant = entry.variants.find((v) =>
      (v.min == null || major >= v.min) && (v.max == null || major <= v.max)
    ) || null;
  }
  const body = variant ? variant.make() : entry.fallback();
  return {
    oem,
    oemLabel: entry.label,
    androidMajor: major,
    androidLabel: major != null ? `Android ${major}` : "Android version unknown",
    title: oem === "generic"
      ? "Enable USB debugging on your phone"
      : `Enable USB debugging on your ${entry.label} phone`,
    ...body,
    troubleshooting: ADB_TROUBLESHOOTING,
  };
}

/* ===== Bootloader unlock guides (used by AdbDeviceCard) ================== */

export const UNLOCK_GUIDES = {
  google: {
    title: "Google Pixel and stock Android unlock",
    blurb: "Pixel phones can be unlocked officially through fastboot. Unlocking wipes all data.",
    steps: [
      "Open Settings, then About phone, tap Build number 7 times.",
      "Go to Settings, then System, then Developer options and turn on OEM unlocking and USB debugging.",
      "Connect the phone to the computer and approve the RSA debugging prompt.",
      "Reboot to the bootloader with `adb reboot bootloader` (or hold Power and Volume Down).",
      "Run `fastboot flashing unlock` and confirm with the Volume keys and Power button on the phone. This erases all user data.",
      "After it wipes and reboots, let Android finish setup or boot straight back to the bootloader.",
      "If the phone reports unlocked, come back to Peacock. The card updates automatically.",
    ],
  },
  samsung: {
    title: "Samsung unlock in Download Mode with Heimdall",
    blurb: "Samsung phones use Download Mode rather than fastboot. Enable OEM unlocking first or flashing recovery will be rejected.",
    steps: [
      "Open Settings, then About phone, then Software information, tap Build number 7 times.",
      "Go to Settings, then Developer options and turn on OEM unlocking and USB debugging.",
      "Power the phone completely off.",
      "Hold Power, Volume Down, and Home (or Power and Volume Down on newer models without a Home button) until the warning screen appears, then press Volume Up to enter Download Mode.",
      "Connect USB. On the first Download Mode boot after enabling OEM unlocking, confirm the bootloader unlock prompt with Volume Up if shown.",
      "Return to Peacock and flash PRP recovery. Samsung uses Heimdall, which talks to Download Mode directly.",
    ],
  },
  xiaomi: {
    title: "Xiaomi unlock with Mi Unlock and a waiting period",
    blurb: "Xiaomi requires Mi Unlock (Windows) and a 7 to 14 day waiting period after binding your Mi account.",
    steps: [
      "Open Settings, then About phone, tap MIUI or HyperOS version 7 times.",
      "In Settings, then Additional settings, then Developer options, turn on OEM unlocking and USB debugging, and add your Mi account under Mi Unlock status.",
      "On a Windows PC, install Mi Unlock from Xiaomi's official site, sign in with the same Mi account, and bind the phone.",
      "Connect the phone in fastboot mode (hold Power and Volume Down) and click Unlock in Mi Unlock. Xiaomi starts the waiting period.",
      "After 7 to 14 days, repeat the Mi Unlock step. The phone reboots and wipes data.",
      "Come back to Peacock when fastboot reports unlocked. The card updates automatically.",
    ],
  },
  oppo: {
    title: "OPPO and Realme unlock with Deep Testing",
    blurb: "ColorOS requires OPPO's Deep Testing app and a mandatory 7-day waiting period.",
    steps: [
      "Open Settings, then About device, tap Version or Build number 7 times.",
      "In Settings, then System settings, then Developer options, turn on OEM unlocking and USB debugging.",
      "Open OPPO's Deep Testing app (dial *#*#82284#*#* if it isn't in the app drawer) and apply for permission.",
      "Wait 7 days as required by ColorOS.",
      "After approval, reboot to fastboot (hold Power and Volume Down) and run `fastboot flashing unlock` (or `fastboot oem unlock` on older models).",
      "Confirm on the phone and let it wipe. Return to Peacock when unlocked.",
    ],
  },
  generic: {
    title: "Unlock your bootloader",
    blurb: "Unlocking lets the computer replace the recovery partition. Every Android maker hides the toggle in Developer options; unlocking usually wipes user data.",
    steps: [
      "Open Settings, then About phone, tap Build number 7 times to enable Developer options.",
      "Turn on OEM unlocking and USB debugging in Developer options.",
      "Connect to the computer and approve the RSA debugging prompt.",
      "Reboot to the bootloader with `adb reboot bootloader` or hold Power and Volume Down.",
      "Run `fastboot flashing unlock` (or `fastboot oem unlock` on older devices) and confirm on the phone with the Volume and Power keys.",
      "The phone wipes data and reboots. Come back to Peacock once fastboot reports it unlocked.",
    ],
  },
};

export function unlockGuideFor({ manufacturer, model } = {}) {
  const oem = detectOem(manufacturer, model);
  return { oem, ...(UNLOCK_GUIDES[oem] || UNLOCK_GUIDES.generic) };
}
