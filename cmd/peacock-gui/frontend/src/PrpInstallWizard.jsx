/* PrpInstallWizard.jsx: PeacockOS install wizard for PRP.
 *
 * Mirrors PRP's own flow: Network (optional Wi-Fi) → flavor from the signed
 * genmirror blueprint index + target disk → confirm → progress → done.
 * Account, desktop, login manager and timezone are first-boot OOBE from the
 * flavor blueprint, so the installer never asks for them. */
import React from "react";
import { Btn, ErrorDetails, WaitingIndicator } from "./shared.jsx";
import { ConfirmModal } from "./Dialogs.jsx";
import {
  PRPListTargets,
  PRPStartInstall,
  PRPCancelInstall,
  PRPNetworkScan,
  PRPNetworkConnect,
  PRPReboot,
} from "./api.js";
import { errText, fmtLogTime } from "./util.js";
import { forwardingActive, installNetworkState } from "./installFlow.js";

const STEPS = ["Network", "Flavor and disk", "Confirm", "Install", "Done"];

function isFinished(task) {
  return !!task && (task.state === "done" || task.state === "error" || task.state === "cancelled");
}

function isActiveTask(task) {
  return !!task && !isFinished(task);
}

function SignalBars({ signal }) {
  const s = Number(signal) || 0;
  const pct = Math.max(4, Math.min(100, s));
  return (
    <span className="signal" role="img" aria-label={`Signal ${s} percent`}>
      <span className="signal-fill" style={{ width: pct + "%" }} />
    </span>
  );
}

function LogView({ id, lines, running }) {
  const ref = React.useRef(null);
  React.useEffect(() => {
    if (ref.current) ref.current.scrollTop = ref.current.scrollHeight;
  }, [lines.length]);
  return (
    <div className="log" id={id} ref={ref} tabIndex={0} aria-label="Install log">
      {(lines || []).map((l, i) => (
        <div key={(l.seq != null ? l.seq : i)} className={"log-line lv-" + (l.level || "info")}>
          <span className="log-time">{fmtLogTime(l.ts)}</span>
          <span className="log-text">{l.text}</span>
        </div>
      ))}
      {(!lines || lines.length === 0) && (
        <div className="log-line log-dim">Waiting for log output.</div>
      )}
      {running && <div className="log-line log-dim">Still running.</div>}
    </div>
  );
}

function packageMessage(r) {
  if (r.status === "error") return r.error || r.message || "Couldn't download a package.";
  if (r.name) {
    return `${r.status === "uploading" ? "Sending" : "Downloading"} ${r.name}${r.total ? ` (${r.index} of ${r.total})` : ""}`;
  }
  return r.message || "Downloading system packages";
}

function ResourceStrip({ resources }) {
  const list = (resources || []).filter((r) => r && r.kind === "packages" && r.status !== "done");
  if (list.length === 0) return null;
  return (
    <div className="notice-stack" role="status" aria-live="polite">
      {list.map((r, i) => (
        <div key={(r.requestId || "pkg") + "-" + i} className={"notice " + (r.status === "error" ? "is-error" : "")}>
          <span className="notice-msg">{packageMessage(r)}</span>
          {typeof r.percent === "number" && r.percent > 0 && r.status !== "error" && (
            <span className="notice-pct">{Math.round(r.percent)}%</span>
          )}
        </div>
      ))}
    </div>
  );
}

