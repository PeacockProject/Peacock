/* AdbDeviceCard.jsx: authorized ADB device view.
 *
 * Checks lock state, resolves the phone against the signed genmirror
 * catalog, and either guides an unlock or starts the verified PRP flash.
 * Compatibility comes from the catalog passed down by DeviceHub; unlock and
 * flash state come from the watcher. */
import React from "react";
import { Btn, ErrorDetails, WaitingIndicator } from "./shared.jsx";
import { ConfirmModal } from "./Dialogs.jsx";
import { unlockGuideFor } from "./adbWalkthroughs.js";
import { findCatalogDevice, DOCS_URL } from "./catalogMatch.js";
import InlineText from "./InlineText.jsx";

export default function AdbDeviceCard({
  device,
  catalogDevices,
  catalogLoaded,
  catalogError,
  onRefreshCatalog,
  onRecheck,
  onFlash,
  onFlashMinkernel,
}) {
  const st = device || {};
  const dev = findCatalogDevice(st, catalogDevices);
  const catalogLoading = !catalogError && !catalogLoaded;
  const wrongTarget = !!(dev && String(dev.flashMethod || "").toLowerCase() === "qemu");
  const supported = !!(dev && !wrongTarget);

  const unlock = st.unlock || "unknown";
  const locked = unlock === "locked";
  const unlocked = unlock === "unlocked";
  const guide = unlockGuideFor({ manufacturer: st.manufacturer, model: st.model });
  const method = String((dev && dev.flashMethod) || "").toLowerCase();
  const isMinkernel = !!(dev && dev.bootloader && String(dev.bootloader.kind || "").toLowerCase() === "minkernel");

  const [confirmOpen, setConfirmOpen] = React.useState(false);

  const recheck = () => {
    if (onRecheck) onRecheck();
    else if (onRefreshCatalog) onRefreshCatalog();
  };

  if (catalogError) {
    return (
      <section className="section">
        <div className="section-head">
          <div>
            <div className="title-row">
              <h2 className="section-title">Can&apos;t check this phone yet</h2>
              <span className="badge err">Offline</span>
            </div>
            <p className="prose">
              The phone is connected, but Peacock couldn&apos;t load the signed device list.
              Check your internet connection and try again.
            </p>
            <ErrorDetails text={catalogError} />
          </div>
          <div className="section-actions">
            {onRefreshCatalog && <Btn variant="secondary" onClick={onRefreshCatalog}>Try again</Btn>}
          </div>
        </div>
      </section>
    );
  }

  if (catalogLoading) {
    return (
      <section className="section">
        <div className="section-head">
          <div>
            <div className="title-row">
              <h2 className="section-title">{st.model || "Android phone"}</h2>
              <span className="badge ok">Connected</span>
            </div>
            <p className="prose">Checking whether this phone is supported.</p>
          </div>
        </div>
        <div className="wait-box">
          <WaitingIndicator label="Loading the device list" />
        </div>
      </section>
    );
  }

  if (!supported || wrongTarget) {
    return (
      <section className="section">
        <div className="section-head">
          <div>
            <div className="title-row">
              <h2 className="section-title">This phone isn&apos;t supported yet</h2>
              <span className="badge warn">Unsupported</span>
            </div>
            <p className="prose">
              {wrongTarget
                ? "This device list entry is for an emulator, so there is no recovery image to install over USB."
                : `Peacock couldn't find ${st.model || "this phone"} in the signed device list, so there is no recovery image to install on it.`}
            </p>
          </div>
        </div>
        <div className="split">
          <div>
            <ul className="notes">
              <li>Only phones in the signed PeacockOS device list can receive a verified PRP recovery image.</li>
              <li>Check the supported devices page, or refresh the list in case this phone was added recently.</li>
            </ul>
          </div>
          <aside className="side-box">
            <div className="actions">
              <a className="doclink" href={DOCS_URL} target="_blank" rel="noreferrer">
                Supported devices and recovery docs
                <span className="sr-only"> (opens in a new tab)</span>
              </a>
              {onRefreshCatalog && <Btn variant="secondary" onClick={onRefreshCatalog}>Refresh device list</Btn>}
            </div>
          </aside>
        </div>
      </section>
    );
  }

  const doFlash = () => {
    setConfirmOpen(false);
    if (isMinkernel) {
      if (onFlashMinkernel) onFlashMinkernel();
      return;
    }
    if (onFlash) onFlash(method);
  };

  return (
    <section className="section">
      <div className="section-head">
        <div>
          <div className="title-row">
            <h2 className="section-title">{st.model || dev.name || "Android phone"}</h2>
            <span className="badge ok">Connected</span>
            {locked && <span className="badge warn">Bootloader locked</span>}
            {unlocked && <span className="badge ok">Bootloader unlocked</span>}
          </div>
          <p className="prose">
            {locked
              ? (isMinkernel
                ? "To flash MinKernel on this phone, unlock the bootloader first."
                : "To install PRP recovery on this phone, unlock the bootloader first.")
              : (isMinkernel ? "Ready to flash MinKernel." : "Ready to install PRP recovery.")}
          </p>
        </div>
      </div>

      {locked ? (
        <div className="split">
          <div>
            <h3 className="sub-title">{guide.title}</h3>
            <p className="prose">{guide.blurb}</p>
            <ol className="steps">
              {guide.steps.map((s, i) => (
                <li key={i}><span className="step-n">{i + 1}</span><span><InlineText text={s} /></span></li>
              ))}
            </ol>
            <ul className="notes">
              <li className="warn">Unlocking the bootloader erases all data on the phone. Back up anything important first.</li>
            </ul>
          </div>
          <aside className="side-stack">
            <div className="wait-box">
              <WaitingIndicator label="Waiting for unlock" />
              <p className="prose prose-sm">
                Once the phone reports unlocked, this screen switches to the install action by itself.
              </p>
              <div className="actions">
                <Btn variant="secondary" onClick={recheck}>Check again</Btn>
              </div>
            </div>
          </aside>
        </div>
      ) : (
        <div className="split">
          <div>
            <h3 className="sub-title">{isMinkernel ? "Flash MinKernel" : "Install PRP recovery"}</h3>
            <p className="prose">
              {isMinkernel
                ? `Peacock downloads the signed MinKernel image for ${dev.name}, verifies it, flashes it to the boot partition, and restarts the phone into MinKernel.`
                : `Peacock downloads the signed PRP recovery image for ${dev.name}, verifies it, and installs it. The phone then restarts into PRP recovery.`}
            </p>
            <ul className="notes">
              {!unlocked && (
                <li className="warn">
                  Peacock will check the bootloader lock again before writing anything.
                </li>
              )}
              {isMinkernel && (
                <li>
                  After MinKernel starts, the next step installs PRP recovery from MinKernel.
                </li>
              )}
              <li>Keep the phone connected and powered on until the install finishes.</li>
            </ul>
          </div>
          <aside className="side-box">
            <Btn variant="primary" onClick={() => setConfirmOpen(true)}>
              {isMinkernel ? "Flash MinKernel" : "Install PRP recovery"}
            </Btn>
          </aside>
        </div>
      )}

      <ConfirmModal
        open={confirmOpen}
        tag={isMinkernel ? "Flash MinKernel" : "Install PRP recovery"}
        title={isMinkernel
          ? `Flash MinKernel on ${st.model || dev.name || "this phone"}?`
          : `Install PRP recovery on ${st.model || dev.name || "this phone"}?`}
        confirmLabel={isMinkernel ? "Flash MinKernel" : "Install recovery"}
        onConfirm={doFlash}
        onCancel={() => setConfirmOpen(false)}
      >
        {isMinkernel ? (
          <>
            <p className="modal-body">
              Peacock will download and verify the signed MinKernel image for{" "}
              <strong>{dev.name}</strong> and flash it to the phone&apos;s boot partition.
            </p>
            <p className="modal-body">
              The phone will restart into MinKernel. Keep the USB cable connected while it
              restarts, then install PRP recovery from MinKernel. If the download or signature
              check fails, nothing is written.
            </p>
          </>
        ) : (
          <>
            <p className="modal-body">
              Peacock will download and verify the signed PRP recovery image for{" "}
              <strong>{dev.name}</strong> and install it on the phone.
            </p>
            <p className="modal-body">
              The phone will restart into PRP recovery. If the download or signature check fails,
              nothing is written.
            </p>
          </>
        )}
      </ConfirmModal>
    </section>
  );
}
