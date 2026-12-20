/* installFlow.js: network/forwarding state for the PeacockOS install wizard. */

export function hasReviewedDisk(targets, disk, label) {
  return !!disk && targets.some(t => t.id === disk && (t.label || t.id) === label);
}

export function forwardingActive(proxy) {
  return !!(proxy && proxy.active);
}

export function installNetworkState(net, forwarding) {
  const ssid = net && net.ssid ? net.ssid : "";
  if (net && net.connected) {
    return {
      kind: "wifi",
      badge: "Connected",
      detail: `Connected to ${ssid || "Wi-Fi"}.`,
      facts: `Connected${ssid ? ` to ${ssid}` : ""}`,
      canUseWifi: false,
    };
  }
  if (forwarding) {
    return {
      kind: "forwarding",
      badge: "Desktop internet",
      detail: "Downloads use this computer's internet connection. Wi-Fi is optional.",
      facts: "Desktop internet forwarding",
      canUseWifi: true,
    };
  }
  return {
    kind: "offline",
    badge: "Not connected",
    detail: "PeacockOS needs internet access to download packages. Connect to Wi-Fi or continue if the phone is already online another way.",
    facts: "Not connected yet",
    canUseWifi: true,
  };
}
