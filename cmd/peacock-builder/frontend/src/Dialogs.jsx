/* Dialogs.jsx: accessible modal and destructive confirmation primitives. */
import React from "react";
import { createPortal } from "react-dom";
import { Btn } from "./shared.jsx";

const FOCUSABLE = [
  "a[href]",
  "button:not([disabled])",
  "input:not([disabled])",
  "select:not([disabled])",
  "textarea:not([disabled])",
  "[tabindex]:not([tabindex=\"-1\"])",
].join(",");

/* useDialogFocus traps Tab inside the container, closes on Escape when an
 * onClose handler is provided, moves focus into the dialog, and restores the
 * previously focused element on close. */
export function useDialogFocus(open, containerRef, onClose) {
  const onCloseRef = React.useRef(onClose);
  onCloseRef.current = onClose;

  React.useEffect(() => {
    if (!open) return undefined;
    const previous = typeof document !== "undefined" ? document.activeElement : null;
    const container = containerRef.current;
    const r = requestAnimationFrame(() => {
      if (!container) return;
      const items = Array.from(container.querySelectorAll(FOCUSABLE));
      const target = items[0] || container;
      if (target && typeof target.focus === "function") target.focus();
    });

    const onKey = (e) => {
      if (e.key === "Escape") {
        if (onCloseRef.current) {
          e.preventDefault();
          e.stopPropagation();
          onCloseRef.current();
        }
        return;
      }
      if (e.key !== "Tab" || !container) return;
      const items = Array.from(container.querySelectorAll(FOCUSABLE))
        .filter((el) => el !== container);
      if (items.length === 0) {
        e.preventDefault();
        container.focus();
        return;
      }
      const first = items[0];
      const last = items[items.length - 1];
      const active = document.activeElement;
      if (e.shiftKey && (active === first || active === container)) {
        e.preventDefault();
        last.focus();
      } else if (!e.shiftKey && active === last) {
        e.preventDefault();
        first.focus();
      }
    };

    document.addEventListener("keydown", onKey, true);
    return () => {
      cancelAnimationFrame(r);
      document.removeEventListener("keydown", onKey, true);
      if (previous && typeof previous.focus === "function") {
        try { previous.focus(); } catch (_err) { /* ignore */ }
      }
    };
  }, [open, containerRef]);
}

export function Modal({ open, onClose, children, className = "", labelledBy, ariaLabel }) {
  const cardRef = React.useRef(null);
  useDialogFocus(open, cardRef, onClose || null);
  if (!open) return null;
  const backdrop = onClose
    ? (
      <button
        type="button"
        className="modal-back"
        tabIndex={-1}
        aria-label="Close dialog"
        onClick={onClose}
      />
    )
    : <div className="modal-back" aria-hidden="true" />;
  return createPortal(
    <div className={"modal-wrap " + className}>
      {backdrop}
      <div
        className="modal-card"
        ref={cardRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby={labelledBy || undefined}
        aria-label={!labelledBy ? (ariaLabel || "Dialog") : undefined}
        tabIndex={-1}
      >
        {children}
      </div>
    </div>,
    document.body
  );
}

export function ConfirmModal({
  open,
  tag = "Confirm",
  title,
  children,
  confirmLabel = "Confirm",
  cancelLabel = "Cancel",
  warn = true,
  busy = false,
  confirmDisabled = false,
  onConfirm,
  onCancel,
}) {
  const titleId = React.useId();
  if (!open) return null;
  return (
    <Modal open={open} onClose={busy ? null : onCancel} labelledBy={titleId}>
      <h2 id={titleId} className="modal-title">{title}</h2>
      {tag ? <p className="modal-context">{tag}</p> : null}
      <div className="modal-body">{children}</div>
      <div className="modal-acts">
        <Btn variant="secondary" onClick={busy ? undefined : onCancel} disabled={busy}>
          {cancelLabel}
        </Btn>
        <Btn
          variant={warn ? "warn" : "primary"}
          onClick={busy || confirmDisabled ? undefined : onConfirm}
          disabled={busy || confirmDisabled}
        >
          {busy ? "Please wait" : confirmLabel}
        </Btn>
      </div>
    </Modal>
  );
}
