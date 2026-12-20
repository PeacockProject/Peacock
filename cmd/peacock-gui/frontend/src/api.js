/* api.js: Wails binding + event shims for the frontend.
 *
 * Resolution order for bindings:
 *   1. generated wailsjs/go/main/App module (import.meta.glob keeps Vite
 *      happy when the module has not been scaffolded yet),
 *   2. window.go.main.App injected by the Wails runtime,
 *   3. null: pure `npm run dev` preview. Device/PRP flows surface that as
 *      "desktop backend unavailable" instead of faking hardware state.
 */

function wailsApp() {
  return (typeof window !== "undefined"
    && window.go && window.go.main && window.go.main.App) || null;
}

let _appPromise = null;
async function getGeneratedApp() {
  if (_appPromise) return _appPromise;
  _appPromise = (async () => {
    try {
      const modules = import.meta.glob("./wailsjs/go/main/App.js");
      const loader = modules["./wailsjs/go/main/App.js"];
      if (typeof loader !== "function") return null;
      return await loader();
    } catch (_err) {
      return null;
    }
  })();
  return _appPromise;
}

// callApp tries the generated module first, then window.go.main.App.
// Returns null when no binding exists at all.
async function callApp(method, ...args) {
  // Generated bindings forward to window.go, which is absent in browser previews.
  if (!wailsApp()) return null;
  const mod = await getGeneratedApp();
  if (mod && typeof mod[method] === "function") {
    return mod[method](...args);
  }
  const app = wailsApp();
  if (app && typeof app[method] === "function") {
    return app[method](...args);
  }
  return null;
}

/* hasBackend reports whether a Wails binding target is reachable. In the
 * pure-vite preview this is false (device actions stay disabled). */
export function hasBackend() {
  return !!wailsApp();
}

/* ---- events --------------------------------------------------------------
 *
 * Wails events are fire-and-forget and most payloads are JSON strings.
 * `onEvent` returns an unsubscribe function; `onJSON` / `onText` parse the
 * payload shape the backend emits. In plain vite dev they are no-ops. */

export function onEvent(name, cb) {
  const rt = typeof window !== "undefined" ? window.runtime : null;
  if (!rt || typeof rt.EventsOn !== "function") return () => {};
  const off = rt.EventsOn(name, cb);
  return typeof off === "function" ? off : () => {};
}

export function parseJSONPayload(payload, fallback = null) {
  if (payload == null) return fallback;
  if (typeof payload === "object") return payload;
  try {
    return JSON.parse(String(payload));
  } catch (_err) {
    return fallback;
  }
}

export function onJSON(name, cb) {
  return onEvent(name, (payload) => {
    const parsed = parseJSONPayload(payload, null);
    if (parsed != null) cb(parsed);
  });
}

export function onText(name, cb) {
  return onEvent(name, (payload) => {
    if (payload == null) return;
    cb(typeof payload === "string" ? payload : String(payload));
  });
}

/* ---- logs ---------------------------------------------------------------- */

export const GetLog = async (channel) => {
  const real = await callApp("GetLog", channel || "");
  return typeof real === "string" ? real : "";
};

/* ---- device watcher + signed genmirror catalog ------------------------- */

export const CheckDevice = async () => {
  if (!hasBackend()) throw new Error("Open the desktop app to check USB devices.");
  return callApp("CheckDevice");
};

export const GetDeviceState = async () => {
  const real = await callApp("GetDeviceState");
  return real && typeof real === "object" ? real : null;
};

export const RefreshCatalog = async () => {
  const real = await callApp("RefreshCatalog");
  return real && typeof real === "object" ? real : null;
};

export const CatalogStatus = async () => {
  const real = await callApp("CatalogStatus");
  return real && typeof real === "object" ? real : null;
};

export const CatalogDevices = async () => {
  const real = await callApp("CatalogDevices");
  return Array.isArray(real) ? real : [];
};

export const CatalogFlavors = async () => {
  const real = await callApp("CatalogFlavors");
  return Array.isArray(real) ? real : [];
};

export const StartFlashPRP = async (port, method) => {
  const real = await callApp("StartFlashPRP", port || "", method || "");
  if (typeof real === "string" && real) return real;
  if (hasBackend()) throw new Error("The flash didn't start. Try again.");
  throw new Error("The desktop backend isn't available.");
};

export async function StartUpdateMinkernel(port, installed, latest) {
  const id = await callApp("StartUpdateMinkernel", port, installed, latest);
  if (!id) throw new Error("MinKernel update requires the updated desktop backend.");
  return id;
}

export const StartFlashMinkernel = async (port) => {
  const real = await callApp("StartFlashMinkernel", port || "");
  if (typeof real === "string" && real) return real;
  if (hasBackend()) throw new Error("The MinKernel flash didn't start. Try again.");
  throw new Error("The desktop backend isn't available.");
};

