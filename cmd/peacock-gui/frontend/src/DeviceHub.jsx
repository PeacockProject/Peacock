/* DeviceHub.jsx: device-centric hub driven by device:state.
 *
 * Detects none / mtp / adb_unauthorized / adb / fastboot / prp from the Go
 * watcher and renders the matching card. The flash progress panel lives at
 * hub level so it survives adb→fastboot→prp transitions. */
import React from "react";
import { AppShell, Btn, WaitingIndicator } from "./shared.jsx";
import {
  GetDeviceState,
  CatalogDevices,
  RefreshCatalog,
  StartFlashPRP,
  StartFlashMinkernel,
  StartUpdateMinkernel,
  CancelTask,
  onJSON,
  onText,
} from "./api.js";
import { APP_VERSION } from "./meta.js";
import AdbEnableWalkthrough, { AdbUnauthorizedPanel } from "./AdbEnableWalkthrough.jsx";
import AdbDeviceCard from "./AdbDeviceCard.jsx";
import FastbootCard from "./FastbootCard.jsx";
import PrpDashboard from "./PrpDashboard.jsx";
import OobeSetup from "./OobeSetup.jsx";
import FlashPanel from "./FlashPanel.jsx";
import { findCatalogDevice } from "./catalogMatch.js";
import { errText } from "./util.js";
import { catalogUsesMinkernel, isMinkernelState } from "./flashFlow.js";

const EMPTY_FLASH = {
  taskId: "",
  stage: "",
  phase: "",
  percent: 0,
  message: "",
  active: false,
  done: false,
  error: "",
  errorPhase: "",
  log: "",
  logVersion: 0,
  port: "",
  method: "",
};

function normalizeDevice(st) {
  const d = (st && typeof st === "object") ? st : {};
  return {
    ...d,
    state: d.state || "none",
    unlock: d.unlock || "unknown",
  };
}

function errorPhaseFor(phase, message) {
  const p = String(phase || "");
  if (p === "unlock_required" || p === "unlock-check") return "unlock";
  if (p === "download" || p === "verify") return "prepare";
  if (p === "bootloader") return "bootloader";
  if (p === "recovery" || p === "adb" || p === "write") return "recovery";
  if (p === "reboot" || p === "done") return "wait";
  const l = String(message || "").toLowerCase();
  if (l.includes("unlock") || l.includes("locked")) return "unlock";
  if (l.includes("product") || l.includes("minkernel") || l.includes("bootloader")) return "bootloader";
  if (l.includes("recovery") || l.includes("adb") || l.includes("heimdall") || l.includes("download mode")) return "recovery";
  return "prepare";
}

const STATE_UI = {
  none: { label: "Not connected", tone: "none" },
  mtp: { label: "File transfer", tone: "warn" },
  adb_unauthorized: { label: "Allow debugging", tone: "warn" },
  adb: { label: "Connected", tone: "ok" },
  fastboot: { label: "Fastboot", tone: "ok" },
  oobe: { label: "First boot", tone: "ok" },
  prp: { label: "Recovery connected", tone: "ok" },
};

