/* Run.jsx: shared live-progress screen + done screens.
 *
 * Phase 4 (in-process pipeline call): when the Wails runtime is
 * present, the Run screen subscribes to real backend events:
 *
 *   "build:log"   -> append a log chunk to the scroll buffer
 *   "build:phase" -> update the phase label / progress bar
 *   "build:done"  -> image path payload, terminal-success state
 *   "build:error" -> error string payload, terminal-failure state
 *
 *   (the installer side uses the same shapes with an "install:" prefix.
 *    peacock-installer's install_runner.go already emits them.)
 *
 * Dev-mode fallback: when window.go is null (pure `npm run dev` outside
 * Wails, the Cloudflare Workers preview) we serve the simulated
 * buildScript / installScript from ./devMock.js so the wizard still demos
 * end-to-end. The simulated arrays are intentionally not bundled into the
 * Wails production build path; they're imported inside the dev-only branch
 * and tree-shaken when unused.
 *
 * Compatibility: BUILD_PHASES / INSTALL_PHASES / buildScript /
 * installScript are re-exported here so callers that import them from
 * "./Run.jsx" keep working unchanged. They're now sourced from
 * ./devMock.js. */

import React from "react";
import { Btn, ErrorDetails } from "./shared.jsx";
import { GetLog } from "./api.js";
import {
  BUILD_PHASES,
  INSTALL_PHASES,
  buildScript,
  installScript,
  hasWails,
} from "./devMock.jsx";

export { BUILD_PHASES, INSTALL_PHASES, buildScript, installScript };

/* useWailsScript: subscribe to a "<prefix>:log" / "<prefix>:phase" /
 * "<prefix>:done" / "<prefix>:error" event stream and yield the same
 * { lines, prog, phase, done, errorMsg } shape RunScreen consumes when
 * driving the simulated path.
 *
 * eventPrefix is "build" or "install". When hasWails() is false this
 * hook returns null so callers can fall back to the script-driven
 * timer in RunScreen.
 *
 * `enabled` (default true): pass false when some OTHER hook instance
 * already owns the event subscriptions and the caller is a pure
 * renderer of that shared state (RunScreen's controlled `job` mode).
 * This guarantees exactly one EventsOn set per stream. */
