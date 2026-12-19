import React, { useEffect, useState } from "react";
import { Btn, WaitingIndicator } from "./shared.jsx";
import { OOBEFingerprint, OOBEConnect, OOBEDisconnect, OOBEPage, OOBEAnswer } from "./api.js";
import { errText } from "./util.js";

function Question({ field, index }) {
  const { type, label, value, required, placeholder } = field;
  const name = String(index);
  if (type === "info") return (
    <div className="field-label"><span>{label}</span><strong>{value}</strong></div>
  );
  if (type === "toggle") return (
    <label><input name={name} type="checkbox" defaultChecked={value === "true"} /> {label}</label>
  );
  return (
    <label className="field">
      <span className="field-label">{label}</span>
      {type === "dropdown" ? (
        <select className="inp" name={name} defaultValue={value} required={required}>
          {field.options.split("\n").map(option => <option key={option}>{option}</option>)}
        </select>
      ) : (
        <input className="inp" name={name} placeholder={placeholder} required={required}
          type={type === "password" ? "password" : "text"}
          autoComplete={type === "password" ? "new-password" : "off"}
          maxLength={type === "password" ? 159 : 255}
          defaultValue={type === "password" ? "" : value} />
      )}
    </label>
  );
}

export default function OobeSetup() {
  const [prefix, setPrefix] = useState("");
  const [paired, setPaired] = useState(false);
  const [page, setPage] = useState(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (paired) return;
    let stopped = false, timer;
    setPrefix("");
    async function identify() {
      try {
        const value = await OOBEFingerprint();
        if (!stopped && value) setPrefix(value);
      } catch {
        if (!stopped) timer = setTimeout(identify, 1500);
      }
    }
    identify();
    return () => { stopped = true; clearTimeout(timer); };
  }, [paired]);

  useEffect(() => {
    let stopped = false, timer;
    async function poll() {
      try {
        const current = await OOBEPage();
        if (stopped) return;
        if (current) {
          setPaired(true);
          setPage(current);
        }
        timer = setTimeout(poll, 300);
      } catch (e) {
        if (!stopped) {
          setError(errText(e));
          setPaired(false);
          setPage(null);
          await OOBEDisconnect();
          if (!stopped) timer = setTimeout(poll, 400);
        }
      }
    }
    poll();
    return () => { stopped = true; clearTimeout(timer); };
  }, []);

  async function run(fn) {
    setBusy(true);
    setError("");
    try { await fn(); }
    catch (e) { setError(errText(e)); }
    finally { setBusy(false); }
  }

  function submit(e) {
    e.preventDefault();
    if (busy) return;
    const form = e.currentTarget;
    const data = new FormData(form);
    if (!paired) {
      if (!prefix) return;
      const code = prefix + "-" + data.get("code");
      run(async () => {
        await OOBEConnect(code);
        setPaired(true);
      });
      return;
    }
    if (!page?.action) return;
    const values = page.fields.flatMap((field, i) => {
      if (field.type === "info") return [];
      if (field.type === "toggle") return [String(data.has(String(i)))];
      return [data.get(String(i))];
    });
    run(() => OOBEAnswer(page.revision, page.action, values));
  }

  const reply = action => run(() => OOBEAnswer(page.revision, action, []));
  return (
    <section className="section split">
      <div>
        <h2 className="section-title">{page?.title || (paired ? "Connected" : "Set up from this computer")}</h2>
        <p className="prose" aria-live="polite">
          {paired ? page?.description : prefix ? <>Check that the code on your phone starts with <strong className="mono">{prefix}</strong>. If it matches, enter the last six digits.</> : "Checking the connected phone…"}
        </p>
        {page?.progress >= 0 && <progress style={{ width: "100%" }} max="100" value={page.progress} />}
        {page?.internet && (
          <div className="side-box">
            <span>Your phone needs internet access to download setup files.</span>
            <Btn disabled={busy} onClick={() => reply("internet")}>Share internet over USB</Btn>
          </div>
        )}
        {paired && <div className="actions">
          <Btn variant="ghost" disabled={busy} onClick={() => run(async () => {
            await OOBEDisconnect();
            setPaired(false);
            setPage(null);
          })}>Disconnect</Btn>
          <span className="hint-line">{page?.forwarding ? "Sharing internet over USB" : "Paired over USB"}</span>
        </div>}
      </div>
      <form className="side-box" key={page?.revision ?? "pair"} onSubmit={submit}>
        {!paired ? (
          <label className="field">
            <span className="field-label">Six-digit PIN</span>
            <input className="inp mono" name="code" required autoComplete="off" spellCheck={false}
              placeholder="000000" inputMode="numeric" pattern="[0-9]{6}" maxLength={6} disabled={!prefix} />
          </label>
        ) : page?.fields.map((field, i) => <Question key={i} field={field} index={i} />)}
        {paired && !page?.action && <WaitingIndicator label="Waiting for the phone" />}
        {(error || page?.error) && <div role="alert" className="field-error">{error || page.error}</div>}
        <div className="actions">
          {page?.back && <Btn disabled={busy} onClick={() => reply("back")}>Back</Btn>}
          {(!paired || page?.action) && <Btn variant="primary" type="submit" disabled={busy || (!paired && !prefix)}>
            {paired ? page.label : "Pair phone"}
          </Btn>}
        </div>
      </form>
    </section>
  );
}
