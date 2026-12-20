/* AdbEnableWalkthrough.jsx: MTP → enable USB debugging guidance.
 *
 * The walkthrough copy is data-driven (adbWalkthroughs.js). The watcher
 * advances the hub automatically once ADB becomes visible; this component
 * shows the steps and the live WaitingIndicator while it waits. */
import React from "react";
import { pickAdbWalkthrough, ADB_TROUBLESHOOTING } from "./adbWalkthroughs.js";
import { Btn, WaitingIndicator } from "./shared.jsx";

export { WaitingIndicator };

const ANDROID_CHOICES = ["", "8", "9", "10", "11", "12", "13", "14", "15", "16"];

function Troubleshooting({ items }) {
  const [open, setOpen] = React.useState(null);
  const baseId = React.useId();
  return (
    <section className="troubleshoot" aria-label="Troubleshooting">
      <h3 className="sub-title">ADB isn't showing up</h3>
      <div className="accordion">
        {items.map((it) => {
          const on = open === it.id;
          const panelId = `${baseId}-${it.id}`;
          return (
            <div key={it.id} className={"accordion-item" + (on ? " on" : "")}>
              <button className="accordion-btn" type="button" aria-expanded={on}
                aria-controls={panelId}
                onClick={() => setOpen(on ? null : it.id)}>
                <span>{it.title}</span>
                <span className="accordion-state">{on ? "Hide" : "Show"}</span>
              </button>
              {on && <div className="accordion-body" id={panelId}>{it.body}</div>}
            </div>
          );
        })}
      </div>
    </section>
  );
}

export default function AdbEnableWalkthrough({ deviceState }) {
  const [versionOverride, setVersionOverride] = React.useState("");
  const st = deviceState || {};
  const manufacturer = st.manufacturer || (st.mtp && st.mtp.manufacturer) || "";
  const model = st.model || (st.mtp && st.mtp.product) || "";
  const androidVersion = versionOverride || st.androidVersion || "";
  const guide = pickAdbWalkthrough({ manufacturer, model, androidVersion });

  return (
    <section className="section">
      <div className="section-head">
        <div>
          <div className="title-row">
            <h2 className="section-title">Turn on USB debugging</h2>
          </div>
          <p className="prose">
            USB debugging lets this computer prepare your phone for PeacockOS.
          </p>
          <p className="prose prose-sm">
            On {guide.oemLabel}, look in {guide.path}.
          </p>
        </div>
        <div className="section-actions">
          <label className="field-label field-inline" htmlFor="mtp-android-version">
            <span>Android version</span>
            <select id="mtp-android-version" className="inp"
              value={versionOverride}
              onChange={(e) => setVersionOverride(e.target.value)}>
              {ANDROID_CHOICES.map((v) => (
                <option key={v || "auto"} value={v}>{v ? `Android ${v}` : "Detect automatically"}</option>
              ))}
            </select>
          </label>
        </div>
      </div>

      <div className="split">
        <div>
          <ol className="steps">
            {guide.steps.map((s, i) => (
              <li key={i}><span className="step-n">{i + 1}</span><span>{s}</span></li>
            ))}
          </ol>
          {guide.notes && guide.notes.length > 0 && (
            <ul className="notes">
              {guide.notes.map((n, i) => <li key={i}>{n}</li>)}
            </ul>
          )}
        </div>
        <aside className="side-stack">
          <div className="wait-box">
            <WaitingIndicator label="Waiting for USB debugging" />
            <p className="prose prose-sm">
              Peacock checks automatically. Once USB debugging is on and you approve this
              computer on the phone, the next screen opens by itself.
            </p>
          </div>
          <Troubleshooting items={ADB_TROUBLESHOOTING} />
        </aside>
      </div>
    </section>
  );
}

export function AdbUnauthorizedPanel({ checking, onRefresh }) {
  return (
    <section className="section">
      <div className="section-head">
        <div>
          <div className="title-row">
            <h2 className="section-title">Allow USB debugging on your phone</h2>
          </div>
          <p className="prose">
            Only approve this computer if you trust it. Approval gives it access to your phone.
          </p>
        </div>
        <div className="section-actions">
          {onRefresh && <Btn variant="secondary" disabled={checking} onClick={onRefresh}>Check again</Btn>}
        </div>
      </div>
      <div className="split">
        <div>
          <ol className="steps">
            <li><span className="step-n">1</span><span>Unlock the phone and keep the screen on.</span></li>
            <li><span className="step-n">2</span><span>Tap <strong>Allow</strong> on the USB debugging prompt.</span></li>
            <li><span className="step-n">3</span><span>If no prompt appears, open Developer options, choose <strong>Revoke USB debugging authorizations</strong>, then reconnect the USB cable.</span></li>
          </ol>
        </div>
        <aside className="side-stack">
          <div className="wait-box">
            <WaitingIndicator label="Waiting for approval" />
            <p className="prose prose-sm">
              Peacock continues automatically after approval.
            </p>
          </div>
          <Troubleshooting items={ADB_TROUBLESHOOTING.filter((t) => t.id === "revoke" || t.id === "fingerprint" || t.id === "usb-mode")} />
        </aside>
      </div>
    </section>
  );
}
