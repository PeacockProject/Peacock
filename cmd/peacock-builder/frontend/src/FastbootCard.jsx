/* FastbootCard.jsx: fastboot/bootloader device view.
 *
 * Checks bootloader lock state, matches the product against the signed
 * catalog recipe, guides unlock when locked, and starts the next flash stage.
 * MinKernel devices have two stages: from stock fastboot Peacock flashes
 * MinKernel to the boot partition; once MinKernel fastboot is running it
 * flashes PRP recovery and boots it. The flash log drawer lives in the
 * hub-level FlashPanel so progress survives mode transitions. */
import React from "react";
import { Btn, ErrorDetails, WaitingIndicator } from "./shared.jsx";
import { ConfirmModal } from "./Dialogs.jsx";
import { unlockGuideFor } from "./adbWalkthroughs.js";
import { findCatalogDevice, isMinkernelProduct, productMatches, DOCS_URL } from "./catalogMatch.js";
import InlineText from "./InlineText.jsx";

export default function FastbootCard({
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
  const fb = st.fastboot || {};
  const product = fb.product || st.codename || "";
  const unlock = fb.unlocked || st.unlock || "unknown";
  const dev = findCatalogDevice(st, catalogDevices);
  const catalogLoading = !catalogError && !catalogLoaded;
  const wrongTarget = !!(dev && String(dev.flashMethod || "").toLowerCase() === "qemu");
  const supported = !!(dev && !wrongTarget);
  const minkernelMode = !!(fb.minkernel || isMinkernelProduct(product));
  const isMinkernelDevice = !!(
    dev &&
    dev.bootloader &&
    String(dev.bootloader.kind || "").toLowerCase() === "minkernel"
  );
  const stage1 = isMinkernelDevice && !minkernelMode;
  const stage2 = isMinkernelDevice && minkernelMode;

  const guide = unlockGuideFor({ manufacturer: st.manufacturer || (dev && dev.manufacturer), model: st.model || (dev && dev.name) });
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
              The phone is in fastboot mode, but Peacock couldn&apos;t load the signed device
              list. Check your internet connection and try again.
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
              <h2 className="section-title">{minkernelMode ? "MinKernel" : (product || "Fastboot phone")}</h2>
              <span className="badge ok">{minkernelMode ? "MinKernel fastboot" : "Fastboot"}</span>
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
                : (minkernelMode
                  ? "MinKernel is running on this phone, but Peacock couldn't match it to a supported phone in the signed device list."
                  : `Fastboot reports this phone as ${product || "an unknown model"}, which isn't in the signed device list.`)}
            </p>
            {minkernelMode && !wrongTarget && (
              <p className="prose prose-sm">
                Reconnect the phone in Android or stock fastboot so Peacock can identify the
                model, then flash MinKernel again.
              </p>
            )}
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

  const method = String(dev.flashMethod || "").toLowerCase();
  const fastbootCompatible = !method || method.startsWith("fastboot");
  const requireProduct = (dev.flash && dev.flash.requireProduct) || "";
  const productMismatch = !!requireProduct && !productMatches(requireProduct, product);
  const blockedMismatch = productMismatch && !isMinkernelDevice;
  const locked = unlock === "locked";
  const unlocked = unlock === "unlocked";
  const stageTitle = stage1 ? "Flash MinKernel" : "Install PRP recovery";

  const doFlash = () => {
    setConfirmOpen(false);
    if (stage1) {
      if (onFlashMinkernel) onFlashMinkernel();
      return;
    }
    if (onFlash) onFlash("");
  };

  return (
    <section className="section">
      <div className="section-head">
        <div>
          <div className="title-row">
            <h2 className="section-title">{dev.name}</h2>
            <span className="badge ok">{minkernelMode ? "MinKernel fastboot" : "Fastboot"}</span>
            {locked && <span className="badge warn">Bootloader locked</span>}
            {unlocked && <span className="badge ok">Bootloader unlocked</span>}
          </div>
          <p className="prose">
            {locked
              ? (stage2
                ? "To install PRP recovery on this phone, unlock the bootloader first."
                : (stage1
                  ? "To flash MinKernel on this phone, unlock the bootloader first."
                  : "To install PRP recovery on this phone, unlock the bootloader first."))
              : (stage1 ? "Ready to flash MinKernel." : "Ready to install PRP recovery.")}
          </p>
        </div>
      </div>

      {blockedMismatch && (
        <div className="alert is-error" role="status">
          <p className="alert-title">Start the phone in the right bootloader mode.</p>
          <p className="prose prose-sm">
            Fastboot reports {product || "an unknown model"}, while this phone&apos;s recovery
            image needs {requireProduct}. Restart the phone into the required bootloader mode,
            then reconnect.
          </p>
        </div>
      )}

      {!fastbootCompatible && (
        <div className="alert" role="status">
          <p className="alert-title">Use Download Mode for this phone</p>
          <p className="prose prose-sm">
            This phone installs recovery from Download Mode rather than fastboot. Put it
            into Download Mode and follow the steps on the main device screen.
          </p>
        </div>
      )}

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
              <li className="warn">Unlocking erases all data on the phone. Back up anything important first.</li>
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
            <h3 className="sub-title">{stageTitle}</h3>
            <p className="prose">
              {stage1
                ? "Peacock downloads the signed MinKernel image for this phone, flashes it to the boot partition, and restarts the phone into MinKernel. Keep the cable connected while it restarts."
                : (stage2
                  ? "MinKernel is running. Peacock downloads the signed PRP recovery image for this phone, flashes it, and restarts the phone into PRP recovery."
                  : "Peacock downloads the signed PRP recovery image for this phone, verifies it, and installs it. The phone then restarts into PRP recovery.")}
            </p>
            <ul className="notes">
              {!unlocked && (
                <li className="warn">
                  Peacock will check the bootloader lock again before writing anything.
                </li>
              )}
              {stage1 && (
                <li>The next step installs PRP recovery from MinKernel.</li>
              )}
              {stage2 && (
                <li>After PRP recovery starts, install PeacockOS from the PRP dashboard.</li>
              )}
              <li>
                {stage1
                  ? "Keep the phone connected and powered on while MinKernel is written and the phone restarts."
                  : "Keep the phone connected and powered on until the install finishes."}
              </li>
            </ul>
          </div>
          <aside className="side-box">
            {fastbootCompatible && !blockedMismatch ? (
              <Btn variant="primary" onClick={() => setConfirmOpen(true)}>
                {stageTitle}
              </Btn>
            ) : (
              <p className="fineprint warn">
                {blockedMismatch
                  ? "Available once the phone is in the required fastboot mode."
                  : "This phone installs recovery from Download Mode."}
              </p>
            )}
          </aside>
        </div>
      )}

      <ConfirmModal
        open={confirmOpen}
        tag={stageTitle}
        title={stage1 ? `Flash MinKernel on ${dev.name}?` : `Install PRP recovery on ${dev.name}?`}
        confirmLabel={stage1 ? "Flash MinKernel" : "Install recovery"}
        onConfirm={doFlash}
        onCancel={() => setConfirmOpen(false)}
      >
        {stage1 ? (
          <>
            <p className="modal-body">
              Peacock will download and verify the signed MinKernel image for{" "}
              <strong>{dev.name}</strong> and flash it to the phone&apos;s boot partition.
            </p>
            <p className="modal-body">
              The phone will restart into MinKernel. Keep the USB cable connected while it
              restarts, then install PRP recovery from MinKernel.
            </p>
          </>
        ) : (
          <>
            <p className="modal-body">
              Peacock will download and verify the signed PRP recovery image for{" "}
              <strong>{dev.name}</strong> and install it on the phone.
            </p>
            <p className="modal-body">
              The phone will restart into PRP recovery. Do not unplug the USB cable during the install.
            </p>
          </>
        )}
      </ConfirmModal>
    </section>
  );
}
