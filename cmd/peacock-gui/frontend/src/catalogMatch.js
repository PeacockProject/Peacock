/* catalogMatch.js: client-side helpers for locating a DeviceState inside
 * the signed genmirror catalog. The watcher already sets matchedPort when it
 * can, but the UI also re-resolves by codename/product so cards stay correct
 * while a catalog refresh lands. */

function hasToken(list, needle) {
  if (!needle) return false;
  const n = String(needle).toLowerCase();
  for (const item of list || []) {
    if (String(item || "").toLowerCase() === n) return true;
  }
  return false;
}

export function findCatalogDevice(device, catalogDevices) {
  const list = Array.isArray(catalogDevices) ? catalogDevices : [];
  if (!device || list.length === 0) return null;

  const port = String(
    device.matchedPort ||
    (device.prp && device.prp.port) ||
    ""
  ).trim().toLowerCase();
  if (port) {
    const byPort = list.find((d) => String(d.port || "").toLowerCase() === port);
    if (byPort) return byPort;
  }

  const candidates = [];
  if (device.codename) candidates.push(device.codename);
  if (device.fastboot && device.fastboot.product) candidates.push(device.fastboot.product);
  if (device.prp && device.prp.codename) candidates.push(device.prp.codename);
  for (const c of candidates) {
    const key = String(c || "").trim().toLowerCase();
    if (!key) continue;
    const hit = list.find((d) => (
      String(d.port || "").toLowerCase() === key ||
      hasToken(d.codenames, key) ||
      hasToken(d.aliases, key)
    ));
    if (hit) return hit;
  }
  return null;
}

export function matchedCodename(device) {
  const st = device || {};
  return st.codename ||
    (st.fastboot && st.fastboot.product) ||
    (st.prp && (st.prp.codename || st.prp.port)) ||
    st.model ||
    (st.mtp && st.mtp.product) ||
    "";
}

/* MinKernel reports the same product string across models. QCOM uses
 * "MinKernel"; shipped MTK images answer the product typo "MimKermel23", and
 * raw bootloader output can carry an "OKAY" prefix. Match these exactly like
 * the Go helpers in internal/minkernel. */
function normalizeProductToken(raw) {
  let p = String(raw || "").trim().toLowerCase();
  if (p.startsWith("okay")) p = p.slice(4);
  return p;
}

export function isMinkernelProduct(raw) {
  const p = normalizeProductToken(raw);
  return p === "minkernel" || p === "mimkermel23";
}

export function productMatches(require, actual) {
  const req = normalizeProductToken(require);
  if (!req) return true;
  const act = normalizeProductToken(actual);
  if (!act) return false;
  if (isMinkernelProduct(req) && isMinkernelProduct(act)) return true;
  return act === req || act.startsWith(req);
}

export const DOCS_URL = "https://wiki.peacockos.org/recovery";
