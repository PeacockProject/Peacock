/* util.js: small formatting + encoding helpers shared by hub components. */

export function errText(e) {
  if (e == null) return "Unknown error";
  if (typeof e === "string") return e;
  if (typeof e.message === "string" && e.message) return e.message;
  try { return JSON.stringify(e); } catch (_err) { return String(e); }
}

export function fmtBytes(n) {
  const v = Number(n) || 0;
  if (v < 1024) return `${v} B`;
  if (v < 1024 * 1024) return `${(v / 1024).toFixed(1)} KB`;
  if (v < 1024 * 1024 * 1024) return `${(v / (1024 * 1024)).toFixed(1)} MB`;
  return `${(v / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

/* fmtClock formats an epoch-seconds timestamp for display; returns "" if unset. */
export function fmtClock(epoch) {
  const secs = Number(epoch) || 0;
  if (secs <= 0) return "";
  const d = new Date(secs * 1000);
  if (Number.isNaN(d.getTime())) return "";
  try {
    return d.toLocaleString(undefined, {
      year: "numeric", month: "short", day: "2-digit",
      hour: "2-digit", minute: "2-digit",
    });
  } catch (_err) {
    return d.toISOString();
  }
}

/* fmtLogTime renders a log row timestamp (epoch seconds or ms). */
export function fmtLogTime(ts) {
  const n = Number(ts) || 0;
  if (n <= 0) return "";
  const d = new Date(n > 1e12 ? n : n * 1000);
  if (Number.isNaN(d.getTime())) return "";
  const hh = String(d.getHours()).padStart(2, "0");
  const mm = String(d.getMinutes()).padStart(2, "0");
  const ss = String(d.getSeconds()).padStart(2, "0");
  return `${hh}:${mm}:${ss}`;
}

/* ---- base64 helpers (terminal stream is base64 for binary safety) ---- */

export function b64Encode(str) {
  const bytes = new TextEncoder().encode(String(str));
  let bin = "";
  const chunk = 0x8000;
  for (let i = 0; i < bytes.length; i += chunk) {
    bin += String.fromCharCode.apply(null, bytes.subarray(i, i + chunk));
  }
  return btoa(bin);
}

export function b64Decode(b64) {
  const bin = atob(String(b64 || ""));
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

export function mergeLogLines(existing, incoming) {
  if (!incoming || incoming.length === 0) return existing || [];
  const seen = new Set((existing || []).map((l) => l.seq));
  const merged = (existing || []).slice();
  for (const line of incoming) {
    if (line && line.seq != null && seen.has(line.seq)) continue;
    if (line && line.seq != null) seen.add(line.seq);
    merged.push(line);
  }
  merged.sort((a, b) => (Number(a.seq) || 0) - (Number(b.seq) || 0));
  return merged;
}
