/* InstallFlow.jsx: Calamares-style installer
 *
 * Mounted by the peacock-installer binary (live ISO), which passes its own
 * API bindings as the `api` prop; `previewNote` defaults OFF so the normal
 * installer shows no strip.
 *
 * THE `api` PROP IS WHAT MAKES THIS REAL. This file lives in the
 * builder's tree and is symlinked into the installer, so it must NOT
 * import an api module directly: a bare `./api.js` import always resolves
 * to the BUILDER's api (which has no ListDisks/StartInstall) no matter who
 * mounts it. So the API is injected instead:
 *   - installer passes its real bindings  -> real disks, real install
 *   - no api prop                         -> mock disks, simulated run
 * That keeps any preview safe while the installer drives the actual
 * pipeline. */
import React from "react";
import { AppShell, Btn, ErrorDetails, Head, Toggle } from "./shared.jsx";
import { RunScreen, INSTALL_PHASES, installScript, InstallDone } from "./Run.jsx";
import { APP_VERSION } from "./meta.js";

const LANGS = ["English", "Français", "Deutsch", "Español", "日本語", "Nederlands", "Português", "Italiano", "Polski", "简体中文"];
const REGIONS = [
  { tz: "Europe/Amsterdam", off: "UTC+1" }, { tz: "Europe/London", off: "UTC+0" },
  { tz: "America/New_York", off: "UTC-5" }, { tz: "America/Los_Angeles", off: "UTC-8" },
  { tz: "Asia/Tokyo", off: "UTC+9" }, { tz: "Australia/Sydney", off: "UTC+11" },
];
const KEYBOARDS = [
  { id: "us", name: "English (US)", m: "QWERTY" }, { id: "uk", name: "English (UK)", m: "QWERTY" },
  { id: "de", name: "German", m: "QWERTZ" }, { id: "fr", name: "French", m: "AZERTY" },
  { id: "nl", name: "Dutch", m: "QWERTY" }, { id: "es", name: "Spanish", m: "QWERTY" },
];
// Mock disks: used ONLY when no api is injected (the builder's preview, or a
// plain `npm run dev`). The installer replaces these with ListDisks() output.
const DISKS = [
  { name: "Internal eMMC", node: "mmcblk0", meta: "samsung-jflte", cap: "16 GB" },
  { name: "microSD", node: "mmcblk1", meta: "removable", cap: "64 GB" },
  { name: "USB-OTG", node: "sda", meta: "SanDisk Ultra", cap: "32 GB" },
];
const ISTEPS = ["Welcome", "Location", "Keyboard", "Disk", "Account", "Summary", "Install"];

function slug(s) { return (s || "").toLowerCase().replace(/[^a-z0-9]+/g, "").slice(0, 16); }

