/* PrpDashboard.jsx: PRP recovery control session.
 *
 * Owns the PRPConnect/PRPDisconnect lifecycle, reconnects with backoff when
 * the session drops, resumes active tasks/logs from the daemon snapshot, and
 * routes daemon prompts to a modal queue. Tabs: Install, Flavors, Terminal,
 * Logs. */
import React from "react";
import { Btn, WaitingIndicator } from "./shared.jsx";
import {
  PRPConnect,
  PRPDisconnect,
  PRPState,
  PRPTaskLogs,
  PRPProxyStatus,
  CatalogFlavors,
  GetLog,
  onJSON,
  onText,
} from "./api.js";
import PrpInstallWizard from "./PrpInstallWizard.jsx";
import FlavorManager from "./FlavorManager.jsx";
import TerminalPane from "./TerminalPane.jsx";
import PromptModal from "./PromptModal.jsx";
import { errText, mergeLogLines } from "./util.js";

function resultToTask(lr) {
  if (!lr || !lr.taskId) return null;
  const finished = lr.state === "done" || lr.state === "error" || lr.state === "cancelled";
  return {
    id: lr.taskId,
    kind: lr.kind || "task",
    state: lr.state || (finished ? "done" : "running"),
    step: 0,
    stepTotal: 0,
    title: "",
    percent: lr.state === "done" ? 100 : 0,
    startedAt: 0,
    summary: lr.summary || "",
    error: lr.error || undefined,
  };
}

function packageMessage(r) {
  if (r.status === "error") return r.error || r.message || "Couldn't download a package.";
  if (r.name) {
    return `${r.status === "uploading" ? "Sending" : "Downloading"} ${r.name}${r.total ? ` (${r.index} of ${r.total})` : ""}`;
  }
  return r.message || "Downloading packages";
}

const TABS = [
  { id: "install", label: "Install PeacockOS" },
  { id: "flavors", label: "Flavors" },
  { id: "terminal", label: "Terminal" },
  { id: "logs", label: "Logs" },
];

