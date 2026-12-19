import React from "react";
import { Btn, ErrorDetails, WaitingIndicator } from "./shared.jsx";
import { ConfirmModal } from "./Dialogs.jsx";
import { GetPRPRecoveryInfo, RebootPRPRecovery, ContinueMinkernelBoot } from "./api.js";
import { fastbootInstallStatus, prpProbeMessage, prpRecoveryDecision } from "./flashFlow.js";
import { errText } from "./util.js";

export default function MinkernelRecoveryCard({ dev, fb, onFlash, onRecheck, busy }) {
  const [info, setInfo] = React.useState(null);
  const [attempt, setAttempt] = React.useState(0);
  const [pending, setPending] = React.useState(false);
  const [sent, setSent] = React.useState(false);
  const [confirm, setConfirm] = React.useState(false);
  const [error, setError] = React.useState("");
  const { port } = dev;
  React.useEffect(() => {
    if (pending || sent) return;
    let active = true;
    setInfo(null);
    setConfirm(false);
    GetPRPRecoveryInfo(port).then((result) => {
      if (!active) return;
      if (!fb.serial || result.serial !== fb.serial || result.port !== port) {
        throw new Error(result.error || "The connected phone changed. Check again.");
      }
      setInfo(result);
    }).catch((e) => { if (active) setError(errText(e)); });
    return () => { active = false; };
  }, [port, fb.serial, fb.prpChecked, fb.prpInstalled, fb.prpVersion, fb.prpVersionUnreadable, attempt, pending, sent]);

  const check = () => {
    setError("");
    setSent(false);
    setInfo(null);
    onRecheck();
    setAttempt(n => n + 1);
  };
  const { boot, canContinue, label } = prpRecoveryDecision(info, fb);
  const disabled = busy || pending || sent || !info;
  const send = async (command) => {
    if (disabled) return;
    setPending(true);
    setError("");
    try {
      await command(port);
      setSent(true);
      onRecheck();
    } catch (e) {
      setError(errText(e));
    } finally {
      setPending(false);
    }
  };

  return (
    <section className="section">
      <div className="title-row">
        <h2 className="section-title">{dev.name}</h2>
        <span className="badge ok">MinKernel</span>
      </div>
      <p className="prose">MinKernel is running in USB fastboot mode.</p>
      <div className="split">
        <div aria-live="polite">
          {fastbootInstallStatus(fb).map(line => <p className="prose" key={line}>{line}</p>)}
          {!fb.prpChecked && <p className="prose">{prpProbeMessage(fb)}</p>}
          {info?.latestVersion && <p className="prose">
            {info.cached ? "Latest signed PRP in the verified cache" : "Latest signed PRP"} {info.latestVersion}.
            {info.status === "outdated" && " An upgrade is available."}
            {info.status === "current" && !info.cached && " The installed PRP version matches or exceeds this release."}
          </p>}
          {info?.cached && <p className="prose prose-sm">The mirror is unavailable. A newer release may exist.</p>}
          {info?.error && <p className="prose">Couldn’t check the latest signed version.</p>}
          {(pending || (!info && !error)) && <WaitingIndicator label={pending ? "Sending boot command" : "Checking signed PRP versions"} />}
          {sent && <p className="prose">Command sent. Wait for the phone to change modes.</p>}
          {error && <p className="prose">{error}</p>}
          {(info?.error || fb.prpProbeError) && <ErrorDetails text={info?.error || fb.prpProbeError} />}
        </div>
        <aside className="side-box">
          <div className="actions">
            {info && <Btn variant="primary" disabled={disabled} onClick={() => boot ? send(RebootPRPRecovery) : setConfirm(true)}>{label}</Btn>}
            {canContinue && <Btn variant="secondary" disabled={disabled} onClick={() => send(ContinueMinkernelBoot)}>Continue boot</Btn>}
            <Btn variant="secondary" disabled={busy || pending || (!info && !error)} onClick={check}>Check again</Btn>
          </div>
        </aside>
      </div>
      <ConfirmModal open={confirm && !disabled && !boot} tag={dev.name} title={label + "?"} confirmLabel={label}
        onCancel={() => setConfirm(false)} onConfirm={() => {
          setConfirm(false);
          if (!disabled && !boot) onFlash(dev.flashMethod);
        }}>
        <p className="modal-body">Peacock will verify and flash the signed PRP recovery image for {dev.name}, then restart the phone into recovery. Keep the USB cable connected.</p>
      </ConfirmModal>
    </section>
  );
}
