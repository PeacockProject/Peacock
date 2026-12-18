/* TerminalPane.jsx: embedded xterm.js terminal on the device.
 *
 * protocol: PRPTerminalOpen(cols, rows) -> {terminalId, cols, rows};
 *           terminal.data/exit events are base64/framed over prp:terminal:*.
 * The terminal disposes + closes its PTY when the tab unmounts, and opens a
 * fresh shell after the PRP session reconnects. */
import React from "react";
import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import "@xterm/xterm/css/xterm.css";
import { Btn, WaitingIndicator } from "./shared.jsx";
import {
  PRPTerminalOpen,
  PRPTerminalWrite,
  PRPTerminalResize,
  PRPTerminalClose,
  onJSON,
} from "./api.js";
import { b64Encode, b64Decode, errText } from "./util.js";

const TERM_THEME = {
  background: "#090d13",
  foreground: "#f3efe4",
  cursor: "#2bd4c4",
  cursorAccent: "#071012",
  selectionBackground: "rgba(43,212,196,.28)",
  black: "#101722",
  red: "#f0786a",
  green: "#2bd4c4",
  yellow: "#e8b84b",
  blue: "#8fb8d8",
  magenta: "#c7a6d9",
  cyan: "#2bd4c4",
  white: "#c7ccd4",
  brightBlack: "#5b6572",
  brightRed: "#f69387",
  brightGreen: "#5ee3d6",
  brightYellow: "#f0cf7a",
  brightBlue: "#a9cbe6",
  brightMagenta: "#d7bce6",
  brightCyan: "#6be8db",
  brightWhite: "#f3efe4",
};

