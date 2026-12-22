/* externalLink.js: open documentation links in the system browser.
 *
 * Wails webviews do not consistently handle target="_blank" anchors, so when
 * the desktop runtime is present we hand http(s) URLs to its BrowserOpenURL
 * bridge (xdg-open / open / ShellExecute). Plain browser previews keep the
 * anchor's normal new-tab behavior. */

export function openExternalURL(url, runtime) {
  const href = String(url || "").trim();
  if (!/^https?:\/\//i.test(href)) return false;

  const rt = runtime === undefined
    ? (typeof window !== "undefined" ? window.runtime : null)
    : runtime;
  if (!rt || typeof rt.BrowserOpenURL !== "function") return false;

  try {
    rt.BrowserOpenURL(href);
    return true;
  } catch (_err) {
    return false;
  }
}