export default function PrpInstallWizard({
  state,
  task,
  taskLogs,
  connected,
  proxy,
  resources,
  activePrompt,
  flavorCatalog,
  flavorCatalogError,
  onLoadFlavorCatalog,
  onRefreshState,
  onClearTask,
}) {
  const [step, setStep] = React.useState(0);
  const [flavor, setFlavor] = React.useState("");
  const [disk, setDisk] = React.useState("");
  const [targets, setTargets] = React.useState([]);
  const [targetsErr, setTargetsErr] = React.useState("");
  const [targetsLoading, setTargetsLoading] = React.useState(false);
  const [targetsNonce, setTargetsNonce] = React.useState(0);
  const [retryingFlavors, setRetryingFlavors] = React.useState(false);
  const [scan, setScan] = React.useState([]);
  const [scanning, setScanning] = React.useState(false);
  const [scanErr, setScanErr] = React.useState("");
  const [ssid, setSsid] = React.useState("");
  const [psk, setPsk] = React.useState("");
  const [netBusy, setNetBusy] = React.useState(false);
  const [netErr, setNetErr] = React.useState("");
  const [netMsg, setNetMsg] = React.useState("");
  const [starting, setStarting] = React.useState(false);
  const [startErr, setStartErr] = React.useState("");
  const [cancelling, setCancelling] = React.useState(false);
  const [cancelErr, setCancelErr] = React.useState("");
  const [showLog, setShowLog] = React.useState(false);
  const [rebootOpen, setRebootOpen] = React.useState(false);
  const [rebootBusy, setRebootBusy] = React.useState(false);
  const [rebootErr, setRebootErr] = React.useState("");
  const [rebootDone, setRebootDone] = React.useState(false);
  const autoSkippedNetworkRef = React.useRef(false);

  const uid = React.useId();
  const installTask = task && task.kind === "install" ? task : null;
  const taskActive = isActiveTask(installTask);
  const taskId = installTask && installTask.id;
  const taskState = installTask && installTask.state;

  /* Adopt an active or finished install task when it appears or changes. */
  React.useEffect(() => {
    if (!taskId) return;
    if (taskState === "done" || taskState === "error" || taskState === "cancelled") {
      setStep(4);
      setStarting(false);
      setCancelling(false);
    } else {
      setStep(3);
      setStarting(false);
    }
  }, [taskId, taskState]);

  const forwarding = forwardingActive(proxy);

  /* When desktop internet forwarding is active, skip the network step on
   * first arrival. Going back later still shows the forwarding status. */
  React.useEffect(() => {
    if (step > 0) {
      autoSkippedNetworkRef.current = true;
      return;
    }
    if (!forwarding || autoSkippedNetworkRef.current) return;
    autoSkippedNetworkRef.current = true;
    setStep(1);
  }, [forwarding, step]);

  /* Refresh targets each time the flavor and disk step is shown. */
  React.useEffect(() => {
    if (step !== 1 || !connected) return undefined;
    let alive = true;
    setTargetsLoading(true);
    setTargetsErr("");
    PRPListTargets()
      .then((list) => {
        if (!alive) return;
        const arr = Array.isArray(list) ? list : [];
        setTargets(arr);
        setDisk((prev) => (arr.some((t) => t.id === prev) ? prev : (arr[0] ? arr[0].id : "")));
      })
      .catch((e) => {
        if (!alive) return;
        setTargetsErr(errText(e));
        setTargets([]);
      })
      .finally(() => { if (alive) setTargetsLoading(false); });
    return () => { alive = false; };
  }, [step, connected, targetsNonce]);

  /* Pick a default flavor once the signed catalog arrives. */
  React.useEffect(() => {
    const list = Array.isArray(flavorCatalog) ? flavorCatalog : [];
    if (list.length === 0) return;
    setFlavor((prev) => {
      if (prev && list.some((f) => f.id === prev)) return prev;
      const preferred = (state && state.flavors && (state.flavors.default || state.flavors.current)) || "";
      if (preferred && list.some((f) => f.id === preferred)) return preferred;
      return list[0].id;
    });
  }, [flavorCatalog, state]);

  const catalogList = Array.isArray(flavorCatalog) ? flavorCatalog : [];
  const targetList = targets.length > 0
    ? targets
    : ((state && Array.isArray(state.targets) && state.targets) || []);
  const targetLabel = (() => {
    const t = targetList.find((x) => x.id === disk);
    return t ? (t.label || t.id) : disk;
  })();
  const flavorName = (() => {
    const c = catalogList.find((f) => f.id === flavor);
    return c ? (c.name || c.id) : flavor;
  })();
  const net = (state && state.network) || { connected: false };
  const netConnected = !!net.connected;
  const netState = installNetworkState(net, forwarding);
  const deviceName = (state && state.device && state.device.name) || "This phone";

  async function retryFlavors() {
    if (!onLoadFlavorCatalog || retryingFlavors) return;
    setRetryingFlavors(true);
    try {
      await onLoadFlavorCatalog();
    } finally {
      setRetryingFlavors(false);
    }
  }

  async function runScan() {
    if (scanning) return;
    setScanning(true);
    setScanErr("");
    try {
      const res = await PRPNetworkScan("");
      const nets = (res && Array.isArray(res.networks)) ? res.networks.slice() : [];
      nets.sort((a, b) => (Number(b.signal) || 0) - (Number(a.signal) || 0));
      setScan(nets);
      if (nets.length === 0) setScanErr("No wireless networks were found. You can type a network name instead.");
    } catch (e) {
      setScanErr(errText(e));
    } finally {
      setScanning(false);
    }
  }

  async function connectWifi() {
    if (!ssid.trim() || netBusy) return;
    setNetBusy(true);
    setNetErr("");
    setNetMsg("");
    try {
      await PRPNetworkConnect(ssid.trim(), psk, "");
      setNetMsg(`Connected to ${ssid.trim()}.`);
      setPsk("");
      if (onRefreshState) await onRefreshState();
    } catch (e) {
      setNetErr(errText(e));
    } finally {
      setNetBusy(false);
    }
  }

  async function startInstall() {
    if (starting || !flavor || !disk || !connected) return;
    setStarting(true);
    setStartErr("");
    setCancelErr("");
    setShowLog(false);
    try {
      const flavors = catalogList.map((f) => f && f.id).filter(Boolean);
      await PRPStartInstall({ flavor, disk, flavors });
      setStep(3);
      if (onRefreshState) onRefreshState();
    } catch (e) {
      setStartErr(errText(e));
    } finally {
      setStarting(false);
    }
  }

  async function cancelInstall() {
    if (!installTask || cancelling) return;
    setCancelling(true);
    setCancelErr("");
    try {
      await PRPCancelInstall(installTask.id);
      if (onRefreshState) onRefreshState();
    } catch (e) {
      setCancelErr(errText(e));
    } finally {
      setCancelling(false);
    }
  }

  function resetWizard() {
    if (onClearTask) onClearTask();
    autoSkippedNetworkRef.current = false;
    setStep(0);
    setFlavor("");
    setDisk("");
    setTargets([]);
    setTargetsErr("");
    setStartErr("");
    setCancelErr("");
    setNetMsg("");
    setNetErr("");
    setScan([]);
    setScanErr("");
    setShowLog(false);
    setRebootOpen(false);
    setRebootErr("");
    setRebootDone(false);
    if (onRefreshState) onRefreshState();
    if (onLoadFlavorCatalog) onLoadFlavorCatalog();
  }

  function retryInstall() {
    if (onClearTask) onClearTask();
    setStartErr("");
    setStep(2);
  }

  async function doReboot() {
    setRebootBusy(true);
    setRebootErr("");
    try {
      await PRPReboot("system");
      setRebootOpen(false);
      setRebootDone(true);
    } catch (e) {
      setRebootErr(errText(e));
    } finally {
      setRebootBusy(false);
    }
  }

  /* ---- stepper ---- */
  const lockedSteps = taskActive || step >= 3;
  const stepper = (
    <ol className="wizard-steps" aria-label="Install steps">
      {STEPS.map((label, i) => {
        const current = i === step;
        const done = i < step;
        const canJump = !lockedSteps && i < step && i <= 2;
        const cls = "wizard-step" + (current ? " is-current" : "") + (done ? " is-done" : "");
        return (
          <li key={label} className="wizard-step-item">
            {canJump ? (
              <button type="button" className={cls} onClick={() => setStep(i)}>
                <span className="wizard-step-n">{i + 1}</span>
                <span className="wizard-step-l">{label}</span>
              </button>
            ) : (
              <span className={cls} aria-current={current ? "step" : undefined}>
                <span className="wizard-step-n">{i + 1}</span>
                <span className="wizard-step-l">{label}</span>
              </span>
            )}
          </li>
        );
      })}
    </ol>
  );

  let body = null;
  let footer = null;

  /* ---- Step 0: Network ---- */
  if (step === 0) {
    body = (
      <div className="wizard-body">
        <div className="wizard-head">
          <h3 className="sub-title">
            {netState.kind === "forwarding" ? "Internet is ready" : "Get your phone online"}
          </h3>
          <p className="prose">
            {netState.kind === "forwarding"
              ? "PeacockOS downloads its packages while it installs. This computer is forwarding its internet connection to the phone, so Wi-Fi is optional."
              : "PeacockOS downloads its packages while it installs. Connect to Wi-Fi here, or continue if the phone is already online another way."}
          </p>
        </div>

        <p className="status-line">
          <span className={"badge" + (netState.kind === "offline" ? "" : " ok")}>
            {netState.badge}
          </span>
          <span>{netState.detail}</span>
        </p>
        {netState.canUseWifi && (
          <React.Fragment>
            {netState.kind === "forwarding" && (
              <p className="prose prose-sm">You can also connect the phone to Wi-Fi instead.</p>
            )}
            <div className="actions">
              <Btn variant="secondary" disabled={scanning || !connected}
                onClick={scanning ? undefined : runScan}>
                {scanning ? "Scanning" : "Scan for networks"}
              </Btn>
            </div>
            {scanErr && <p className="inline-error" role="alert">{scanErr}</p>}
            {scan.length > 0 && (
              <div className="net-list" role="radiogroup" aria-label="Available networks">
                {scan.map((n) => (
                  <label key={n.ssid} className={"net-option" + (ssid === n.ssid ? " on" : "")}>
                    <input
                      type="radio"
                      name={`${uid}-network`}
                      value={n.ssid}
                      checked={ssid === n.ssid}
                      onChange={() => setSsid(n.ssid)}
                    />
                    <span className="net-ssid">{n.ssid}</span>
                    <span className="net-sec">{n.security || "Open"}</span>
                    <SignalBars signal={n.signal} />
                  </label>
                ))}
              </div>
            )}
            <div className="inline-form">
              <div className="field-grow">
                <label className="field-label" htmlFor={`${uid}-ssid`}>Network name</label>
                <input
                  id={`${uid}-ssid`}
                  className="inp"
                  value={ssid}
                  placeholder="Choose a network or type its name"
                  onChange={(e) => setSsid(e.target.value)}
                />
              </div>
              <div className="field-grow">
                <label className="field-label" htmlFor={`${uid}-psk`}>Password</label>
                <input
                  id={`${uid}-psk`}
                  className="inp"
                  type="password"
                  value={psk}
                  placeholder="Leave empty if open"
                  autoComplete="off"
                  onChange={(e) => setPsk(e.target.value)}
                />
              </div>
              <Btn variant="primary" disabled={!ssid.trim() || netBusy || !connected}
                onClick={netBusy ? undefined : connectWifi}>
                {netBusy ? "Connecting" : "Connect"}
              </Btn>
            </div>
            {netMsg && <p className="inline-ok" role="status">{netMsg}</p>}
            {netErr && <p className="inline-error" role="alert">{netErr}</p>}
          </React.Fragment>
        )}
      </div>
    );
    footer = (
      <div className="wizard-foot">
        <div className="spacer" />
        <Btn variant="primary" disabled={!connected} onClick={() => setStep(1)}>Continue</Btn>
      </div>
    );
  } else if (step === 1) {
    body = (
      <div className="wizard-body">
        <div className="wizard-head">
          <h3 className="sub-title">Choose a flavor and disk</h3>
          <p className="prose">
            Pick the PeacockOS flavor to install and the disk to write it to.
          </p>
        </div>
        {forwarding && !netConnected && (
          <p className="status-line">
            <span className="badge ok">Desktop internet</span>
            <span>Install downloads use this computer&apos;s internet connection.</span>
          </p>
        )}

        {flavorCatalogError ? (
          <div className="alert is-error" role="alert">
            <p className="alert-title">Couldn&apos;t load the flavor list.</p>
            <p className="prose prose-sm">Check the internet connection and try again.</p>
            <ErrorDetails text={flavorCatalogError} />
            {onLoadFlavorCatalog && (
              <div className="alert-acts">
                <Btn variant="secondary" disabled={retryingFlavors}
                  onClick={retryingFlavors ? undefined : retryFlavors}>
                  {retryingFlavors ? "Trying again" : "Try again"}
                </Btn>
              </div>
            )}
          </div>
        ) : flavorCatalog === null ? (
          <WaitingIndicator label="Loading flavors" />
        ) : catalogList.length === 0 ? (
          <div className="alert is-info" role="status">
            <p className="alert-title">No flavors are available right now.</p>
            <p className="prose prose-sm">The signed catalog didn&apos;t list any flavors.</p>
            {onLoadFlavorCatalog && (
              <div className="alert-acts">
                <Btn variant="secondary" disabled={retryingFlavors}
                  onClick={retryingFlavors ? undefined : retryFlavors}>
                  {retryingFlavors ? "Trying again" : "Try again"}
                </Btn>
              </div>
            )}
          </div>
        ) : (
          <div className="choice-list" role="radiogroup" aria-label="Flavor">
            {catalogList.map((f) => {
              const on = flavor === f.id;
              return (
                <label key={f.id} className={"choice" + (on ? " on" : "")}>
                  <input
                    type="radio"
                    name={`${uid}-flavor`}
                    value={f.id}
                    checked={on}
                    onChange={() => setFlavor(f.id)}
                  />
                  <span className="choice-main">
                    <span className="choice-title">{f.name || f.id}</span>
                    {f.description && <span className="choice-desc">{f.description}</span>}
                  </span>
                </label>
              );
            })}
          </div>
        )}

        <div className="field">
          <label className="field-label" htmlFor={`${uid}-disk`}>Install to</label>
          {targetsLoading && targetList.length === 0 ? (
            <WaitingIndicator label="Listing disks" />
          ) : targetsErr ? (
            <React.Fragment>
              <p className="inline-error" role="alert">Couldn&apos;t read the disks on this phone.</p>
              <ErrorDetails text={targetsErr} />
              <div className="actions">
                <Btn variant="secondary" onClick={() => setTargetsNonce((n) => n + 1)}>Try again</Btn>
              </div>
            </React.Fragment>
          ) : targetList.length === 0 ? (
            <p className="prose prose-sm">No installable disks were found on this phone.</p>
          ) : (
            <React.Fragment>
              <select id={`${uid}-disk`} className="inp" value={disk}
                onChange={(e) => setDisk(e.target.value)}>
                {targetList.map((t) => (
                  <option key={t.id} value={t.id}>{t.label || t.id}</option>
                ))}
              </select>
              <p className="prose prose-sm">
                Everything on <strong>{targetLabel || "this disk"}</strong> will be erased.
              </p>
            </React.Fragment>
          )}
        </div>
      </div>
    );
    footer = (
      <div className="wizard-foot">
        <Btn variant="secondary" onClick={() => setStep(0)}>Back</Btn>
        <div className="spacer" />
        <Btn variant="primary"
          disabled={!flavor || !disk || targetsLoading || !!targetsErr || !connected}
          onClick={() => setStep(2)}>Review</Btn>
      </div>
    );
  } else if (step === 2) {
    body = (
      <div className="wizard-body">
        <div className="wizard-head">
          <h3 className="sub-title">Ready to install PeacockOS?</h3>
          <p className="prose">
            Check the choices below. Installing erases everything on{" "}
            <strong>{targetLabel || disk}</strong> and cannot be undone.
          </p>
        </div>
        <dl className="facts facts-grid">
          <div className="fact"><dt>Device</dt><dd>{deviceName}</dd></div>
          <div className="fact"><dt>Flavor</dt><dd>{flavorName}</dd></div>
          <div className="fact"><dt>Install to</dt><dd>{targetLabel || disk}</dd></div>
          <div className="fact">
            <dt>Network</dt>
            <dd>{netState.facts}</dd>
          </div>
          <div className="fact"><dt>First boot</dt><dd>Account, desktop and timezone</dd></div>
        </dl>
        {startErr && (
          <div className="alert is-error" role="alert">
            <p className="alert-title">Couldn&apos;t start the install.</p>
            <p className="prose prose-sm">Nothing has been written to the phone.</p>
            <ErrorDetails text={startErr} />
          </div>
        )}
      </div>
    );
    footer = (
      <div className="wizard-foot">
        <Btn variant="secondary" disabled={starting} onClick={() => setStep(1)}>Back</Btn>
        <div className="spacer" />
        <Btn variant="primary" disabled={starting || !connected || !flavor || !disk}
          onClick={startInstall}>
          {starting ? "Starting" : "Install PeacockOS"}
        </Btn>
      </div>
    );
  } else if (step === 3) {
    const percent = Math.max(0, Math.min(100, Math.round((installTask && installTask.percent) || 0)));
    const title = (installTask && installTask.title) || "";
    const curStep = (installTask && installTask.step) || 0;
    const canCancel = taskActive && curStep < 3;
    body = (
      <div className="wizard-body">
        <div className="wizard-head">
          <div className="title-row">
            <h3 className="sub-title">Installing PeacockOS</h3>
            <span className="badge warn">In progress</span>
          </div>
          <p className="prose">
            Installing <strong>{flavorName}</strong> to <strong>{targetLabel || disk}</strong>.
            Keep the phone connected and powered on.
          </p>
        </div>

        {!installTask && (
          <WaitingIndicator label="Starting the install" />
        )}

        {installTask && (
          <React.Fragment>
            <div className="progress-head">
              <p className="percent" aria-hidden="true">{percent}<span>%</span></p>
              <div className="progress" role="progressbar" aria-valuemin={0} aria-valuemax={100}
                aria-valuenow={percent} aria-label="Install progress">
                <span style={{ width: percent + "%" }} />
              </div>
            </div>
            {title && <p className="prose prose-sm">{title}</p>}
          </React.Fragment>
        )}

        {activePrompt && (
          <p className="hint-line">The installer is waiting for your answer in the dialog.</p>
        )}
        <ResourceStrip resources={resources} />

        <div className="progress-actions">
          {taskActive && canCancel && (
            <Btn variant="secondary" disabled={cancelling || !connected}
              onClick={cancelling ? undefined : cancelInstall}>
              {cancelling ? "Cancelling" : "Cancel install"}
            </Btn>
          )}
          {taskActive && !canCancel && (
            <p className="hint-line">The install is now writing to the phone and can&apos;t be cancelled.</p>
          )}
        </div>
        {cancelErr && <p className="inline-error" role="alert">{cancelErr}</p>}

        <div className="log-actions">
          <button type="button" className="text-action"
            aria-expanded={showLog} aria-controls={`${uid}-install-log`}
            onClick={() => setShowLog((v) => !v)}>
            {showLog ? "Hide install log" : "Show install log"}
          </button>
        </div>
        {showLog && <LogView id={`${uid}-install-log`} lines={taskLogs} running={taskActive} />}
      </div>
    );
    footer = null;
  } else if (step === 4) {
    const st = installTask && installTask.state;
    const err = installTask && installTask.error;
    const ok = st === "done";
    const cancelled = st === "cancelled" || (err && err.code === "cancelled");
    const desktopLost = !!err && err.code === "desktop_disconnected";
    const logLines = taskLogs || [];
    body = (
      <div className="wizard-body">
        {ok ? (
          <React.Fragment>
            <div className="wizard-head">
              <div className="title-row">
                <h3 className="sub-title">PeacockOS is installed</h3>
                <span className="badge ok">Done</span>
              </div>
              <p className="prose">
                <strong>{flavorName}</strong> is installed on this phone. Restart the phone to
                begin first-boot setup, where you&apos;ll choose your account, desktop and timezone.
              </p>
            </div>
            {rebootDone && (
              <p className="inline-ok" role="status">Restart requested. The phone will restart shortly.</p>
            )}
            {rebootErr && <p className="inline-error" role="alert">{rebootErr}</p>}
            <div className="actions">
              <Btn variant="primary" disabled={!connected || rebootDone}
                onClick={() => { setRebootErr(""); setRebootOpen(true); }}>
                Restart phone
              </Btn>
              <Btn variant="secondary" onClick={resetWizard}>Install another flavor</Btn>
            </div>
          </React.Fragment>
        ) : (
          <React.Fragment>
            <div className="alert is-error" role="alert">
              <p className="alert-title">
                {cancelled
                  ? "Installation cancelled"
                  : desktopLost
                    ? "Desktop connection lost"
                    : "Installation didn't finish"}
              </p>
              <p className="prose prose-sm">
                {cancelled
                  ? "The install was stopped before it finished."
                  : desktopLost
                    ? "The install stopped because the desktop connection to the phone was lost, so internet forwarding stopped. Try again when the connection is back."
                    : "The installer stopped before completing. You can try again."}
              </p>
              {err && err.message && <ErrorDetails text={err.message} />}
              <div className="alert-acts">
                <Btn variant="primary" onClick={retryInstall}>Try again</Btn>
                <Btn variant="secondary" onClick={resetWizard}>Start over</Btn>
              </div>
            </div>
            {logLines.length > 0 && (
              <React.Fragment>
                <div className="log-actions">
                  <button type="button" className="text-action"
                    aria-expanded={showLog} aria-controls={`${uid}-install-log`}
                    onClick={() => setShowLog((v) => !v)}>
                    {showLog ? "Hide install log" : "Show install log"}
                  </button>
                </div>
                {showLog && <LogView id={`${uid}-install-log`} lines={logLines} running={false} />}
              </React.Fragment>
            )}
          </React.Fragment>
        )}
      </div>
    );
    footer = null;
  }

  return (
    <div className="wizard">
      {stepper}
      {body}
      {footer}
      <ConfirmModal
        open={rebootOpen}
        tag="Restart"
        title="Restart into PeacockOS?"
        confirmLabel="Restart now"
        warn={false}
        busy={rebootBusy}
        onConfirm={doReboot}
        onCancel={() => setRebootOpen(false)}
      >
        <p>
          The phone will restart and open PeacockOS setup on the phone screen.
        </p>
      </ConfirmModal>
    </div>
  );
}