export default function InstallFlow({ onHome, appClass, previewNote = false, api = null }) {
  const [step, setStep] = React.useState(0);
  const [lang, setLang] = React.useState("English");
  const [region, setRegion] = React.useState(REGIONS[0]);
  const [kb, setKb] = React.useState(KEYBOARDS[0]);
  const [disk, setDisk] = React.useState(null);
  const [disks, setDisks] = React.useState(DISKS);
  const [disksErr, setDisksErr] = React.useState("");
  const [startErr, setStartErr] = React.useState("");
  const [partMode, setPartMode] = React.useState("erase");
  const [fullname, setFullname] = React.useState("");
  const [username, setUsername] = React.useState("");
  const [hostname, setHostname] = React.useState("peacock");
  const [pw, setPw] = React.useState("");
  const [pw2, setPw2] = React.useState("");
  const [autologin, setAutologin] = React.useState(true);
  const [running, setRunning] = React.useState(false);
  const [idone, setIdone] = React.useState(false);
  const uid = React.useId();

  // Selectable targets = whole disks (erase) + their existing partitions
  // (format just that one, leave the rest of the disk alone). ListDisks already
  // returns each disk's children, so dual-boot needs no new backend data; the
  // partitions were simply never offered. A partition that is currently mounted
  // is skipped: it's in use by the running system.
  const targets = React.useMemo(() => {
    const out = [];
    for (const d of disks) {
      out.push({ ...d, isPartition: false });
      for (const p of (d.Children || d.children || [])) {
        const node = p.Node || p.node;
        if (!node || (p.Mountpoint || p.mountpoint)) continue;
        const fs = p.FSType || p.fstype || "unformatted";
        out.push({
          node,
          name: `${fs} partition on ${d.name}`,
          meta: `existing partition, ${fs}`,
          cap: p.Size || p.size || "",
          isPartition: true,
        });
      }
    }
    return out;
  }, [disks]);

  // Real disks, when an api is injected. ListDisks already excludes the live
  // medium itself, so the USB you booted from can't be offered as a target.
  React.useEffect(() => {
    if (!api || typeof api.ListDisks !== "function") return;
    let live = true;
    api.ListDisks()
      .then(ds => { if (live && Array.isArray(ds)) { setDisks(ds); setDisksErr(ds.length ? "" : "No installable disks found."); } })
      .catch(e => { if (live) setDisksErr(String(e && e.message ? e.message : e)); });
    return () => { live = false; };
  }, [api]);

  // Kick off the real install, then hand over to RunScreen, which is already
  // subscribed to the install:* Wails events this produces. Without an api we
  // stay on the simulated script (builder preview / dev mode).
  const beginInstall = React.useCallback(async () => {
    setStartErr("");
    if (api && typeof api.StartInstall === "function") {
      try {
        await api.StartInstall({
          targetDiskNode: disk.node,
          partMode,
          username, fullname, password: pw, autologin,
          hostname,
          locale: lang, keymap: kb.id, timezone: region.tz,
        });
      } catch (e) {
        setStartErr(String(e && e.message ? e.message : e));
        return; // stay on the summary so the error is visible + retryable
      }
    }
    setRunning(true);
  }, [api, disk, partMode, username, fullname, pw, autologin, hostname, lang, kb, region]);

  const setName = (v) => { setFullname(v); if (!username || username === slug(fullname)) setUsername(slug(v)); };
  const acctOk = username.trim() && pw && pw === pw2;
  const canNext = (step === 3 && !disk) ? false : (step === 4 ? acctOk : true);

  const status = (
    <React.Fragment>
      <span className="sbar-group">{disk ? `Target ${disk.node}` : "Live session"}</span>
      <span className="sbar-sep" aria-hidden="true" />
      <span className="sbar-group">{lang}, {kb.name}</span>
      <span className="sbar-right">Install, step {Math.min(step + 1, 7)} of 7</span>
    </React.Fragment>
  );

  if (running || idone) {
    return (
      <AppShell appClass={appClass}
        title={<span>Install PeacockOS <span className="dim">/ {disk.node}</span></span>}
        status={status}>
        {idone
          ? <InstallDone user={username} onHome={onHome} />
          : <RunScreen script={installScript(disk, username)} title="Installing PeacockOS"
              meta={`Target ${disk.node}, ${disk.cap}`} phases={INSTALL_PHASES}
              eventPrefix="install" onDone={() => setIdone(true)}
              onBack={() => setRunning(false)} />}
      </AppShell>
    );
  }

  const Footer = (
    <div className="mfoot">
      <Btn variant="secondary" onClick={() => (step === 0 ? onHome() : setStep(step - 1))}>
        {step === 0 ? "Cancel" : "Back"}
      </Btn>
      <div className="spacer" />
      <span className="hint">
        {step === 4 && !acctOk
          ? "Enter a username and a matching password."
          : `Step ${step + 1} of 7: ${ISTEPS[step]}`}
      </span>
      {step < 5
        ? <Btn variant="primary" disabled={!canNext} onClick={() => setStep(step + 1)}>Continue</Btn>
        : <Btn variant="primary" onClick={beginInstall}>Install now</Btn>}
    </div>
  );

  return (
    <AppShell appClass={appClass} title="Install PeacockOS" status={status}>
      <div className="wiz">
        <aside className="rail" aria-label="Install steps">
          <h2 className="rail-title">Install steps</h2>
          <ol className="wiz-steps">
            {ISTEPS.map((s, i) => {
              const current = i === step;
              const done = i < step;
              return (
                <li key={s} className="wiz-step-item">
                  {done ? (
                    <button type="button" className="wiz-step is-done" onClick={() => setStep(i)}>
                      <span className="wiz-step-n">{i + 1}</span>
                      <span className="wiz-step-label">{s}</span>
                    </button>
                  ) : (
                    <span className={"wiz-step" + (current ? " is-current" : "")} aria-current={current ? "step" : undefined}>
                      <span className="wiz-step-n">{i + 1}</span>
                      <span className="wiz-step-label">{s}</span>
                    </span>
                  )}
                </li>
              );
            })}
          </ol>
          <p className="rail-note">PeacockOS {APP_VERSION}, live session</p>
        </aside>
        <div className="main">
          {previewNote && (
            <p className="preview-note" role="note">
              You&apos;re previewing the installer. The real install runs from a PeacockOS live USB.
            </p>
          )}
          <div key={step} className="mflow">
            {step === 0 && (
              <React.Fragment>
                <Head t="Welcome to PeacockOS" s="This assistant installs PeacockOS onto your device. Pick a language to begin. You can change everything later." />
                <div className="mbody">
                  <fieldset className="choice-set">
                    <legend className="field-label">Language</legend>
                    <div className="choice-grid">
                      {LANGS.map(l => (
                        <label key={l} className={"choice choice-inline" + (lang === l ? " on" : "")}>
                          <input type="radio" name={`${uid}-lang`} value={l} checked={lang === l} onChange={() => setLang(l)} />
                          <span className="choice-title">{l}</span>
                        </label>
                      ))}
                    </div>
                  </fieldset>
                </div>
              </React.Fragment>
            )}

            {step === 1 && (
              <React.Fragment>
                <Head t="Where are you?" s="Sets your timezone and clock. PeacockOS will keep system time in sync." />
                <div className="mbody">
                  <fieldset className="choice-set">
                    <legend className="field-label">Timezone</legend>
                    <div className="choice-list">
                      {REGIONS.map(r => (
                        <label key={r.tz} className={"choice choice-inline" + (region.tz === r.tz ? " on" : "")}>
                          <input type="radio" name={`${uid}-region`} value={r.tz} checked={region.tz === r.tz} onChange={() => setRegion(r)} />
                          <span className="choice-main">
                            <span className="choice-title">{r.tz.split("/").pop().replace(/_/g, " ")}</span>
                            <span className="choice-meta mono">{r.tz}, {r.off}</span>
                          </span>
                        </label>
                      ))}
                    </div>
                  </fieldset>
                </div>
              </React.Fragment>
            )}

            {step === 2 && (
              <React.Fragment>
                <Head t="Keyboard layout" s="Choose a layout, then try it in the field below to make sure it feels right." />
                <div className="mbody">
                  <fieldset className="choice-set">
                    <legend className="field-label">Layout</legend>
                    <div className="choice-grid">
                      {KEYBOARDS.map(k => (
                        <label key={k.id} className={"choice" + (kb.id === k.id ? " on" : "")}>
                          <input type="radio" name={`${uid}-keyboard`} value={k.id} checked={kb.id === k.id} onChange={() => setKb(k)} />
                          <span className="choice-main">
                            <span className="choice-title">{k.name}</span>
                            <span className="choice-meta">{k.m}</span>
                          </span>
                        </label>
                      ))}
                    </div>
                  </fieldset>
                  <div className="field field-narrow">
                    <label className="field-label" htmlFor={`${uid}-keytest`}>Test your keyboard</label>
                    <input id={`${uid}-keytest`} className="inp" placeholder="Type here to test" />
                  </div>
                </div>
              </React.Fragment>
            )}

            {step === 3 && (
              <React.Fragment>
                <Head t="Where should it live?" s="Choose a disk to receive PeacockOS, and how to partition it." />
                <div className="mbody">
                  {disksErr && (
                    <div className="alert is-error" role="alert">
                      <p className="alert-title">Couldn&apos;t list disks.</p>
                      <ErrorDetails text={disksErr} />
                    </div>
                  )}
                  <fieldset className="choice-set">
                    <legend className="field-label">Target disk or partition</legend>
                    <div className="choice-list">
                      {targets.map(d => (
                        <label key={d.node} className={"choice choice-inline" + (disk && disk.node === d.node ? " on" : "")}>
                          <input
                            type="radio"
                            name={`${uid}-disk`}
                            value={d.node}
                            checked={!!disk && disk.node === d.node}
                            onChange={() => { setDisk(d); setPartMode(d.isPartition ? "partition" : "erase"); }}
                          />
                          <span className="choice-main">
                            <span className="choice-title">{d.name}</span>
                            <span className="choice-meta mono">{d.node}, {d.meta}</span>
                          </span>
                          <span className="choice-cap">{d.cap}</span>
                        </label>
                      ))}
                    </div>
                  </fieldset>
                  {/* "manual" (create/resize partitions) is not implemented. Offering it
                      would walk the user through the whole wizard only to fail at the
                      final click. Erasing a whole disk vs. using one existing partition
                      is implied by WHICH target was picked, so there is nothing to choose
                      here; we just state what will happen. */}
                  {disk && partMode === "erase" && (
                    <div className="alert is-warn" role="status">
                      <p className="prose prose-sm">
                        <strong>Heads up.</strong> Installing will erase everything on {disk.name} ({disk.node}),
                        including any other operating system. This can&apos;t be undone.
                      </p>
                    </div>
                  )}
                  {disk && partMode === "partition" && (
                    <div className="alert is-info" role="status">
                      <p className="prose prose-sm">
                        PeacockOS will be installed into <strong>{disk.node}</strong>, reformatting only that
                        partition. The rest of the disk, and anything else installed on it, is left alone.
                      </p>
                    </div>
                  )}
                </div>
              </React.Fragment>
            )}

            {step === 4 && (
              <React.Fragment>
                <Head t="Create your account" s="Your user on the new system. The password is also used for administrator (sudo) access." />
                <div className="mbody">
                  <div className="form-stack">
                    <div className="field">
                      <label className="field-label" htmlFor={`${uid}-fullname`}>Full name</label>
                      <input id={`${uid}-fullname`} className="inp" value={fullname} placeholder="Pavo Cristatus" onChange={e => setName(e.target.value)} />
                    </div>
                    <div className="form-grid">
                      <div className="field">
                        <label className="field-label" htmlFor={`${uid}-username`}>Username</label>
                        <input id={`${uid}-username`} className="inp mono" value={username} placeholder="pavo" onChange={e => setUsername(slug(e.target.value))} />
                      </div>
                      <div className="field">
                        <label className="field-label" htmlFor={`${uid}-hostname`}>Hostname</label>
                        <input id={`${uid}-hostname`} className="inp mono" value={hostname} onChange={e => setHostname(slug(e.target.value))} />
                      </div>
                    </div>
                    <div className="form-grid">
                      <div className="field">
                        <label className="field-label" htmlFor={`${uid}-pw`}>Password</label>
                        <input id={`${uid}-pw`} className="inp" type="password" value={pw} placeholder="Password" onChange={e => setPw(e.target.value)} />
                      </div>
                      <div className="field">
                        <label className="field-label" htmlFor={`${uid}-pw2`}>
                          Confirm password
                          {pw2 && pw !== pw2 ? <small className="field-error">doesn&apos;t match</small> : null}
                        </label>
                        <input id={`${uid}-pw2`} className="inp" type="password" value={pw2} placeholder="Repeat password"
                          aria-invalid={pw2 && pw !== pw2 ? "true" : undefined} onChange={e => setPw2(e.target.value)} />
                      </div>
                    </div>
                    <div className="option-row">
                      <div className="option-text">
                        <p className="option-title">Log in automatically</p>
                        <p className="prose prose-sm">Skip the password prompt at boot.</p>
                      </div>
                      <Toggle on={autologin} onClick={() => setAutologin(!autologin)} label="Log in automatically" />
                    </div>
                  </div>
                </div>
              </React.Fragment>
            )}

            {step === 5 && (
              <React.Fragment>
                <Head t="Review and install" s="Confirm the plan. Nothing has been written yet. Clicking Install begins the changes." />
                <div className="mbody">
                  <dl className="facts facts-grid">
                    <div className="fact"><dt>Language</dt><dd>{lang}</dd></div>
                    <div className="fact"><dt>Timezone</dt><dd>{region.tz}</dd></div>
                    <div className="fact"><dt>Keyboard</dt><dd>{kb.name}</dd></div>
                    <div className="fact"><dt>Target disk</dt><dd>{disk ? `${disk.node}, ${disk.cap}` : "Not selected"}</dd></div>
                    <div className="fact"><dt>Partitioning</dt><dd>{partMode === "erase" ? "Erase the whole disk" : "Use this partition only"}</dd></div>
                    <div className="fact"><dt>Hostname</dt><dd>{hostname}</dd></div>
                    <div className="fact"><dt>User</dt><dd>{username || "Not set"}</dd></div>
                    <div className="fact"><dt>Autologin</dt><dd>{autologin ? "Yes" : "No"}</dd></div>
                  </dl>
                  <div className="alert is-warn" role="status">
                    <p className="prose prose-sm">
                      PeacockOS will be installed to <strong>{disk ? disk.name : "the selected disk"}</strong>
                      {disk ? ` (${disk.node})` : ""}, erasing its contents. The device will be bootable after a restart.
                    </p>
                  </div>
                  {startErr && (
                    <div className="alert is-error" role="alert">
                      <p className="alert-title">Couldn&apos;t start the install.</p>
                      <p className="prose prose-sm">Nothing has been written to the disk.</p>
                      <ErrorDetails text={startErr} />
                    </div>
                  )}
                </div>
              </React.Fragment>
            )}
          </div>
          {Footer}
        </div>
      </div>
    </AppShell>
  );
}