export const CancelTask = async (id) => {
  const real = await callApp("CancelTask", id || "");
  return real === true;
};

/* ---- PRP control session ------------------------------------------------ */

export const PRPConnect = async () => {
  const real = await callApp("PRPConnect");
  if (real && typeof real === "object") return real;
  if (hasBackend()) throw new Error("Couldn't connect to the recovery session.");
  throw new Error("The desktop backend isn't available.");
};

export const PRPDisconnect = async () => {
  await callApp("PRPDisconnect");
};

export const PRPAnswerPrompt = async (id, result) => {
  const resultJSON = typeof result === "string" ? result : JSON.stringify(result || {});
  await callApp("PRPAnswerPrompt", id || "", resultJSON);
};

export const PRPState = async () => {
  const real = await callApp("PRPState");
  return real && typeof real === "object" ? real : null;
};

export const PRPListTargets = async () => {
  const real = await callApp("PRPListTargets");
  return Array.isArray(real) ? real : [];
};

export const PRPListFlavors = async () => {
  const real = await callApp("PRPListFlavors");
  return real && typeof real === "object" ? real : null;
};

export const PRPProxyStatus = async () => {
  const real = await callApp("PRPProxyStatus");
  if (real && typeof real === "object") return real;
  return { active: false, proxyUrl: "" };
};

export const PRPStartInstall = async (cfg) => {
  const cfgJSON = typeof cfg === "string" ? cfg : JSON.stringify(cfg || {});
  const real = await callApp("PRPStartInstall", cfgJSON);
  if (typeof real === "string" && real) return real;
  if (hasBackend()) throw new Error("The installer didn't start. Try again.");
  throw new Error("The desktop backend isn't available.");
};

export const PRPCancelInstall = async (taskID) => {
  await callApp("PRPCancelInstall", taskID || "");
};

export const PRPTaskLogs = async (taskID, sinceSeq = 0) => {
  const real = await callApp("PRPTaskLogs", taskID || "", sinceSeq || 0);
  if (real && typeof real === "object") return real;
  return { lines: [], nextSeq: sinceSeq || 0 };
};

export const PRPSetDefaultFlavor = async (name) => {
  await callApp("PRPSetDefaultFlavor", name || "");
};

export const PRPAddFlavor = async (name) => {
  const real = await callApp("PRPAddFlavor", name || "");
  if (typeof real === "string" && real) return real;
  if (hasBackend()) throw new Error("The flavor couldn't be added. Try again.");
  throw new Error("The desktop backend isn't available.");
};

export const PRPRemoveFlavor = async (name, newDefault) => {
  const real = await callApp("PRPRemoveFlavor", name || "", newDefault || "");
  if (typeof real === "string" && real) return real;
  if (hasBackend()) throw new Error("The flavor couldn't be removed. Try again.");
  throw new Error("The desktop backend isn't available.");
};

export const PRPNetworkScan = async (country) => {
  const real = await callApp("PRPNetworkScan", country || "");
  if (real && typeof real === "object") return real;
  return { networks: [], count: 0 };
};

export const PRPNetworkConnect = async (ssid, psk, country) => {
  await callApp("PRPNetworkConnect", ssid || "", psk || "", country || "");
};

export const PRPReboot = async (target) => {
  await callApp("PRPReboot", target || "system");
};

export const PRPTerminalOpen = async (cols, rows) => {
  const real = await callApp("PRPTerminalOpen", cols || 80, rows || 24);
  return real && typeof real === "object" ? real : null;
};

export const PRPTerminalWrite = async (id, dataBase64) => {
  await callApp("PRPTerminalWrite", id || "", dataBase64 || "");
};

export const PRPTerminalResize = async (id, cols, rows) => {
  await callApp("PRPTerminalResize", id || "", cols || 80, rows || 24);
};

export const PRPTerminalClose = async (id) => {
  await callApp("PRPTerminalClose", id || "");
};

async function recoveryCall(method, port) {
  if (!hasBackend() || typeof wailsApp()?.[method] !== "function") {
    throw new Error("MinKernel recovery requires the updated desktop backend.");
  }
  return callApp(method, port);
}

export async function GetPRPRecoveryInfo(port) {
  const info = await recoveryCall("GetPRPRecoveryInfo", port);
  if (!info?.status) throw new Error("No PRP recovery status returned.");
  return info;
}
export const RebootPRPRecovery = (port) => recoveryCall("RebootPRPRecovery", port);
export const ContinueMinkernelBoot = (port) => recoveryCall("ContinueMinkernelBoot", port);

export const OOBEFingerprint = () => callApp("OOBEFingerprint");
export const OOBEConnect = code => callApp("OOBEConnect", code);
export const OOBEDisconnect = () => callApp("OOBEDisconnect");
export const OOBEPage = () => callApp("OOBEPage");
export const OOBEAnswer = (revision, action, values) => callApp("OOBEAnswer", revision, action, values);