export function useWailsScript(eventPrefix, phases, enabled = true) {
  const [lines, setLines] = React.useState([]);
  // Holds the trailing partial line between log chunks (the runner streams in
  // arbitrary-size pieces that don't align to newlines).
  const pendingRef = React.useRef("");
  const [prog, setProg] = React.useState(0);
  const [phase, setPhase] = React.useState(phases[0].label);
  const [done, setDone] = React.useState(false);
  const [errorMsg, setErrorMsg] = React.useState(null);

  React.useEffect(() => {
    if (!enabled || !hasWails() || !window.runtime || typeof window.runtime.EventsOn !== "function") return;

    let mounted = true;
    pendingRef.current = ""; // fresh line buffer per run
    const unsubs = [];
    const subscribe = (name, cb) => {
      const off = window.runtime.EventsOn(name, cb);
      if (typeof off === "function") unsubs.push(off);
    };

    const stamp = () => {
      const d = new Date();
      const hh = String(d.getHours()).padStart(2, "0");
      const mm = String(d.getMinutes()).padStart(2, "0");
      const ss = String(d.getSeconds()).padStart(2, "0");
      return `${hh}:${mm}:${ss}`;
    };

    const pushLines = (split) => {
      if (split.length === 0) return;
      setLines(prev => {
        const t = stamp();
        const next = prev.slice();
        for (const ln of split) {
          next.push({ t, prog: prog, node: <span>{ln}</span> });
        }
        return next;
      });
    };

    subscribe(`${eventPrefix}:log`, (chunk) => {
      // The runner streams output in arbitrary-size chunks that don't align to
      // newlines; a single line often arrives across several events. Buffer
      // until a newline so each row is a whole line, instead of shattering e.g.
      // "1 warning generated." into four rows.
      const text = typeof chunk === "string" ? chunk : String(chunk);
      pendingRef.current += text;
      const nl = pendingRef.current.lastIndexOf("\n");
      if (nl < 0) return; // no complete line yet, keep buffering
      const ready = pendingRef.current.slice(0, nl);
      pendingRef.current = pendingRef.current.slice(nl + 1);
      pushLines(ready.split("\n").filter(s => s.length > 0));
    });

    // Flush any trailing partial line (output that never ended in a newline) so
    // the last line isn't lost when the run finishes.
    const flushPending = () => {
      const rest = pendingRef.current;
      pendingRef.current = "";
      if (rest) pushLines(rest.split("\n").filter(s => s.length > 0));
    };

    subscribe(`${eventPrefix}:phase`, (payload) => {
      // peacock-installer emits a structured Progress object; the
      // build side currently only ticks log lines but will gain a
      // phase emitter alongside this skill. Defensive parsing handles
      // both shapes.
      let p = payload;
      if (typeof payload === "string") {
        try { p = JSON.parse(payload); } catch (_e) { p = { phase: payload }; }
      }
      if (p && typeof p === "object") {
        if (typeof p.percent === "number") setProg(p.percent);
        if (typeof p.phase === "string") setPhase(p.phase);
      }
    });

    subscribe(`${eventPrefix}:done`, () => {
      flushPending();
      setDone(true);
      setProg(100);
    });

    subscribe(`${eventPrefix}:error`, (payload) => {
      flushPending();
      const msg = typeof payload === "string" ? payload : "build failed";
      setErrorMsg(msg);
      setDone(true);
    });

    // Backfill the history the live stream missed. The "<prefix>:log" event is
    // fire-and-forget, so mounting this view late, or opening it AFTER a step
    // already failed, would otherwise lose the earlier output, including the
    // error that mattered. App.GetLog returns everything emitted so far on this
    // channel; prepend it ahead of any live lines. In the common case (viewing
    // a finished/failed run) no live events race, so this is the full log.
    GetLog(`${eventPrefix}:log`).then((hist) => {
      if (!mounted || !hist) return;
      const split = hist.split("\n").filter(s => s.length > 0);
      if (split.length === 0) return;
      setLines(prev => {
        const histRows = split.map(ln => ({ t: "", prog: 0, node: <span>{ln}</span> }));
        return [...histRows, ...prev];
      });
    }).catch(() => { /* best effort */ });

    return () => {
      mounted = false;
      for (const off of unsubs) {
        try { off(); } catch (_e) { /* noop */ }
      }
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [eventPrefix, enabled]);

  if (!enabled || !hasWails()) return null;
  return { lines, prog, phase, done, errorMsg };
}

/* RunScreen: the shared progress-bar + log view. When driven by a real
 * backend (Wails present), subscribes to the eventPrefix-keyed stream. When
 * in dev-mode (no Wails), falls back to the script-driven simulated path the
 * maintainer's preview deploy still needs.
 *
 * Backward-compatible: existing callers that pass `script` + `phases`
 * keep working; they're treated as the dev-mode source of truth and
 * the live path is opt-in via the `eventPrefix` prop.
 *
 * Controlled mode: pass `job` ({ lines, prog, phase, done, errorMsg })
 * and RunScreen becomes a pure renderer of that external state. It
 * runs no internal timer, makes NO Wails subscriptions of its own
 * (the job's owner holds the single EventsOn set), and never fires
 * onDone (the controller owns completion routing). Standalone
 * self-driving mode is the default and is what BuildFlow/InstallFlow
 * rely on. */
export function RunScreen({ script, title, meta, phases, onDone, onBack, eventPrefix, job, onProceed }) {
  const wails = useWailsScript(eventPrefix || "build", phases, !job);
  const live = job || wails;

  const [n, setN] = React.useState(0);
  const simProg = n > 0 ? script[n - 1].prog : 0;
  React.useEffect(() => {
    if (live) return; // external job / Wails events drive progress, no timer needed.
    if (n >= script.length) { const t = setTimeout(onDone, 900); return () => clearTimeout(t); }
    const t = setTimeout(() => setN(n + 1), n === 0 ? 300 : 300 + Math.random() * 240);
    return () => clearTimeout(t);
  }, [n, live]);

  // Fire onDone once for the live path when the backend emits :done,
  // but NOT on :error (it also flips `done` to stop the spinner; the
  // failure banner below owns that state instead of the success screen),
  // and NOT in controlled mode (the job's owner routes on completion).
  React.useEffect(() => {
    if (job || !live || !live.done || live.errorMsg) return;
    const t = setTimeout(onDone, 600);
    return () => clearTimeout(t);
  }, [live && live.done]);

  const prog = live ? live.prog : simProg;
  const phase = live
    ? live.phase
    : phases.reduce((a, p) => (prog >= p.at ? p.label : a), phases[0].label);
  const lines = live ? live.lines : script.slice(0, n);
  const recent = lines.slice(-5);
  const [showLog, setShowLog] = React.useState(false);
  const stillRunning = live ? !live.done : n < script.length;
  const failed = !!(live && live.errorMsg);
  const succeeded = !!(live && live.done && !live.errorMsg);
  const failTitle = (eventPrefix || "build") === "install" ? "Install failed" : "Build failed";
  const pct = Math.max(0, Math.min(100, Math.round(prog)));

  return (
    <div className="run">
      <p className="meta-line">{meta}</p>

      {failed ? (
        <div className="alert is-error run-alert" role="alert">
          <div className="title-row">
            <h1 className="section-title">{failTitle}</h1>
            <span className="badge err">Stopped</span>
          </div>
          <p className="prose">Something went wrong and the run had to stop.</p>
          <ErrorDetails text={live.errorMsg} />
          <div className="alert-acts">
            <Btn variant="primary" onClick={() => setShowLog(true)}>Show full log</Btn>
            {onBack && <Btn variant="secondary" onClick={onBack}>Back</Btn>}
          </div>
        </div>
      ) : succeeded && job ? (
        <section className="done-panel" role="status">
          <span className="badge ok">Complete</span>
          <h1 className="section-title">Image built successfully</h1>
          <p className="prose">
            Your flashable PeacockOS image is assembled{onProceed ? ". Continue when you're ready." : "."}
          </p>
          <div className="actions">
            <Btn variant="primary" onClick={onProceed || onBack}>
              {onProceed ? "Continue" : "Back"}
            </Btn>
          </div>
        </section>
      ) : (
        <section className="run-progress" aria-live="polite">
          <div className="percent" aria-hidden="true">{pct}<span>%</span></div>
          <h1 className="section-title">{title}</h1>
          <p className="prose">{prog >= 100 ? "Complete." : `${phase}.`}</p>
          <div className="progress" role="progressbar" aria-valuemin={0} aria-valuemax={100}
            aria-valuenow={pct} aria-label={title}>
            <span style={{ width: pct + "%" }} />
          </div>
          <ol className="run-phases" aria-label="Run phases">
            {phases.map((p, i) => {
              const cur = phase === p.label && prog < 100;
              const done = (prog > p.at && phase !== p.label) || prog >= 100;
              const s = done ? "done" : cur ? "cur" : "pend";
              return (
                <li key={i} className={"run-phase " + s}>
                  <span className="run-phase-title">{p.label}</span>
                  <span className="run-phase-state">{done ? "Done" : cur ? "In progress" : "Waiting"}</span>
                </li>
              );
            })}
          </ol>
        </section>
      )}

      <div className="log-actions">
        <button className="text-action" type="button"
          aria-expanded={showLog} aria-controls="run-log"
          onClick={() => setShowLog(s => !s)}>
          {showLog ? "Hide full log" : "Show full log"}
        </button>
      </div>

      {showLog ? (
        <div className="log log-tall" id="run-log" tabIndex={0} aria-label="Full run log">
          {lines.map((l, i) => (
            <div key={i} className="log-line">
              {l.t ? <span className="log-time">{l.t}</span> : null}
              <span className="log-text">{l.node}</span>
            </div>
          ))}
          {stillRunning && <div className="log-line log-dim">Still running.</div>}
        </div>
      ) : (
        <div className="run-recent" aria-label="Recent log lines">
          {recent.length > 0
            ? recent.map((l, i) => (
              <div key={i} className="log-line">
                <span className="log-text">{l.node}</span>
              </div>
            ))
            : <div className="log-line log-dim">Waiting for log output.</div>}
        </div>
      )}
    </div>
  );
}

export function BuildDone({ dev, flavor, initSys, desktop, onHome, onAgain }) {
  const [copied, setCopied] = React.useState(false);
  const path = `~/.local/var/peacock/${dev.code}.img`;
  const copy = () => {
    setCopied(true);
    setTimeout(() => setCopied(false), 1400);
    try {
      if (navigator.clipboard && navigator.clipboard.writeText) navigator.clipboard.writeText(path).catch(() => {});
    } catch (_e) { /* clipboard unavailable */ }
  };
  return (
    <section className="done-screen">
      <span className="badge ok">Image ready</span>
      <h1 className="section-title">Your image is ready</h1>
      <p className="meta-line">Image flavor {flavor}, init system {initSys}.</p>
      <p className="prose">
        A flashable PeacockOS image for the {dev.name} has been assembled. Connect your phone in
        the device hub to flash PRP recovery and install PeacockOS, or write the image to an SD card.
      </p>
      <div className="codebox">
        <code>{path}</code>
        <button type="button" className="btn secondary" onClick={copy}>
          {copied ? "Copied" : "Copy path"}
        </button>
      </div>
      <div className="actions">
        <Btn variant="primary" onClick={onHome}>Go to device hub</Btn>
        <Btn variant="secondary" onClick={onAgain || onHome}>Build another</Btn>
      </div>
    </section>
  );
}

export function InstallDone({ user, onHome }) {
  return (
    <section className="done-screen">
      <span className="badge ok">Installation complete</span>
      <h1 className="section-title">PeacockOS is installed</h1>
      <p className="prose">
        The system is ready on your disk. Remove the live medium and reboot to start using
        PeacockOS{user ? `, ${user}` : ""}.
      </p>
      <div className="actions">
        <Btn variant="primary" onClick={onHome}>Restart now</Btn>
        <Btn variant="secondary" onClick={onHome}>Keep testing live</Btn>
      </div>
    </section>
  );
}
