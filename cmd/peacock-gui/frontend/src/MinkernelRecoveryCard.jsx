import React from "react";
import { Btn, ErrorDetails, WaitingIndicator } from "./shared.jsx";
import { InstallWarning } from "./InstallWarning.jsx";
import { ConfirmModal } from "./Dialogs.jsx";
import { GetPRPRecoveryInfo, RebootPRPRecovery, ContinueMinkernelBoot } from "./api.js";
import { fastbootInstallStatus, prpProbeMessage, prpRecoveryDecision } from "./flashFlow.js";
import { errText } from "./util.js";

export default function MinkernelRecoveryCard({ dev, fb, onFlash, onUpdate, onRecheck, onBooting, busy }) {
  const [info, setInfo] = React.useState(null);
  const [attempt, setAttempt] = React.useState(0);
  const [pending, setPending] = React.useState(false);
  const [sent, setSent] = React.useState(false);
  const [confirm, setConfirm] = React.useState(false);
  const [error, setError] = React.useState("");
  const { port } = dev;
  React.useEffect(() => {
    onBooting(pending || sent);
    return () => onBooting(false);
  }, [onBooting, pending, sent]);
  React.useEffect(() => {
    if (pending || sent || busy) return;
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
  }, [busy, port, fb.serial, fb.minkernelVersion, fb.minkernelVersionChecked, fb.prpChecked, fb.prpInstalled, fb.prpVersion, fb.prpVersionUnreadable, attempt, pending, sent]);

  const check = () => {
    setError("");
    setSent(false);
    setInfo(null);
    onRecheck();
    setAttempt(n => n + 1);
  };
  const { boot, canContinue, preferContinue, label } = prpRecoveryDecision(info, fb);
  const bootDisabled = busy || pending || sent || !fb.serial;
  const disabled = bootDisabled || !info;
  const send = async (command) => {
    if (bootDisabled) return;
    setPending(true);
    setError("");
    try {
      await command(port);
      setSent(true);
    } catch (e) {
      setError(errText(e));
    } finally {
      setPending(false);
    }
  };
  const continueButton = canContinue && (
    <Btn variant={preferContinue ? "primary" : "secondary"} disabled={bootDisabled}
      onClick={() => send(ContinueMinkernelBoot)}>Continue boot</Btn>
  );

  return (
    <section className="section">
      <h2 className="section-title">Recovery and boot options</h2>
      <p className="prose">MinKernel{fb.minkernelVersion ? " " + fb.minkernelVersion : ""} is running in USB fastboot mode.</p>
      {info?.latestMinkernel && <p className="prose">
        {!fb.minkernelVersion && (fb.minkernelVersionChecked ? "This build predates version reporting. " : "Couldn’t read the installed MinKernel version. ")}
        {info.cached ? "Cached signed MinKernel" : "Latest signed MinKernel"} {info.latestMinkernel}.
      </p>}
      <div className="split">
        <div aria-live="polite">
          {fastbootInstallStatus(fb).map(line => <p className="prose" key={line}>{line}</p>)}
          {!fb.prpChecked && <p className="prose">{prpProbeMessage(fb)}</p>}
          {!fb.osChecked && <p className="prose">MinKernel couldn’t confirm whether PeacockOS is bootable.</p>}
          {info?.latestVersion && <p className="prose">
            {info.cached ? "Latest signed PRP in the verified cache" : "Latest signed PRP"} {info.latestVersion}.
            {info.status === "outdated" && " An upgrade is available."}
            {info.status === "current" && !info.cached && " The installed PRP version matches or exceeds this release."}
          </p>}
          {info?.cached && <p className="prose prose-sm">The mirror is unavailable. A newer release may exist.</p>}
          {info?.error && <p className="prose">Couldn’t check the latest signed version.</p>}
          {(pending || (!sent && !info && !error)) && <WaitingIndicator label={pending ? "Sending boot command" : "Checking signed PRP versions"} />}
          {sent && <p className="prose">Command sent. Wait for the phone to change modes.</p>}
          {error && <p className="prose">{error}</p>}
          {(info?.error || fb.prpProbeError || fb.osProbeError) &&
            <ErrorDetails text={[info?.error, fb.prpProbeError, fb.osProbeError].filter(Boolean).join("\n")} />}
        </div>
        <aside className="boot-actions">
          {preferContinue && continueButton}
          {info && <Btn variant={preferContinue ? "secondary" : "primary"} disabled={disabled} onClick={() => boot ? send(RebootPRPRecovery) : setConfirm("prp")}>{label}</Btn>}
          {!preferContinue && continueButton}
          {fb.minkernelVersion && info?.updateAvailable && <Btn disabled={disabled} onClick={() => setConfirm("update")}>Update MinKernel</Btn>}
          <Btn variant="ghost" disabled={busy || pending || (!info && !error && !sent)} onClick={check}>Check again</Btn>
        </aside>
      </div>
      <ConfirmModal open={confirm === "prp" && !disabled && !boot} tag={dev.name} title={label + "?"} confirmLabel={label}
        onCancel={() => setConfirm(false)} onConfirm={() => {
          setConfirm(false);
          if (!disabled && !boot) onFlash(dev.flashMethod);
        }}>
        <InstallWarning />
        <p className="modal-body">Peacock will verify and flash the signed PRP recovery image for {dev.name}, then restart the phone into recovery. Keep the USB cable connected.</p>
      </ConfirmModal>
      <ConfirmModal open={confirm === "update" && !disabled && !!fb.minkernelVersion && info?.updateAvailable}
        tag={dev.name} title={"Update MinKernel to " + (info?.latestMinkernel || "") + "?"}
        confirmLabel="Update MinKernel" onCancel={() => setConfirm(false)}
        onConfirm={() => {
          setConfirm(false);
          if (!disabled && fb.minkernelVersion && info?.updateAvailable) onUpdate({ installed: fb.minkernelVersion, latest: info.latestMinkernel });
        }}>
        <InstallWarning />
        <p className="modal-body">MinKernel will write and verify its own boot image. PRP recovery and PeacockOS are outside the update area.</p>
        <p className="modal-body">Keep the phone connected and leave the volume buttons released until Peacock verifies the version after restart. Interrupting the write could prevent boot.</p>
      </ConfirmModal>
    </section>
  );
}