export default function PrpDashboard({ device }) {
  const [snapshot, setSnapshot] = React.useState(null);
  const [state, setState] = React.useState(null);
  const [task, setTask] = React.useState(null);
  const [taskLogs, setTaskLogs] = React.useState([]);
  const [resources, setResources] = React.useState([]);
  const [prompts, setPrompts] = React.useState([]);
  const [connected, setConnected] = React.useState(false);
  const [connecting, setConnecting] = React.useState(true);
  const [connectErr, setConnectErr] = React.useState("");
  const [proxy, setProxy] = React.useState({ active: false, proxyUrl: "" });
  const [closedMsg, setClosedMsg] = React.useState("");
  const [tab, setTab] = React.useState("install");
  const [flavorCatalog, setFlavorCatalog] = React.useState(null);
  const [flavorCatalogError, setFlavorCatalogError] = React.useState("");
  const [sessionLog, setSessionLog] = React.useState("");
  const [logVersion, setLogVersion] = React.useState(0);

  const aliveRef = React.useRef(true);
  const connectingRef = React.useRef(false);
  const connectedRef = React.useRef(false);
  const taskIdRef = React.useRef("");
  const attemptRef = React.useRef(0);
  const retryRef = React.useRef(null);
  const connectRef = React.useRef(null);
  const refreshRef = React.useRef(null);
  const infoLogRef = React.useRef(null);
  const tabRefs = React.useRef({});

  const markConnected = React.useCallback((v) => {
    connectedRef.current = v;
    setConnected(v);
  }, []);

  const adoptTask = React.useCallback((t) => {
    if (!t || !t.id) return;
    const isNew = taskIdRef.current !== t.id;
    if (isNew) {
      taskIdRef.current = t.id;
      setTaskLogs([]);
      PRPTaskLogs(t.id, 0).then((res) => {
        if (!aliveRef.current || taskIdRef.current !== t.id) return;
        const lines = res && Array.isArray(res.lines) ? res.lines : [];
        if (lines.length === 0) return;
        setTaskLogs((prev) => mergeLogLines(prev, lines));
      }).catch(() => {});
    }
    setTask((prev) => {
      if (prev && prev.id === t.id) return { ...prev, ...t };
      return t;
    });
  }, []);

  const applyState = React.useCallback((st) => {
    if (!st) return;
    setState(st);
    if (st.device && (st.device.name || st.device.codename || st.device.port || st.device.prpVersion)) {
      setSnapshot((prev) => (prev ? { ...prev, device: { ...prev.device, ...st.device } } : prev));
    }
    if (st.activeTask) {
      adoptTask(st.activeTask);
    } else if (st.lastResult) {
      const lr = resultToTask(st.lastResult);
      if (lr) adoptTask(lr);
    }
  }, [adoptTask]);

  const refreshState = React.useCallback(async () => {
    if (!connectedRef.current) return;
    try {
      const st = await PRPState();
      if (aliveRef.current) applyState(st);
    } catch (_e) { /* connection loss is handled by prp:closed */ }
  }, [applyState]);
  refreshRef.current = refreshState;

  const loadFlavorCatalog = React.useCallback(async () => {
    setFlavorCatalogError("");
    try {
      const list = await CatalogFlavors();
      if (!aliveRef.current) return;
      setFlavorCatalog(Array.isArray(list) ? list : []);
    } catch (e) {
      if (!aliveRef.current) return;
      setFlavorCatalogError(errText(e));
    }
  }, []);

  const scheduleRetry = React.useCallback((baseDelay) => {
    if (!aliveRef.current) return;
    attemptRef.current += 1;
    const delay = Math.min(10000, (baseDelay || 800) * Math.pow(2, Math.min(attemptRef.current - 1, 4)));
    if (retryRef.current) clearTimeout(retryRef.current);
    retryRef.current = setTimeout(() => {
      retryRef.current = null;
      if (connectRef.current) connectRef.current();
    }, delay);
  }, []);

  const connectNow = React.useCallback(async () => {
    if (!aliveRef.current || connectingRef.current || connectedRef.current) return;
    connectingRef.current = true;
    setConnecting(true);
    setConnectErr("");
    try {
      const snap = await PRPConnect();
      if (!aliveRef.current) return;
      attemptRef.current = 0;
      markConnected(true);
      setClosedMsg("");
      if (snap && typeof snap === "object") {
        setSnapshot(snap);
        if (snap.state) applyState(snap.state);
        if (snap.state && snap.state.activeTask) adoptTask(snap.state.activeTask);
        else if (snap.activeTask) adoptTask(snap.activeTask);
        else if (snap.lastResult) {
          const lr = resultToTask(snap.lastResult);
          if (lr) adoptTask(lr);
        } else if (snap.state && snap.state.lastResult) {
          const lr = resultToTask(snap.state.lastResult);
          if (lr) adoptTask(lr);
        }
      }
    } catch (e) {
      if (!aliveRef.current) return;
      markConnected(false);
      setConnectErr(errText(e));
      scheduleRetry(800);
    } finally {
      connectingRef.current = false;
      if (aliveRef.current) setConnecting(false);
    }
  }, [applyState, adoptTask, markConnected, scheduleRetry]);
  connectRef.current = connectNow;

  const tryNow = () => {
    if (connectingRef.current) return;
    if (retryRef.current) { clearTimeout(retryRef.current); retryRef.current = null; }
    attemptRef.current = 0;
    if (connectRef.current) connectRef.current();
  };

  /* Subscribe to PRP events + kick off the first connect. */
  React.useEffect(() => {
    aliveRef.current = true;
    const offs = [];

    offs.push(onJSON("prp:state", (st) => {
      if (aliveRef.current) applyState(st);
    }));

    offs.push(onJSON("prp:task", (env) => {
      if (!aliveRef.current || !env || !env.event) return;
      const ev = env.event;
      const d = env.data || {};
      const tid = d.taskId;

      if (ev === "task.started") {
        const started = {
          id: tid,
          kind: d.kind || "task",
          state: d.state || "preparing",
          step: 0,
          stepTotal: 0,
          title: "",
          percent: 0,
          startedAt: d.ts || 0,
        };
        adoptTask(started);
        return;
      }
      if (ev === "task.step") {
        setTask((prev) => {
          if (!prev || (tid && prev.id !== tid)) return prev;
          const active = { ...prev, step: Number(d.index) || 0, stepTotal: Number(d.total) || prev.stepTotal || 0, title: d.title || prev.title };
          if (active.state === "preparing" || active.state === "queued" || !active.state) active.state = "running";
          return active;
        });
        return;
      }
      if (ev === "task.progress") {
        setTask((prev) => {
          if (!prev || (tid && prev.id !== tid)) return prev;
          return { ...prev, percent: Number(d.percent) || 0 };
        });
        return;
      }
      if (ev === "task.log") {
        if (tid && taskIdRef.current && tid !== taskIdRef.current) return;
        const text = d.text == null ? "" : String(d.text);
        if (!text) return;
        const line = { seq: d.seq, ts: d.ts, level: d.level || "info", text };
        setTaskLogs((prev) => mergeLogLines(prev, [line]));
        return;
      }
      if (ev === "task.done") {
        setTask((prev) => {
          if (!prev || (tid && prev.id !== tid)) return prev;
          return { ...prev, state: "done", summary: d.summary || prev.summary, percent: 100, finishedAt: d.ts || prev.finishedAt };
        });
        if (refreshRef.current) refreshRef.current();
        return;
      }
      if (ev === "task.error") {
        const code = d.code || "error";
        setTask((prev) => {
          if (!prev || (tid && prev.id !== tid)) return prev;
          return {
            ...prev,
            state: code === "cancelled" ? "cancelled" : "error",
            finishedAt: d.ts || prev.finishedAt,
            error: { code, message: d.message || "The task stopped unexpectedly." },
          };
        });
        if (refreshRef.current) refreshRef.current();
      }
    }));

    offs.push(onJSON("prp:prompt", (req) => {
      if (!aliveRef.current || !req) return;
      const promptId = req.promptId || `prompt-${Date.now()}`;
      const prompt = { ...req, promptId };
      setPrompts((q) => (q.some((p) => p.promptId === promptId) ? q : [...q, prompt]));
    }));

    offs.push(onJSON("prp:resource", (ev) => {
      if (!aliveRef.current || !ev || !ev.kind) return;
      const key = ev.kind + "|" + (ev.requestId || "current");
      const entry = { ...ev, _key: key };
      setResources((prev) => {
        const idx = prev.findIndex((r) => r._key === key);
        if (idx >= 0) {
          const next = prev.slice();
          next[idx] = { ...next[idx], ...entry };
          return next;
        }
        const trimmed = prev.filter((r) => !(r.kind === ev.kind && (r.status === "done" || r.status === "error")));
        return [...trimmed, entry];
      });
    }));

    offs.push(onText("prp:closed", (raw) => {
      if (!aliveRef.current) return;
      const msg = typeof raw === "string" ? raw : errText(raw);
      setClosedMsg(msg);
      markConnected(false);
      setPrompts([]);
      scheduleRetry(1200);
    }));

    offs.push(onText("prp:log", (text) => {
      if (!aliveRef.current || !text) return;
      setSessionLog((prev) => (prev + text).slice(-200000));
      setLogVersion((v) => v + 1);
    }));

    GetLog("prp:log").then((hist) => {
      if (!aliveRef.current || !hist) return;
      setSessionLog((prev) => (prev ? hist + prev : hist).slice(-200000));
      setLogVersion((v) => v + 1);
    }).catch(() => {});

    loadFlavorCatalog();
    if (connectRef.current) connectRef.current();

    return () => {
      aliveRef.current = false;
      if (retryRef.current) { clearTimeout(retryRef.current); retryRef.current = null; }
      offs.forEach((off) => { try { if (typeof off === "function") off(); } catch (_e) { /* ignore */ } });
      connectingRef.current = false;
      try { Promise.resolve(PRPDisconnect()).catch(() => {}); } catch (_e) { /* ignore */ }
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  /* Track the desktop-to-phone internet forwarding endpoint. It lives on the
   * backend PRP client and can appear or disappear independently of state. */
  React.useEffect(() => {
    if (!connected) {
      setProxy({ active: false, proxyUrl: "" });
      return undefined;
    }
    let live = true;
    const refresh = async () => {
      try {
        const st = await PRPProxyStatus();
        if (!live) return;
        const next = {
          active: !!(st && st.active),
          proxyUrl: (st && st.proxyUrl) || "",
        };
        setProxy((prev) => (
          prev.active === next.active && prev.proxyUrl === next.proxyUrl ? prev : next
        ));
      } catch (_e) { /* status is best-effort; install still passes proxy server-side */ }
    };
    refresh();
    const id = setInterval(refresh, 2000);
    return () => { live = false; clearInterval(id); };
  }, [connected]);

  /* Drop finished clock/package cards after a short while. */
  const resSig = resources.map((r) => r._key + ":" + r.status).join("|");
  React.useEffect(() => {
    const done = resources.filter((r) => r.status === "done" || r.status === "error");
    if (done.length === 0) return undefined;
    const timers = done.map((r) => setTimeout(() => {
      setResources((prev) => prev.filter((x) => !(x._key === r._key && x.status === r.status)));
    }, 6000));
    return () => timers.forEach(clearTimeout);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [resSig]);

  /* Keep the log panel pinned to the newest line. */
  React.useEffect(() => {
    if (tab === "logs" && infoLogRef.current) {
      infoLogRef.current.scrollTop = infoLogRef.current.scrollHeight;
    }
  }, [tab, logVersion]);

  const info = (state && state.device) || (snapshot && snapshot.device) || {};
  const prpInfo = (device && device.prp) || {};
  const name = info.name || prpInfo.name || (device && (device.model || device.codename)) || "this phone";
  const capabilities = snapshot && snapshot.capabilities;
  const activePrompt = prompts.length > 0 ? prompts[0] : null;
  const waitingPrompts = Math.max(0, prompts.length - 1);
  const forwardingOn = !!(proxy && proxy.active);

  const clearTask = () => {
    if (!task) return;
    const finished = task.state === "done" || task.state === "error" || task.state === "cancelled";
    if (!finished) return;
    taskIdRef.current = "";
    setTask(null);
    setTaskLogs([]);
  };

  const onPromptAnswered = (pid) => {
    setPrompts((q) => q.filter((p) => p.promptId !== pid));
  };

  const installRunning = task && task.kind === "install" &&
    task.state !== "done" && task.state !== "error" && task.state !== "cancelled";
  const packageResources = (resources || []).filter((r) => r.kind === "packages" && r.status !== "done");

  const onTabKeyDown = (e, index) => {
    let nextIndex = -1;
    if (e.key === "ArrowRight") nextIndex = (index + 1) % TABS.length;
    else if (e.key === "ArrowLeft") nextIndex = (index - 1 + TABS.length) % TABS.length;
    else if (e.key === "Home") nextIndex = 0;
    else if (e.key === "End") nextIndex = TABS.length - 1;
    if (nextIndex < 0) return;
    e.preventDefault();
    const next = TABS[nextIndex];
    setTab(next.id);
    const el = tabRefs.current[next.id];
    if (el) el.focus();
  };

  const disconnected = !connected || connecting;
  const reconnectTitle = connecting && !closedMsg && !connectErr
    ? "Connecting to the phone"
    : closedMsg
      ? "Reconnecting to the phone"
      : "Phone isn't reachable over USB";
  const reconnectDetail = connectErr || (closedMsg
    ? "Installs using the phone's own network keep running. Installs using desktop internet forwarding stop when the connection drops; the error shows here after reconnect."
    : "Check that the USB cable is connected and the phone is still in PRP recovery.");

  return (
    <div className="prp">
      <section className="section prp-head">
        <div className="section-head">
          <div>
            <div className="title-row">
              <h2 className="section-title">{name}</h2>
              <span className={"badge " + (connected ? "ok" : "warn")}>
                {connected ? "Recovery connected" : (connecting ? "Connecting" : "Disconnected")}
              </span>
            </div>
            <p className="prose">
              {connected
                ? "PRP recovery is running on this phone. Install PeacockOS, manage flavors, or open a terminal."
                : "PeacockOS recovery is on this phone."}
            </p>
            {connected && (
              <p className="status-line">
                <span className={"badge" + (forwardingOn ? " ok" : "")}>
                  {forwardingOn ? "Desktop internet forwarding on" : "Desktop internet forwarding off"}
                </span>
                <span>
                  {forwardingOn
                    ? "Install downloads use this computer's internet. Phone Wi-Fi is optional."
                    : "Install downloads use the phone's own network. Set up Wi-Fi when asked."}
                </span>
              </p>
            )}
          </div>
        </div>

        {disconnected && (
          <div className={"alert reconnect " + (connectErr ? "is-error" : "is-info")} role="status">
            <WaitingIndicator label={reconnectTitle} />
            <p className="prose prose-sm">{reconnectDetail}</p>
            <div className="actions">
              <Btn variant="secondary" disabled={connecting} onClick={connecting ? undefined : tryNow}>Try now</Btn>
            </div>
          </div>
        )}
      </section>

      <div className="tabs" role="tablist" aria-label="PRP dashboard">
        {TABS.map((t, index) => {
          const on = tab === t.id;
          return (
            <button
              key={t.id}
              ref={(el) => { tabRefs.current[t.id] = el; }}
              id={`prp-tab-${t.id}`}
              type="button"
              role="tab"
              aria-selected={on}
              aria-controls={`prp-panel-${t.id}`}
              tabIndex={on ? 0 : -1}
              className={"tab" + (on ? " on" : "")}
              onClick={() => setTab(t.id)}
              onKeyDown={(e) => onTabKeyDown(e, index)}
            >
              {t.label}
              {t.id === "install" && installRunning && (
                <span className="tab-status">Running</span>
              )}
            </button>
          );
        })}
      </div>

      <div
        className="tab-panel"
        id={`prp-panel-${tab}`}
        role="tabpanel"
        aria-labelledby={`prp-tab-${tab}`}
        tabIndex={0}
      >
        {tab === "install" && (
          <PrpInstallWizard
            state={state}
            task={task}
            taskLogs={taskLogs}
            connected={connected}
            proxy={proxy}
            resources={resources}
            activePrompt={activePrompt}
            flavorCatalog={flavorCatalog}
            flavorCatalogError={flavorCatalogError}
            onLoadFlavorCatalog={loadFlavorCatalog}
            onRefreshState={refreshState}
            onClearTask={clearTask}
          />
        )}
        {tab === "flavors" && (
          <FlavorManager
            state={state}
            task={task}
            connected={connected}
            onRefreshFlavors={refreshState}
            onClearTask={clearTask}
            flavorCatalog={flavorCatalog}
            flavorCatalogError={flavorCatalogError}
            onLoadFlavorCatalog={loadFlavorCatalog}
          />
        )}
        {tab === "terminal" && (
          <TerminalPane
            connected={connected}
            capabilities={capabilities}
            deviceName={name}
          />
        )}
        {tab === "logs" && (
          <section className="section info-panel">
            <div className="section-head">
              <div>
                <h3 className="sub-title">Recovery log</h3>
                <p className="prose">
                  Recent output from the recovery session. Share it when asking for help.
                </p>
              </div>
            </div>
            <div className="log log-tall" ref={infoLogRef} tabIndex={0} aria-label="Recovery session log">
              {sessionLog
                ? sessionLog.split("\n").filter((l) => l.length > 0).map((line, i) => (
                  <div key={i} className="log-line">{line}</div>
                ))
                : <div className="log-line log-dim">No log output yet.</div>}
            </div>
          </section>
        )}
      </div>

      {packageResources.length > 0 && tab !== "install" && (
        <div className="notice-stack" role="status" aria-live="polite">
          {packageResources.map((r) => (
            <div key={r._key} className={"notice " + (r.status === "error" ? "is-error" : "")}>
              <span className="notice-msg">{packageMessage(r)}</span>
              {typeof r.percent === "number" && r.percent > 0 && r.status !== "error" && (
                <span className="notice-pct">{Math.round(r.percent)}%</span>
              )}
            </div>
          ))}
        </div>
      )}

      {activePrompt && (
        <PromptModal prompt={activePrompt} onAnswered={onPromptAnswered} />
      )}
      {waitingPrompts > 0 && activePrompt && (
        <div className="prompt-queue-note">
          {waitingPrompts} more prompt{waitingPrompts === 1 ? "" : "s"} queued
        </div>
      )}
    </div>
  );
}
