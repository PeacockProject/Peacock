/* FlashPanel.jsx: live MinKernel / PRP recovery flash progress + log drawer. */
import React from "react";
import { Btn, ErrorDetails } from "./shared.jsx";

export function actionableFlashError(message, stage) {
  const m = String(message || "");
  const l = m.toLowerCase();
  const mk = stage === "minkernel";
  if (!l) return "";
  if (l.includes("cancelled")) {
    return `${mk ? "The MinKernel flash" : "The PRP recovery flash"} was cancelled before it finished. Check the phone's current mode on this screen, then retry from the right screen.`;
  }
  if (l.includes("already running")) {
    return "MinKernel is already running on this phone. Install PRP recovery from the MinKernel fastboot screen instead.";
  }
  if (l.includes("running prp recovery")) {
    return "The phone is already in PRP recovery. Continue with installing PeacockOS from the PRP dashboard.";
  }
  if (l.includes("locked") || l.includes("unlock")) {
    return "The bootloader is still locked. Unlock it first: enable OEM unlocking in Developer options, run the fastboot unlock command, then retry.";
  }
  if (l.includes("no minkernel image") || l.includes("no bootloader image") ||
    l.includes("no boot_partition") || l.includes("has no boot_partition")) {
    return "The signed device list has no complete bootloader recipe for this phone. Refresh the device list and retry.";
  }
  if (l.includes("is not minkernel") || l.includes("not minkernel") || l.includes("flash minkernel first")) {
    return "The phone isn't running MinKernel yet. Flash MinKernel from the previous step, then retry from the MinKernel fastboot screen.";
  }
  if (l.includes("cannot use lk2nd") || l.includes("minkernel recipe")) {
    return "This device entry has a conflicting bootloader recipe. Refresh the signed device list and retry.";
  }
  if (l.includes("signature") || l.includes("sha256") || l.includes("verify") || l.includes("minisign")) {
    return "The downloaded image failed signature or checksum verification. The file was rejected and nothing was flashed. Check your network or mirror and retry.";
  }
  if (l.includes("could not boot recovery")) {
    return "Recovery didn't start after flashing. Keep the phone connected, check that MinKernel is still running, and retry from MinKernel fastboot.";
  }
  if (l.includes("download") || l.includes("catalog") || l.includes("network") || l.includes("no such host")) {
    return `Peacock couldn't download or verify the ${mk ? "MinKernel" : "required"} image. Check your internet connection and retry.`;
  }
  if (l.includes("flash tools") || l.includes("provision") || l.includes("chroot") || l.includes("heimdall") && l.includes("unavailable")) {
    return "The flash tools aren't ready yet. The first run downloads fastboot and heimdall into a chroot. Check internet access and admin (sudo) rights, then retry.";
  }
  if (l.includes("permission") || l.includes("denied") || l.includes("operation not permitted") || l.includes("udev")) {
    return "USB permission was denied. Check your udev rules on Linux, or your driver and admin permissions on Windows and macOS, reconnect the phone, and retry.";
  }
  if (l.includes("download mode") || l.includes("heimdall")) {
    return "No Samsung device was found in Download Mode. Power off, boot into Download Mode, connect USB, and retry.";
  }
  if (l.includes("product") || l.includes("bootloader")) {
    return "Fastboot reported a different product than this phone's recipe expects. Put the phone in the required bootloader mode, then retry.";
  }
  if (l.includes("did not appear") || l.includes("did not reappear")) {
    return mk
      ? "The phone didn't come back in MinKernel after restarting. Keep the USB cable connected, check that the phone powers on, and retry."
      : "The phone didn't come back after restarting. Check the USB cable, keep the phone connected, and retry from the right mode.";
  }
  if (l.includes("fastboot") || l.includes("no fastboot")) {
    return "The phone isn't visible over fastboot. Put it in fastboot or bootloader mode, use a data-capable USB cable, and retry.";
  }
  if (l.includes("adb")) {
    return "ADB couldn't find an authorized device. Unlock the phone, approve the USB debugging prompt, and retry.";
  }
  return "Flashing stopped with the error below. Fix the cause and retry from the right screen.";
}

export default function FlashPanel({ flash, onDismiss, onCancel, onRetry }) {
  const [showLog, setShowLog] = React.useState(false);
  const logRef = React.useRef(null);
  const failed = !!flash.error;
  const done = !!flash.done;
  const active = !!flash.active && !failed && !done;
  const pct = Math.max(0, Math.min(100, Math.round(flash.percent || 0)));
  const mk = flash.stage === "minkernel";

  React.useEffect(() => {
    if (showLog && logRef.current) {
      logRef.current.scrollTop = logRef.current.scrollHeight;
    }
  }, [showLog, flash.log, flash.logVersion]);

  if (!flash.taskId && !failed && !done && !flash.phase) return null;

  const title = failed
    ? (mk ? "MinKernel flash failed" : "PRP recovery flash failed")
    : done
      ? (mk ? "MinKernel flashed" : "PRP recovery flashed")
      : flash.message || (mk ? "Flashing MinKernel" : "Flashing PRP recovery");

  return (
    <section className={"flash-panel" + (failed ? " is-fail" : done ? " is-done" : "")}>
      <div className="section-head">
        <div>
          <div className="title-row">
            <h2 className="section-title">{title}</h2>
            <span className={"badge " + (failed ? "err" : done ? "ok" : "warn")}>
              {failed ? "Error" : done ? "Complete" : "In progress"}
            </span>
          </div>
          <p className="prose">
            {failed
              ? "The flash stopped. Read the guidance below, fix the cause, and try again."
              : done
                ? (mk
                  ? "MinKernel is installed. Keep the phone connected and continue with Install PRP recovery from the MinKernel fastboot screen."
                  : "The flash finished and the phone is booting into PRP recovery. Keep it connected; this screen switches to the PRP dashboard automatically when it appears.")
                : "Keep the phone plugged in. Do not unplug the USB cable or power off the device while partitions are being written."}
          </p>
        </div>
        <div className="flash-meter">
          <div className="pct" aria-label={`${pct} percent complete`}>
            <span className="pct-num">{pct}</span><span className="pct-sign">%</span>
          </div>
          {active && onCancel && (
            <Btn variant="subtle" onClick={onCancel}>Cancel flash</Btn>
          )}
        </div>
      </div>

      <div className="progress" role="progressbar" aria-valuemin={0} aria-valuemax={100}
        aria-valuenow={pct} aria-label="Flash progress">
        <span style={{ width: pct + "%" }} />
      </div>

      {failed && (
        <div className="alert is-error" role="alert">
          <p className="alert-title">{actionableFlashError(flash.error, flash.stage)}</p>
          <ErrorDetails text={flash.error} />
          <div className="alert-acts">
            {onRetry && <Btn variant="primary" onClick={onRetry}>Retry flash</Btn>}
            {onDismiss && <Btn variant="ghost" onClick={onDismiss}>Dismiss</Btn>}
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
