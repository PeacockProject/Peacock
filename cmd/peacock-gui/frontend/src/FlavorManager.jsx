/* FlavorManager.jsx: installed PeacockOS flavors on the device.
 *
 * Lists flavors from `flavors.list`, lets the user set the default, add a
 * flavor from the signed genmirror index, and remove a flavor (requiring a
 * replacement default when removing the current default). Add/remove run as
 * prpd tasks; their log/progress is streamed via the shared task props. */
import React from "react";
import { Btn, ErrorDetails } from "./shared.jsx";
import { ConfirmModal } from "./Dialogs.jsx";
import {
  PRPListFlavors,
  PRPSetDefaultFlavor,
  PRPAddFlavor,
  PRPRemoveFlavor,
} from "./api.js";
import { errText, fmtLogTime } from "./util.js";

function FlavorTaskCard({ task, logs, onDismiss, connected }) {
  if (!task) return null;
  const active = task.state !== "done" && task.state !== "error" && task.state !== "cancelled";
  const failed = task.state === "error" || task.state === "cancelled";
  const ok = task.state === "done";
  const label = task.kind === "flavor.remove" ? "Remove flavor" : "Add flavor";
  const tail = (logs || []).slice(-40);
  const pct = Math.max(0, Math.min(100, task.percent || 0));
  return (
    <div className={"task-block" + (failed ? " is-error" : ok ? " is-done" : "")}>
      <div className="section-head">
        <div>
          <div className="title-row">
            <h4 className="block-title">{label}</h4>
            <span className={"badge " + (failed ? "err" : ok ? "ok" : "warn")}>
              {failed ? "Failed" : ok ? "Complete" : "In progress"}
            </span>
          </div>
          <p className="prose prose-sm">
            {active
              ? `${label} in progress.`
              : ok
                ? (task.summary || "Finished.")
                : (task.error && task.error.message) || "The flavor operation failed."}
          </p>
        </div>
        <div className="section-actions">
          {active && task.percent ? <span className="meta-text">{pct}%</span> : null}
          {!active && (
            <Btn variant="secondary" onClick={onDismiss} disabled={!connected}>Dismiss</Btn>
          )}
        </div>
      </div>
      {active && (
        <div className="progress" role="progressbar" aria-valuemin={0} aria-valuemax={100}
          aria-valuenow={Math.round(pct)} aria-label="Flavor task progress">
          <span style={{ width: pct + "%" }} />
        </div>
      )}
      {tail.length > 0 && (
        <div className="log log-tail" tabIndex={0} aria-label="Flavor task log">
          {tail.map((l, i) => (
            <div key={(l.seq != null ? l.seq : i)} className={"log-line lv-" + (l.level || "info")}>
              <span className="log-time">{fmtLogTime(l.ts)}</span>
              <span className="log-text">{l.text}</span>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

export default function FlavorManager({
  state,
  task,
  taskLogs,
  connected,
  onRefreshFlavors,
  onClearTask,
  flavorCatalog,
  flavorCatalogError,
  onLoadFlavorCatalog,
}) {
  const [flavors, setFlavors] = React.useState(null);
  const [loading, setLoading] = React.useState(false);
  const [loadErr, setLoadErr] = React.useState("");
  const [busyDefault, setBusyDefault] = React.useState("");
  const [actionErr, setActionErr] = React.useState("");
  const [actionOk, setActionOk] = React.useState("");
  const [addPick, setAddPick] = React.useState("");
  const [addBusy, setAddBusy] = React.useState(false);
  const [removeName, setRemoveName] = React.useState("");
  const [newDefault, setNewDefault] = React.useState("");
  const [removeBusy, setRemoveBusy] = React.useState(false);
  const uid = React.useId();

  const flavorTask = task && (task.kind === "flavor.add" || task.kind === "flavor.remove") ? task : null;
  const flavorTaskActive = !!flavorTask && flavorTask.state !== "done" && flavorTask.state !== "error" && flavorTask.state !== "cancelled";

  const refresh = React.useCallback(async () => {
    if (!connected) return;
    setLoading(true);
    setLoadErr("");
    try {
      const fs = await PRPListFlavors();
      if (fs && typeof fs === "object") setFlavors(fs);
      else if (state && state.flavors) setFlavors(state.flavors);
    } catch (e) {
      setLoadErr(errText(e));
      if (state && state.flavors) setFlavors(state.flavors);
    } finally {
      setLoading(false);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [connected]);

  React.useEffect(() => {
    if (!connected) return;
    if (onRefreshFlavors) onRefreshFlavors();
    refresh();
    if (onLoadFlavorCatalog) onLoadFlavorCatalog();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [connected]);

  /* Refresh list + device state when a flavor task finishes. */
  const prevTaskState = React.useRef("");
  React.useEffect(() => {
    const key = flavorTask ? flavorTask.id + ":" + flavorTask.state : "";
    if (key && key !== prevTaskState.current) {
      const finished = flavorTask.state === "done" || flavorTask.state === "error" || flavorTask.state === "cancelled";
      if (finished) {
        refresh();
        if (onRefreshFlavors) onRefreshFlavors();
      }
    }
    prevTaskState.current = key;
  }, [flavorTask && flavorTask.id, flavorTask && flavorTask.state]);

  const fs = flavors || (state && state.flavors) || { flavors: [], current: "", default: "" };
  const list = Array.isArray(fs.flavors) ? fs.flavors : [];
  const installedNames = new Set(list.map((f) => f.name));
  const catalogList = (flavorCatalog || []).filter((f) => !installedNames.has(f.id));

  React.useEffect(() => {
    if (addPick && !catalogList.some((f) => f.id === addPick)) setAddPick("");
    if (!addPick && catalogList.length > 0) setAddPick(catalogList[0].id);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [flavorCatalog, list.length]);

  async function makeDefault(name) {
    if (busyDefault) return;
    setBusyDefault(name);
    setActionErr("");
    setActionOk("");
    try {
      await PRPSetDefaultFlavor(name);
      setActionOk(`"${name}" is now the default flavor.`);
      await refresh();
      if (onRefreshFlavors) onRefreshFlavors();
    } catch (e) {
      setActionErr(errText(e));
    } finally {
      setBusyDefault("");
    }
  }

  async function addFlavor() {
    if (!addPick || addBusy || flavorTaskActive) return;
    setAddBusy(true);
    setActionErr("");
    setActionOk("");
    try {
      await PRPAddFlavor(addPick);
      setAddPick("");
    } catch (e) {
      setActionErr(errText(e));
    } finally {
      setAddBusy(false);
    }
  }

  const removeIsDefault = (() => {
    const f = list.find((x) => x.name === removeName);
    return !!(f && f.default);
  })();
  const others = list.filter((f) => f.name !== removeName).map((f) => f.name);
  const removeBlocked = removeIsDefault && !newDefault;

  function openRemove(name) {
    setActionErr("");
    setActionOk("");
    setRemoveName(name);
    setNewDefault("");
  }

  async function confirmRemove() {
    if (!removeName || removeBusy || removeBlocked) return;
    setRemoveBusy(true);
    setActionErr("");
    try {
      await PRPRemoveFlavor(removeName, removeIsDefault ? newDefault : "");
      setRemoveName("");
      setNewDefault("");
    } catch (e) {
      setRemoveName("");
      setActionErr(errText(e));
    } finally {
      setRemoveBusy(false);
    }
  }

  return (
    <div className="flavors">
      <div className="section-head">
        <div>
          <h3 className="sub-title">PeacockOS flavors on this device</h3>
          <p className="prose">
            Switch the default flavor that boots, add flavors from the online catalog, or remove
            ones you no longer need.
          </p>
        </div>
        <div className="section-actions">
          <Btn variant="secondary" disabled={loading || !connected}
            onClick={loading ? undefined : refresh}>
            {loading ? "Refreshing" : "Refresh"}
          </Btn>
        </div>
      </div>

      {loadErr && (
        <div className="alert is-error" role="alert">
          <p className="alert-title">Couldn&apos;t read flavors from the device.</p>
          <ErrorDetails text={loadErr} />
        </div>
      )}
      {actionErr && <p className="inline-error" role="alert">{actionErr}</p>}
      {actionOk && <p className="inline-ok" role="status">{actionOk}</p>}

      <FlavorTaskCard task={flavorTask} logs={taskLogs}
        connected={connected}
        onDismiss={() => { if (onClearTask) onClearTask(); }} />

      <div className="flavor-list">
        {list.length === 0 && !loading && (
          <p className="empty">No flavors are installed on this device yet.</p>
        )}
        {list.map((f) => (
          <div key={f.name} className="flavor-row">
            <div className="flavor-row-main">
              <div className="flavor-row-name">
                <span className="flavor-name">{f.name}</span>
                {f.default && <span className="badge ok">Default</span>}
                {f.current && f.name === fs.current && <span className="badge">Current</span>}
              </div>
              <p className="flavor-row-meta">
                {f.configured ? "Ready to boot" : "Not configured yet"}
              </p>
            </div>
            <div className="flavor-row-actions">
              {!f.default && (
                <Btn variant="secondary" disabled={!!busyDefault || flavorTaskActive || !connected}
                  onClick={() => (busyDefault ? undefined : makeDefault(f.name))}>
                  {busyDefault === f.name ? "Setting" : "Set default"}
                </Btn>
              )}
              <Btn variant="ghost" disabled={flavorTaskActive || !connected || list.length <= 1}
                onClick={() => openRemove(f.name)}>Remove</Btn>
            </div>
          </div>
        ))}
      </div>

      <section className="form-block" aria-labelledby={`${uid}-add-title`}>
        <h4 id={`${uid}-add-title`} className="block-title">Add a flavor</h4>
        {catalogList.length > 0 ? (
          <div className="inline-form inline-form-end">
            <div className="field-grow">
              <label className="field-label" htmlFor={`${uid}-add-flavor`}>Flavor to add</label>
              <select id={`${uid}-add-flavor`} className="inp" value={addPick} onChange={(e) => setAddPick(e.target.value)}>
                {catalogList.map((f) => (
                  <option key={f.id} value={f.id}>
                    {f.name || f.id}{f.description ? ` - ${f.description}` : ""}
                  </option>
                ))}
              </select>
            </div>
            <Btn variant="primary" disabled={!addPick || addBusy || flavorTaskActive || !connected}
              onClick={addBusy ? undefined : addFlavor}>
              {addBusy ? "Starting" : "Add flavor"}
            </Btn>
          </div>
        ) : (
          <p className="prose prose-sm">
            {flavorCatalogError
              ? "The flavor catalog couldn't be loaded."
              : (flavorCatalog === null
                ? "Loading flavor catalog."
                : "Every flavor in the catalog is already installed on this device.")}
          </p>
        )}
        {flavorCatalogError && onLoadFlavorCatalog && (
          <div className="actions">
            <Btn variant="secondary" onClick={onLoadFlavorCatalog}>Retry catalog</Btn>
          </div>
        )}
      </section>

      <ConfirmModal
        open={!!removeName}
        tag="Remove flavor"
        title={removeName ? `Remove "${removeName}"?` : "Remove flavor?"}
        confirmLabel="Remove flavor"
        busy={removeBusy}
        confirmDisabled={removeBlocked}
        onConfirm={confirmRemove}
        onCancel={() => (removeBusy ? undefined : setRemoveName(""))}
      >
        <p className="modal-body">
          This deletes the {removeName} flavor from the device. Other flavors and user data are left alone.
        </p>
        {removeIsDefault && (
          <div className="modal-field">
            <p className="prompt-label" id={`${uid}-new-default`}>Choose a new default flavor</p>
            <div className="radio-list" role="radiogroup" aria-labelledby={`${uid}-new-default`}>
              {others.map((n) => (
                <label key={n} className={"radio-row" + (newDefault === n ? " on" : "")}>
                  <input
                    type="radio"
                    name={`${uid}-new-default`}
                    value={n}
                    checked={newDefault === n}
                    onChange={() => setNewDefault(n)}
                  />
                  <span>{n}</span>
                </label>
              ))}
            </div>
            {others.length === 0 && (
              <p className="prompt-hint">This is the only flavor installed, so it can&apos;t be removed.</p>
            )}
          </div>
        )}
      </ConfirmModal>
    </div>
  );
}
