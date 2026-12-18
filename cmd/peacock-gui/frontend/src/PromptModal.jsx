/* PromptModal.jsx: renders a daemon-originated prpd prompt.
 *
 * prpd sends `prompt` requests during install preflight (flavor, disk, Wi-Fi,
 * clock warnings) and any future wrapped tool. The pending request waits for
 * an answer via PRPAnswerPrompt; cancelling replies `{cancelled:true}` so the
 * daemon can abort the task safely. */
import React from "react";
import { Btn, ErrorDetails, Toggle } from "./shared.jsx";
import { Modal } from "./Dialogs.jsx";
import { PRPAnswerPrompt } from "./api.js";
import { errText } from "./util.js";

function initialValue(field) {
  if (field.default !== undefined && field.default !== null) {
    if (field.type === "confirm") {
      return field.default === true || field.default === "true" || field.default === 1;
    }
    return String(field.default);
  }
  if (field.type === "confirm") return false;
  if ((field.type === "select" || field.type === "radio") && field.options && field.options.length > 0) {
    return field.options[0].value;
  }
  return "";
}

function makeInitial(fields) {
  const out = {};
  for (const f of fields || []) out[f.id] = initialValue(f);
  return out;
}

function missingRequired(fields, values) {
  for (const f of fields || []) {
    if (!f.required) continue;
    if (f.type === "confirm") continue; // false means "no" and is answered back to the daemon
    const v = values[f.id];
    if (v == null || String(v).trim() === "") return f;
  }
  return null;
}

function FieldControl({ field, value, onChange, inputId, promptId }) {
  const type = field.type || "text";
  const options = field.options || [];
  if (type === "select") {
    return (
      <select id={inputId} className="inp" value={value || ""} onChange={(e) => onChange(e.target.value)}
        disabled={options.length === 0}>
        {options.map((opt) => (
          <option key={opt.value} value={opt.value}>{opt.label || opt.value}</option>
        ))}
        {options.length === 0 && <option value="">No options available</option>}
      </select>
    );
  }
  if (type === "radio") {
    return (
      <div className="prompt-opts" role="radiogroup" aria-labelledby={`${inputId}-label`}>
        {options.map((opt) => {
          const on = value === opt.value;
          return (
            <label key={opt.value} className={"prompt-opt" + (on ? " on" : "")}>
              <input
                type="radio"
                name={`${promptId}-${field.id}`}
                value={opt.value}
                checked={on}
                onChange={() => onChange(opt.value)}
              />
              <span>{opt.label || opt.value}</span>
            </label>
          );
        })}
        {options.length === 0 && <span className="prompt-hint">No options are available for this prompt.</span>}
      </div>
    );
  }
  if (type === "confirm") {
    return (
      <div className="prompt-confirm-row">
        <Toggle on={!!value} onClick={() => onChange(!value)} label={field.label || field.id} />
        <span className="prompt-confirm-txt">{value ? "Yes" : "No"}</span>
      </div>
    );
  }
  const inputType = type === "password" ? "password" : "text";
  return (
    <input
      id={inputId}
      className="inp"
      type={inputType}
      value={value == null ? "" : value}
      placeholder={field.placeholder || ""}
      autoComplete="off"
      onChange={(e) => onChange(e.target.value)}
    />
  );
}

export default function PromptModal({ prompt, onAnswered }) {
  const [values, setValues] = React.useState(() => makeInitial(prompt && prompt.fields));
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState("");

  const promptId = prompt && prompt.promptId;
  React.useEffect(() => {
    setValues(makeInitial(prompt && prompt.fields));
    setBusy(false);
    setError("");
  }, [promptId]);

  if (!prompt) return null;
  const fields = prompt.fields || [];
  const missing = missingRequired(fields, values);
  const kindLabel = String(prompt.kind || "input").replace(/^./, (ch) => ch.toUpperCase());

  async function send(payload) {
    setBusy(true);
    setError("");
    try {
      await PRPAnswerPrompt(prompt.promptId, payload);
      if (onAnswered) onAnswered(prompt.promptId);
    } catch (e) {
      setError(errText(e));
      setBusy(false);
    }
  }

  function submit(e) {
    if (e && e.preventDefault) e.preventDefault();
    if (busy || missing) return;
    const clean = {};
    for (const f of fields) {
      const v = values[f.id];
      if (f.type === "confirm") clean[f.id] = !!v;
      else clean[f.id] = v == null ? "" : String(v);
    }
    send({ values: clean });
  }

  function cancel() {
    if (busy) return;
    send({ cancelled: true });
  }

  return (
    <Modal open={!!prompt} onClose={busy ? null : cancel} labelledBy="prompt-title" className="prompt-modal">
      <form className="prompt-card" onSubmit={submit}>
        <h2 className="modal-title" id="prompt-title">{prompt.title || "Input needed"}</h2>
        <p className="modal-context">
          {kindLabel}{prompt.destructive ? ", destructive action" : ""}
        </p>
        {prompt.message && <p className="modal-body">{prompt.message}</p>}
        <div className="prompt-fields">
          {fields.map((f) => {
            const inputId = `pf-${prompt.promptId}-${f.id}`;
            const isConfirm = f.type === "confirm";
            const isRadio = f.type === "radio";
            return (
              <div key={f.id} className={"prompt-field" + (isConfirm ? " confirm" : "")}>
                {isConfirm ? (
                  <div className="prompt-label" id={`${inputId}-label`}>{f.label || f.id}</div>
                ) : isRadio ? (
                  <div className="prompt-label" id={`${inputId}-label`}>
                    {f.label || f.id}{f.required ? <span className="prompt-req"> (required)</span> : null}
                  </div>
                ) : (
                  <label className="prompt-label" htmlFor={inputId}>
                    {f.label || f.id}{f.required ? <span className="prompt-req"> (required)</span> : null}
                  </label>
                )}
                <FieldControl
                  field={f}
                  value={values[f.id]}
                  onChange={(v) => setValues((prev) => ({ ...prev, [f.id]: v }))}
                  inputId={inputId}
                  promptId={prompt.promptId}
                />
                {f.help && <p className="prompt-help">{f.help}</p>}
              </div>
            );
          })}
        </div>
        {missing && <p className="prompt-hint" role="status">{missing.label || missing.id} is required.</p>}
        {error && (
          <div className="modal-err" role="alert">
            <p>Couldn&apos;t send your answer. Try again.</p>
            <ErrorDetails text={error} />
          </div>
        )}
        <div className="modal-acts">
          <Btn variant="secondary" onClick={busy ? undefined : cancel} disabled={busy}>Cancel</Btn>
          <Btn
            variant={prompt.destructive ? "warn" : "primary"}
            onClick={busy || missing ? undefined : submit}
            disabled={busy || !!missing}
          >
            {busy ? "Sending" : "Continue"}
          </Btn>
        </div>
      </form>
    </Modal>
  );
}
