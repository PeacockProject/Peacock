/* DeviceHub.jsx: device-centric hub driven by device:state.
 *
 * Detects none / mtp / adb_unauthorized / adb / fastboot / prp from the Go
 * watcher and renders the matching card. The flash progress panel lives at
 * hub level so it survives adb→fastboot→prp transitions. */
import React from "react";
import { AppShell, Btn, WaitingIndicator } from "./shared.jsx";
import {
  GetDeviceState,
  CheckDevice,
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
import StageArt from "./motion/StageArt.jsx";
import { hubStage } from "./motion/stage.js";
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
  prp: { label: "Recovery detected", tone: "none" },
};

export default function DeviceHub({ appClass }) {
  const [deviceState, setDeviceState] = React.useState(null);
  const [deviceLoaded, setDeviceLoaded] = React.useState(false);
  const [catalogDevices, setCatalogDevices] = React.useState([]);
  const [catalogError, setCatalogError] = React.useState("");
  const [catalogLoaded, setCatalogLoaded] = React.useState(false);
  const [catalogBusy, setCatalogBusy] = React.useState(false);
  const [catalogNotice, setCatalogNotice] = React.useState("");
  const [recovery, setRecovery] = React.useState(null);
  const [setup, setSetup] = React.useState(null);
  const [booting, setBooting] = React.useState(false);
  const [checking, setChecking] = React.useState(false);
  const [checkResult, setCheckResult] = React.useState("");
  const [flash, setFlash] = React.useState(EMPTY_FLASH);
  const [minkernelFlashedPorts, setMinkernelFlashedPorts] = React.useState({});

  const aliveRef = React.useRef(true);
  const catalogDevicesRef = React.useRef([]);
  const lastFlashRef = React.useRef(null);

  React.useEffect(() => { catalogDevicesRef.current = catalogDevices; }, [catalogDevices]);

  const loadCatalog = React.useCallback(async () => {
    try {
      const list = await CatalogDevices();
      if (!aliveRef.current) return false;
      setCatalogDevices(Array.isArray(list) ? list : []);
      setCatalogError("");
      setCatalogLoaded(true);
      return true;
    } catch (e) {
      if (!aliveRef.current) return false;
      setCatalogError(errText(e));
      setCatalogLoaded(true);
      return false;
    }
  }, []);

  const refreshDevice = React.useCallback(async () => {
    if (checking) return;
    setChecking(true);
    setCheckResult("");
    try {
      const st = await CheckDevice();
      if (!st) throw new Error("The device watcher did not respond.");
      setDeviceState(normalizeDevice(st));
      const when = new Date().toLocaleTimeString();
      setCheckResult(st.error || (st.state === "none"
        ? "No phone detected at " + when + ". Try another USB data cable or port."
        : "USB checked at " + when + "."));
    } catch (e) {
      setCheckResult("USB check failed. " + errText(e));
    } finally {
      setChecking(false);
    }
  }, [checking]);

  const refreshCatalog = React.useCallback(async () => {
    if (catalogBusy) return;
    setCatalogBusy(true);
    setCatalogNotice("");
    let status = null;
    let refreshError = null;
    let notice = "";
    try {
      try {
        status = await RefreshCatalog();
      } catch (e) {
        refreshError = e;
      }
      const loaded = await loadCatalog();
      if (loaded) {
        if (refreshError || (status && status.error)) {
          notice = "The mirror couldn’t be reached. Peacock is using the verified cached device list.";
        } else {
          notice = "Device list refreshed at " + new Date().toLocaleTimeString() + ".";
        }
      }
    } finally {
      if (aliveRef.current) {
        setCatalogBusy(false);
        if (notice) setCatalogNotice(notice);
      }
    }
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
    const dev = deviceState || {};
    const catDev = findCatalogDevice(dev, catalogDevices);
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
    lastFlashRef.current = { port };
    setFlash({
      ...EMPTY_FLASH,
      active: true,
      stage: stageKind,
      phase: "download",
      percent: 1,
      message: stageKind === "minkernel-update" ? "Preparing MinKernel update" : stageKind === "minkernel" ? "Starting MinKernel flash" : "Starting PRP recovery flash",
      port,
      method: chosenMethod,
      target: dev.model || catDev?.name || port,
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
    setFlash(prev => ({ ...prev, cancelling: true, cancelError: "" }));
    try {
      if (!await CancelTask(id)) throw new Error("The task is no longer cancellable.");
    } catch (e) {
      setFlash(prev => prev.taskId === id ? { ...prev, cancelling: false, cancelError: errText(e) } : prev);
    }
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
      setCheckResult("");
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
      .catch(e => setCheckResult("Couldn’t read USB status. " + errText(e)))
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
  React.useEffect(() => {
    if (flash.done && (stateName === "prp" || stateName === "oobe")) setFlash(EMPTY_FLASH);
  }, [stateName, flash.done]);
  const minkernel = isMinkernelState(st);
  const ui = minkernel ? { label: "MinKernel", tone: "ok" } : STATE_UI[stateName] || STATE_UI.none;
  const matchedDev = findCatalogDevice(st, catalogDevices);
  const matchedPort = String(st.matchedPort || (matchedDev && matchedDev.port) || "").trim().toLowerCase();
  const minkernelFlashed = !!(matchedPort && minkernelFlashedPorts[matchedPort]);
  // Recovery enriches catalog metadata after connecting. Keep that session mounted.
  const deviceKey = stateName === "prp" ? "prp:" + (st.prp?.address || st.serial)
    : JSON.stringify([stateName, st.serial, st.fastboot?.serial, st.mtp?.serial,
      matchedPort, st.model, matchedDev?.flashMethod, st.unlock, st.fastboot?.product]);
  const showDevice = !flash.active && !flash.error &&
    (!flash.done || flash.stage === "minkernel-update" || ["oobe", "prp"].includes(stateName));
  React.useLayoutEffect(() => { window.scrollTo(0, 0); }, [stateName, showDevice]);

  const singleTask = !showDevice || stateName === "none" || stateName === "oobe" ||
    (["adb", "fastboot"].includes(stateName) && !minkernel && st.unlock !== "locked" &&
      matchedDev && matchedDev.flashMethod !== "qemu" && !flash.done);
  let title = deviceLoaded ? "Connect your phone" : "Checking USB devices";
  if (minkernel) {
    title = matchedDev?.name || "MinKernel";
  } else if (stateName === "oobe") {
    title = "PeacockOS setup";
  } else if (stateName === "prp") {
    title = recovery?.name || st.prp?.name || matchedDev?.name || st.model || st.codename || "PRP recovery";
  } else if (stateName === "adb" || stateName === "adb_unauthorized") {
    title = st.model || (matchedDev && matchedDev.name) || st.manufacturer || "Android device";
  } else if (stateName === "fastboot") {
    const fb = st.fastboot || {};
    const mkName = fb.minkernel ? "MinKernel" : "";
    title = (matchedDev && matchedDev.name) || mkName || fb.product || st.model || "Fastboot device";
  } else if (stateName === "mtp") {
    title = st.model || (st.mtp && st.mtp.product) || (matchedDev && matchedDev.name) || "Android device";
  }

  if (stateName === "none" && !showDevice) title = flash.target || "No phone connected";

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
    viewBody = <AdbUnauthorizedPanel checking={checking} onRefresh={refreshDevice} />;
  } else if (stateName === "adb") {
    viewBody = (
      <AdbDeviceCard
        device={st}
        catalogDevices={catalogDevices}
        catalogLoaded={catalogLoaded}
        catalogError={catalogError}
        catalogBusy={catalogBusy}
        catalogNotice={catalogNotice}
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
        onBooting={setBooting}
        onUpdate={update => startFlashStage("minkernel-update", "fastboot", update)}
        device={st}
        catalogDevices={catalogDevices}
        catalogLoaded={catalogLoaded}
        catalogError={catalogError}
        catalogBusy={catalogBusy}
        catalogNotice={catalogNotice}
        onRefreshCatalog={refreshCatalog}
        onRecheck={refreshDevice}
        onFlash={startFlash}
        onFlashMinkernel={startMinkernelFlash}
        flash={flash}
        minkernelFlashed={minkernelFlashed}
      />
    );
  } else if (stateName === "oobe") {
    viewBody = <OobeSetup onStage={setSetup} />;
  } else if (stateName === "prp") {
    viewBody = <PrpDashboard device={st} onRecoveryChange={setRecovery} />;
  } else {
    viewBody = (
      <section className="section connect-phone">
        <p className="prose">Peacock will continue automatically when it detects your phone.</p>
        <ol className="steps">
          <li><span className="step-n">1</span><span>Unlock your phone and connect it with a <strong>USB data cable</strong>.</span></li>
          <li><span className="step-n">2</span><span>Choose <strong>File transfer</strong> in the USB notification, or turn on <strong>USB debugging</strong> in Developer options.</span></li>
          <li><span className="step-n">3</span><span>If prompted, tap <strong>Allow USB debugging</strong> on your phone.</span></li>
        </ol>
        <div className="actions">
          <Btn variant="secondary" disabled={checking} onClick={refreshDevice}>Check again</Btn>
        </div>
      </section>
    );
  }

  const status = (
    <React.Fragment>
      <span className="sbar-group">PeacockOS {APP_VERSION}</span>
      {stateName === "none" && showDevice && <span className="sbar-right">No phone connected</span>}
    </React.Fragment>
  );

  return (
    <AppShell appClass={appClass + " device-hub"} title="Device hub" status={status}>
      <div className={singleTask ? "hub hub-task" : "hub"} data-mode={stateName}>
        <header className="hub-head">
          <h1 className="hub-title">{title}</h1>
          {flash.active && <span className="connection" role="status">
            {flash.stage === "prp" ? "PRP recovery" : "MinKernel"}
          </span>}
          {showDevice && stateName !== "none" && stateName !== "prp" && <span className={"connection " + ui.tone}>{ui.label}</span>}
          {stateName === "prp" && recovery?.connected && (
            <span role="status" className="connection ok">Recovery connected</span>
          )}
        </header>
        <StageArt stage={hubStage(stateName, minkernel, flash, recovery?.stage, setup, booting)} />
        <div className="hub-content">
          <FlashPanel
            flash={flash}
            onDismiss={dismissFlash}
            onCancel={cancelFlash}
          />
          <div className="hub-view" key={deviceKey}>
            {showDevice && viewBody}
          </div>
          <div role="status" className="check-result">{checking ? "Checking USB devices…" : checkResult}</div>
        </div>
      </div>
    </AppShell>
  );
}