export default function TerminalPane({ connected, capabilities, deviceName }) {
  const capable = !capabilities || capabilities.terminal !== false;
  const containerRef = React.useRef(null);
  const termRef = React.useRef(null);
  const fitRef = React.useRef(null);
  const termIdRef = React.useRef(null);
  const rafRef = React.useRef(0);
  const aliveRef = React.useRef(true);

  const [status, setStatus] = React.useState("idle"); // idle|opening|open|exited|error|disconnected
  const [error, setError] = React.useState("");
  const [exitCode, setExitCode] = React.useState(null);
  const [nonce, setNonce] = React.useState(0);

  /* Create xterm once + subscribe to terminal events. */
  React.useEffect(() => {
    aliveRef.current = true;
    const el = containerRef.current;
    if (!el || !capable) return undefined;
    const term = new Terminal({
      cursorBlink: true,
      fontFamily: "'Source Code Pro Variable', 'Source Code Pro', ui-monospace, SFMono-Regular, Menlo, monospace",
      fontSize: 13,
      lineHeight: 1.35,
      scrollback: 2000,
      theme: TERM_THEME,
      allowProposedApi: false,
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(el);
    termRef.current = term;
    fitRef.current = fit;

    const fitNow = () => {
      try {
        const dims = fit.proposeDimensions();
        if (dims && Number.isFinite(dims.cols) && Number.isFinite(dims.rows) && dims.cols > 0 && dims.rows > 0) {
          fit.fit();
        }
      } catch (_e) { /* hidden container: ResizeObserver retries */ }
    };
    const r1 = requestAnimationFrame(fitNow);
    if (typeof ResizeObserver !== "undefined") {
      fit._pbObserver = new ResizeObserver(() => {
        if (rafRef.current) cancelAnimationFrame(rafRef.current);
        rafRef.current = requestAnimationFrame(() => {
          rafRef.current = 0;
          if (aliveRef.current) fitNow();
        });
      });
      fit._pbObserver.observe(el);
    }

    const dataDisp = term.onData((data) => {
      const id = termIdRef.current;
      if (!id) return;
      PRPTerminalWrite(id, b64Encode(data)).catch(() => {});
    });
    const resizeDisp = term.onResize(({ cols, rows }) => {
      const id = termIdRef.current;
      if (!id) return;
      PRPTerminalResize(id, cols, rows).catch(() => {});
    });

    const offData = onJSON("prp:terminal:data", (ev) => {
      if (!ev || !termIdRef.current || ev.terminalId !== termIdRef.current) return;
      try {
        term.write(b64Decode(ev.dataBase64));
      } catch (_e) { /* ignore malformed frame */ }
    });
    const offExit = onJSON("prp:terminal:exit", (ev) => {
      if (!ev || !termIdRef.current || ev.terminalId !== termIdRef.current) return;
      termIdRef.current = null;
      setExitCode(typeof ev.code === "number" ? ev.code : 0);
      setStatus("exited");
    });

    return () => {
      aliveRef.current = false;
      cancelAnimationFrame(r1);
      if (rafRef.current) cancelAnimationFrame(rafRef.current);
      if (typeof offData === "function") offData();
      if (typeof offExit === "function") offExit();
      try { dataDisp.dispose(); } catch (_e) { /* ignore */ }
      try { resizeDisp.dispose(); } catch (_e) { /* ignore */ }
      if (fit._pbObserver) { try { fit._pbObserver.disconnect(); } catch (_e) { /* ignore */ } }
      const id = termIdRef.current;
      termIdRef.current = null;
      if (id) PRPTerminalClose(id).catch(() => {});
      try { term.dispose(); } catch (_e) { /* ignore */ }
      termRef.current = null;
      fitRef.current = null;
    };
  }, [capable]);

  /* Open (or re-open) a shell whenever connected changes or the user restarts. */
  React.useEffect(() => {
    if (!capable) return undefined;
    const term = termRef.current;
    if (!term) return undefined;

    if (!connected) {
      if (termIdRef.current) {
        const old = termIdRef.current;
        termIdRef.current = null;
        PRPTerminalClose(old).catch(() => {});
        setStatus("disconnected");
      }
      return undefined;
    }

    let alive = true;
    async function open() {
      if (termIdRef.current) {
        const old = termIdRef.current;
        termIdRef.current = null;
        PRPTerminalClose(old).catch(() => {});
      }
      try { fitRef.current && fitRef.current.fit(); } catch (_e) { /* hidden */ }
      term.reset();
      setStatus("opening");
      setError("");
      setExitCode(null);
      const cols = term.cols || 80;
      const rows = term.rows || 24;
      try {
        const res = await PRPTerminalOpen(cols, rows);
        if (!alive) {
          if (res && res.terminalId) PRPTerminalClose(res.terminalId).catch(() => {});
          return;
        }
        if (!res || !res.terminalId) throw new Error("The phone didn't start a shell.");
        termIdRef.current = res.terminalId;
        setStatus("open");
        if (res.cols && res.rows && (res.cols !== term.cols || res.rows !== term.rows)) {
          try { term.resize(res.cols, res.rows); } catch (_e) { /* ignore */ }
        }
        try { term.focus(); } catch (_e) { /* ignore */ }
      } catch (e) {
        if (!alive) return;
        setError(errText(e));
        setStatus("error");
      }
    }
    open();
    return () => { alive = false; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [connected, capable, nonce]);

  if (!capable) {
    return (
      <section className="terminal">
        <div className="section-head">
          <div>
            <h3 className="sub-title">Terminal</h3>
          </div>
        </div>
        <div className="alert is-info">
          <p className="prose prose-sm">
            This recovery session doesn&apos;t include a terminal. Use the Logs tab to view
            install output instead.
          </p>
        </div>
      </section>
    );
  }

  return (
    <section className="terminal">
      <div className="section-head">
        <div>
          <h3 className="sub-title">Shell on {deviceName || "device"}</h3>
          <p className="prose">
            A shell running on the phone through the recovery session. It closes when you leave
            this tab.
          </p>
        </div>
        <div className="section-actions">
          <Btn variant="secondary" disabled={status === "opening" || !connected}
            onClick={() => { try { termRef.current && termRef.current.clear(); } catch (_e) { /* ignore */ } }}>
            Clear
          </Btn>
          <Btn variant="secondary" disabled={!connected || status === "opening"}
            onClick={() => setNonce((n) => n + 1)}>
            {status === "exited" || status === "error" ? "New shell" : "Restart shell"}
          </Btn>
        </div>
      </div>

      <div className="tp-frame">
        <div className="tp-term" ref={containerRef} />
        {status !== "open" && (
          <div className="tp-overlay">
            {status === "idle" && <p className="tp-ov-txt">Opening a shell on the phone.</p>}
            {status === "opening" && (
              <WaitingIndicator label="Opening shell on the device" />
            )}
            {status === "disconnected" && (
              <WaitingIndicator label="Connection lost. Waiting for the phone to reconnect." />
            )}
            {status === "exited" && (
              <React.Fragment>
                <p className="tp-ov-txt">Shell exited{exitCode != null ? ` (code ${exitCode})` : ""}.</p>
                <Btn variant="primary" disabled={!connected} onClick={() => setNonce((n) => n + 1)}>Start a new shell</Btn>
              </React.Fragment>
            )}
            {status === "error" && (
              <React.Fragment>
                <p className="tp-ov-txt tp-ov-err">Couldn&apos;t open a terminal: {error}</p>
                <Btn variant="primary" disabled={!connected} onClick={() => setNonce((n) => n + 1)}>Retry</Btn>
              </React.Fragment>
            )}
          </div>
        )}
      </div>
      <p className="fineprint">
        Closing this tab closes the shell on the phone.
      </p>
    </section>
  );
}
