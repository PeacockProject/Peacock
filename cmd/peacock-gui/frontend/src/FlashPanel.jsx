/* FlashPanel.jsx: live MinKernel / PRP recovery flash progress + log drawer. */
import React from "react";
import { Btn } from "./shared.jsx";
import { actionableFlashError } from "./flashFlow.js";

export { actionableFlashError } from "./flashFlow.js";

export default function FlashPanel({ flash, onDismiss, onCancel }) {
  const [showLog, setShowLog] = React.useState(false);
  const logRef = React.useRef(null);
  const failed = !!flash.error;
  const done = !!flash.done;
  const active = !!flash.active && !failed && !done;
  const pct = Math.max(0, Math.min(100, Math.round(flash.percent || 0)));
  const update = flash.stage === "minkernel-update";
  const mk = update || flash.stage === "minkernel";

  React.useEffect(() => {
    if (showLog && logRef.current) {
      logRef.current.scrollTop = logRef.current.scrollHeight;
    }
  }, [showLog, flash.log, flash.logVersion]);

  if (!flash.taskId && !failed && !done && !flash.phase) return null;

  const title = failed
    ? (mk ? "MinKernel flash failed" : "PRP recovery flash failed")
    : done
      ? (update ? "MinKernel updated" : mk ? "MinKernel flashed" : "PRP recovery flashed")
      : flash.message || (mk ? "Flashing MinKernel" : "Flashing PRP recovery");

  return (
    <section className={"flash-panel" + (failed ? " is-fail" : done ? " is-done" : "")}>
      <div className="section-head">
        <div>
          <div className="title-row">
            <h2 className="section-title">{title}</h2>
          </div>
          <p className="prose">
            {failed
              ? [flash.target, flash.message].filter(Boolean).join(" · ")
              : done
                ? update ? "Verified MinKernel " + flash.version + " after restart." : (mk
                  ? "MinKernel is installed. The phone is restarting into MinKernel, and Peacock continues with PRP recovery automatically."
                  : "The flash finished and the phone is restarting into PRP recovery. Keep it connected; this screen switches to the PRP dashboard automatically when it appears.")
                : "Keep the phone plugged in. Do not unplug the USB cable or power off the device while partitions are being written."}
          </p>
        </div>
        <div className="flash-meter">
          <div className="pct" aria-label={`${pct} percent complete`}>
            <span className="pct-num">{pct}</span><span className="pct-sign">%</span>
          </div>
          {active && !update && onCancel && (
            <Btn variant="subtle" disabled={!flash.taskId || flash.cancelling} onClick={onCancel}>
              {flash.cancelling ? "Cancelling…" : flash.taskId ? "Cancel flash" : "Starting flash…"}
            </Btn>
          )}
        </div>
      </div>

      <div className="progress" role="progressbar" aria-valuemin={0} aria-valuemax={100}
        aria-valuenow={pct} aria-label="Flash progress">
        <span style={{ width: pct + "%" }} />
      </div>

      {active && flash.cancelError && <p role="alert">Couldn’t cancel. {flash.cancelError}</p>}
      {failed && (
        <div className="alert is-error" role="alert">
          <p className="alert-title">{actionableFlashError(flash.error, flash.stage)}</p>
          {!update && <p className="prose prose-sm">{flash.error}</p>}
          <p className="prose prose-sm">Review the connected phone and confirm the operation again before writing.</p>
          <div className="alert-acts">
            <Btn variant="primary" onClick={onDismiss}>{update ? "Review phone" : "Retry from device screen"}</Btn>
          </div>
        </div>
      )}

      <div className="log-actions">
        <button className="text-action" type="button"
          aria-expanded={showLog} aria-controls="flash-log"
          onClick={() => setShowLog((v) => !v)}>
          {showLog ? "Hide flash log" : "Show flash log"}
        </button>
        {done && onDismiss && (
          <button className="text-action" type="button" onClick={onDismiss}>Dismiss</button>
        )}
      </div>
      {showLog && (
        <div className="log" id="flash-log" ref={logRef} tabIndex={0} aria-label="Flash log">
          {(flash.log || "").split("\n").filter((l) => l.length > 0).map((line, i) => (
            <div key={i} className="log-line">{line}</div>
          ))}
          {active && <div className="log-line log-dim">Still running.</div>}
          {!flash.log && <div className="log-line log-dim">Waiting for output.</div>}
        </div>
      )}
    </section>
  );
}
