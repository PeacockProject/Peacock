/* shared.jsx: Peacock GUI shared atoms + shell */
import React from "react";
import { openExternalURL } from "./externalLink.js";

const PKBASE = import.meta.env.BASE_URL;
export const FULL = PKBASE + "assets/peacock-full.svg";
export const HEAD = PKBASE + "assets/peacock-head.svg";

const __cache = {};
export function PK({ src, className = "", style }) {
  const ref = React.useRef(null);
  React.useEffect(() => {
    let alive = true;
    const apply = (t) => {
      if (!alive || !ref.current) return;
      ref.current.innerHTML = t;
      const s = ref.current.querySelector("svg");
      if (s) { s.removeAttribute("width"); s.removeAttribute("height"); }
    };
    if (__cache[src]) apply(__cache[src]);
    else fetch(src).then(r => r.text()).then(t => { __cache[src] = t; apply(t); }).catch(() => {});
    return () => { alive = false; };
  }, [src]);
  return <span ref={ref} className={"pkw " + className} style={style} aria-hidden="true" />;
}

export function Btn({
  variant = "secondary",
  cap,
  sub,
  onClick,
  disabled,
  children,
  style,
  type = "button",
  ariaLabel,
  title,
}) {
  const cls = variant === "grad" ? "primary" : variant;
  return (
    <button
      type={type}
      className={"btn " + cls}
      onClick={disabled ? undefined : onClick}
      disabled={!!disabled}
      style={style}
      aria-label={ariaLabel}
      title={title}
    >
      <span className="lab">{children}{sub ? <small>{sub}</small> : null}</span>
      {cap ? <span className="cap">{cap}</span> : null}
    </button>
  );
}

export const Toggle = ({ on, onClick, label, disabled }) => (
  <button
    type="button"
    className={"toggle" + (on ? " on" : "")}
    role="switch"
    aria-checked={!!on}
    aria-label={label || "Toggle setting"}
    disabled={!!disabled}
    onClick={disabled ? undefined : onClick}
  >
    <span className="toggle-track" aria-hidden="true"><span className="toggle-knob" /></span>
  </button>
);

export const Head = ({ t, s }) => (
  <header className="step-head">
    <h1 className="mtitle">{t}</h1>
    {s ? <p className="msub">{s}</p> : null}
  </header>
);

export function ErrorDetails({ text }) {
  if (!text) return null;
  return (
    <details className="tech-details">
      <summary>Show error details</summary>
      <p>{String(text)}</p>
    </details>
  );
}

export function WaitingIndicator({ label }) {
  return (
    <div className="waiting" role="status" aria-live="polite">
      <span className="activity-mark" aria-hidden="true" />
      <span>{label}</span>
    </div>
  );
}

export function ExternalLink({ href, className, children }) {
  const handleClick = (e) => {
    if (openExternalURL(href)) e.preventDefault();
  };
  return (
    <a className={className} href={href} target="_blank" rel="noreferrer" onClick={handleClick}>
      {children}
    </a>
  );
}

export function AppShell({ title, status, appClass, children }) {
  return (
    <div className={"app " + (appClass || "")}>
      <a className="skip" href="#main-content">Skip to main content</a>
      <header className="topbar">
        <div className="topbar-in">
          <span className="brand">
            <PK src={HEAD} className="brand-mark" />
            <span className="brand-name">PeacockOS</span>
          </span>
          <span className="topbar-title">{title}</span>
        </div>
      </header>
      <main className="stage" id="main-content" tabIndex={-1}>{children}</main>
      <footer className="sbar" aria-label="Application status"><div className="sbar-in">{status}</div></footer>
    </div>
  );
}