export default function DeviceHub({ appClass }) {
  const [deviceState, setDeviceState] = React.useState(null);
  const [deviceLoaded, setDeviceLoaded] = React.useState(false);
  const [catalogDevices, setCatalogDevices] = React.useState([]);
  const [catalogError, setCatalogError] = React.useState("");
  const [catalogLoaded, setCatalogLoaded] = React.useState(false);
  const [catalogBusy, setCatalogBusy] = React.useState(false);
  const [flash, setFlash] = React.useState(EMPTY_FLASH);
  const [minkernelFlashedPorts, setMinkernelFlashedPorts] = React.useState({});

  const aliveRef = React.useRef(true);
  const deviceRef = React.useRef(null);
  const catalogDevicesRef = React.useRef([]);
  const lastFlashRef = React.useRef(null);

  React.useEffect(() => { deviceRef.current = deviceState; }, [deviceState]);
  React.useEffect(() => { catalogDevicesRef.current = catalogDevices; }, [catalogDevices]);

  const loadCatalog = React.useCallback(async () => {
    try {
      const list = await CatalogDevices();
      if (!aliveRef.current) return;
      setCatalogDevices(Array.isArray(list) ? list : []);
      setCatalogError("");
      setCatalogLoaded(true);
    } catch (e) {
      if (!aliveRef.current) return;
      setCatalogError(errText(e));
      setCatalogLoaded(true);
    }
  }, []);

  const refreshDevice = React.useCallback(async () => {
    try {
      const st = await GetDeviceState();
      if (aliveRef.current && st && typeof st === "object") setDeviceState(normalizeDevice(st));
    } catch (_e) { /* watcher keeps polling */ }
  }, []);

  const refreshCatalog = React.useCallback(async () => {
    if (catalogBusy) return;
    setCatalogBusy(true);
    try {
      await RefreshCatalog();
    } catch (_e) { /* loadCatalog reports the signed-cache/catalog error */ }
    await loadCatalog();
    if (aliveRef.current) setCatalogBusy(false);
  }, [catalogBusy, loadCatalog]);

  const markMinkernelFlashedPort = React.useCallback((port) => {
    const p = String(port || "").trim().toLowerCase();
    if (!p) return;
    const catDev = (catalogDevicesRef.current || []).find(
      (d) => String((d && d.port) || "").trim().toLowerCase() === p
    );
    if (!catalogUsesMinkernel(catDev)) return;
    setMinkernelFlashedPorts((prev) => (prev[p] ? prev : { ...prev, [p]: true }));
  }, []);

  const startFlashStage = async (stage, method, update) => {
    const dev = deviceRef.current || {};
    const catDev = findCatalogDevice(dev, catalogDevicesRef.current);
    const port = String(dev.matchedPort || (catDev && catDev.port) || "").trim();
    const chosenMethod = String(method || "").trim();
    const stageKind = stage;
    if (!port) {
      setFlash({
        ...EMPTY_FLASH,
        stage: stageKind,
        error: "This device isn't matched to a signed catalog port, so there is no flash recipe to run.",
        errorPhase: "prepare",
      });
      return;
    }
    lastFlashRef.current = { stage: stageKind, port, method: chosenMethod };
    setFlash({
      ...EMPTY_FLASH,
      active: true,
      stage: stageKind,
      phase: "download",
      percent: 1,
      message: stageKind === "minkernel-update" ? "Preparing MinKernel update" : stageKind === "minkernel" ? "Starting MinKernel flash" : "Starting PRP recovery flash",
      port,
      method: chosenMethod,
    });
    try {
      const id = stageKind === "minkernel-update"
        ? await StartUpdateMinkernel(port, update.installed, update.latest)
        : stageKind === "minkernel"
        ? await StartFlashMinkernel(port)
        : await StartFlashPRP(port, chosenMethod);
      if (!aliveRef.current) return;
      setFlash((prev) => ({ ...prev, taskId: id || prev.taskId }));
    } catch (e) {
      if (!aliveRef.current) return;
      const msg = errText(e);
      setFlash((prev) => ({
        ...prev,
        active: false,
        error: msg,
        errorPhase: errorPhaseFor(prev.phase, msg),
      }));
    }
  };

  const startFlash = (method) => startFlashStage("prp", method);
  const startMinkernelFlash = () => startFlashStage("minkernel", "");

  const cancelFlash = async () => {
    const id = flash && flash.taskId;
    if (!id) return;
    setFlash((prev) => ({ ...prev, message: "Cancelling flash" }));
    try { await CancelTask(id); } catch (_e) { /* error event will follow */ }
  };

  const retryFlash = () => {
    const last = lastFlashRef.current;
    const dev = deviceRef.current || {};
    const catDev = findCatalogDevice(dev, catalogDevicesRef.current);
    const port = (flash && flash.port) || (last && last.port) || (catDev && catDev.port) || "";
    const method = (flash && flash.method) || (last && last.method) || "";
    const stage = (flash && flash.stage) || (last && last.stage) || "prp";
    if (stage === "minkernel-update") return;
    if (port) startFlashStage(stage === "minkernel" ? "minkernel" : "prp", method);
    else setFlash({ ...EMPTY_FLASH });
  };

  const dismissFlash = () => {
    if (flash && flash.active) return;
    setFlash({ ...EMPTY_FLASH });
  };

  /* Subscribe to watcher, catalog and flash events once. */
  React.useEffect(() => {
    aliveRef.current = true;
    const offs = [];

    offs.push(onJSON("device:state", (st) => {
      if (!aliveRef.current || !st || typeof st !== "object") return;
      setDeviceState(normalizeDevice(st));
      setDeviceLoaded(true);
    }));

    offs.push(onJSON("catalog:state", (st) => {
      if (!aliveRef.current || !st || typeof st !== "object") return;
      if (st.devices > 0) loadCatalog();
    }));

    offs.push(onJSON("flash:phase", (p) => {
      if (!aliveRef.current || !p || typeof p !== "object") return;
      const last = lastFlashRef.current || {};
      const phasePort = p.port || last.port || "";
      if (p.stage === "prp") markMinkernelFlashedPort(phasePort);
      setFlash((prev) => {
        const stage = p.stage || prev.stage;
        const stageChanged = !!(p.stage && p.stage !== prev.stage);
        return {
          ...prev,
          stage,
          phase: p.phase || prev.phase,
          percent: typeof p.percent === "number" ? p.percent : (stageChanged ? 0 : prev.percent),
          message: p.message || prev.message,
          unlock: p.unlock || prev.unlock,
          manufacturer: p.manufacturer || prev.manufacturer,
          model: p.model || prev.model,
          codename: p.codename || prev.codename,
          port: p.port || prev.port,
          active: prev.done || prev.error ? prev.active : true,
        };
      });
    }));

    offs.push(onText("flash:log", (text) => {
      if (!aliveRef.current || !text) return;
      setFlash((prev) => ({
        ...prev,
        log: (prev.log + text).slice(-400000),
        logVersion: prev.logVersion + 1,
      }));
    }));

    offs.push(onJSON("flash:done", (p) => {
      if (!aliveRef.current || !p || typeof p !== "object") return;
      const stage = p.stage || "";
      const last = lastFlashRef.current || {};
      const donePort = p.port || last.port || "";
      if (stage === "prp") markMinkernelFlashedPort(donePort);
      setFlash((prev) => {
        const resolvedStage = stage || prev.stage || "prp";
        return {
          ...prev,
          taskId: p.taskId || prev.taskId,
          port: p.port || prev.port,
          method: p.method || prev.method,
          stage: resolvedStage,
          image: p.image || prev.image,
          version: p.version || prev.version,
          sha256: p.sha256 || prev.sha256,
          logPath: p.log || prev.logPath,
          active: false,
          done: true,
          error: "",
          errorPhase: "",
          phase: "done",
          percent: 100,
          message: resolvedStage === "minkernel-update" ? "MinKernel updated" : resolvedStage === "minkernel" ? "MinKernel flashed" : "PRP recovery flashed",
          logVersion: prev.logVersion + 1,
        };
      });
    }));

    offs.push(onText("flash:error", (raw) => {
      if (!aliveRef.current) return;
      const msg = typeof raw === "string" ? raw : errText(raw);
      setFlash((prev) => ({
        ...prev,
        active: false,
        error: msg,
        errorPhase: errorPhaseFor(prev.phase, msg),
        logVersion: prev.logVersion + 1,
      }));
    }));

    GetDeviceState()
      .then((st) => {
        if (aliveRef.current && st && typeof st === "object") setDeviceState(normalizeDevice(st));
      })
      .catch(() => {})
      .finally(() => { if (aliveRef.current) setDeviceLoaded(true); });

    loadCatalog();

    return () => {
      aliveRef.current = false;
      offs.forEach((off) => { try { if (typeof off === "function") off(); } catch (_e) { /* ignore */ } });
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const st = deviceState || { state: "none", unlock: "unknown" };
  const stateName = st.state || "none";
  const minkernel = isMinkernelState(st);
  const ui = minkernel ? { label: "MinKernel", tone: "ok" } : STATE_UI[stateName] || STATE_UI.none;
  const matchedDev = findCatalogDevice(st, catalogDevices);
  const matchedPort = String(st.matchedPort || (matchedDev && matchedDev.port) || "").trim().toLowerCase();
  const minkernelFlashed = !!(matchedPort && minkernelFlashedPorts[matchedPort]);

  let title = "No phone connected";
  if (minkernel) {
    title = matchedDev?.name || "MinKernel";
  } else if (stateName === "oobe") {
    title = "PeacockOS setup";
  } else if (stateName === "prp") {
    title = (st.prp && st.prp.name) || (matchedDev && matchedDev.name) || st.model || st.codename || "PRP recovery";
  } else if (stateName === "adb" || stateName === "adb_unauthorized") {
    title = st.model || (matchedDev && matchedDev.name) || st.manufacturer || "Android device";
  } else if (stateName === "fastboot") {
    const fb = st.fastboot || {};
    const mkName = fb.minkernel ? "MinKernel" : "";
    title = (matchedDev && matchedDev.name) || mkName || fb.product || st.model || "Fastboot device";
  } else if (stateName === "mtp") {
    title = st.model || (st.mtp && st.mtp.product) || (matchedDev && matchedDev.name) || "Android device";
  }

  let viewBody = null;
  if (!deviceLoaded) {
    viewBody = (
      <section className="section">
        <div className="wait-box">
          <WaitingIndicator label="Detecting connected devices" />
        </div>
      </section>
    );
  } else if (stateName === "mtp" && !minkernel) {
    viewBody = <AdbEnableWalkthrough deviceState={st} />;
  } else if (stateName === "adb_unauthorized") {
    viewBody = <AdbUnauthorizedPanel deviceState={st} onRefresh={refreshDevice} />;
  } else if (stateName === "adb") {
    viewBody = (
      <AdbDeviceCard
        device={st}
        catalogDevices={catalogDevices}
        catalogLoaded={catalogLoaded}
        catalogError={catalogError}
        onRefreshCatalog={refreshCatalog}
        onRecheck={refreshDevice}
        onFlash={startFlash}
        onFlashMinkernel={startMinkernelFlash}
        flash={flash}
        minkernelFlashed={minkernelFlashed}
      />
    );
  } else if (stateName === "fastboot" || minkernel) {
    viewBody = (
      <FastbootCard
        onUpdate={update => startFlashStage("minkernel-update", "fastboot", update)}
        device={st}
        catalogDevices={catalogDevices}
        catalogLoaded={catalogLoaded}
        catalogError={catalogError}
        onRefreshCatalog={refreshCatalog}
        onRecheck={refreshDevice}
        onFlash={startFlash}
        onFlashMinkernel={startMinkernelFlash}
        flash={flash}
        minkernelFlashed={minkernelFlashed}
      />
    );
  } else if (stateName === "oobe") {
    viewBody = <OobeSetup />;
  } else if (stateName === "prp") {
    viewBody = <PrpDashboard device={st} />;
  } else {
    viewBody = (
      <section className="section">
        <div className="section-head">
          <div>
            <h2 className="section-title">Connect your phone</h2>
            <p className="prose">
              Plug the phone into this computer with a USB data cable. PeacockOS
              recognizes it automatically and guides you through the next step.
            </p>
          </div>
          <div className="section-actions">
            <Btn variant="secondary" onClick={refreshDevice}>Check again</Btn>
          </div>
        </div>
        <ol className="steps">
          <li><span className="step-n">1</span><span>Unlock the phone and connect it with a USB data cable.</span></li>
          <li><span className="step-n">2</span><span>Choose <strong>File transfer</strong> in the USB notification, or turn on <strong>USB debugging</strong> in Developer options.</span></li>
          <li><span className="step-n">3</span><span>Approve the <strong>Allow USB debugging</strong> prompt on the phone, if one appears.</span></li>
        </ol>
        <div className="wait-box">
          <WaitingIndicator label="Waiting for a phone" />
          <p className="prose prose-sm">
            Keep the phone unlocked while it connects. This screen moves on by itself when
            the phone is ready.
          </p>
        </div>
      </section>
    );
  }

  const status = (
    <React.Fragment>
      <span className="sbar-group">PeacockOS {APP_VERSION}</span>
      <span className="sbar-sep" aria-hidden="true" />
      <span className="sbar-group">Peacock GUI</span>
      <span className="sbar-right">
        <span className="live-dot" aria-hidden="true" />
        <span>{stateName === "none" ? "Watching for a phone" : ui.label}</span>
      </span>
    </React.Fragment>
  );

  return (
    <AppShell appClass={appClass} title="Device hub" status={status}>
      <div className="hub">
        <header className="hub-head">
          <div className="hub-head-main">
            <div className="title-row">
              <h1 className="hub-title">{title}</h1>
              <span className={"badge " + (ui.tone || "none")}>{ui.label}</span>
            </div>
          </div>
        </header>
        <div className="hub-content">
          <FlashPanel
            flash={flash}
            onDismiss={dismissFlash}
            onCancel={cancelFlash}
            onRetry={retryFlash}
          />
          <div className="hub-view">
            {viewBody}
          </div>
        </div>
      </div>
    </AppShell>
  );
}
