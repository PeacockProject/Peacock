/* installFlow.js: network/forwarding state for the PeacockOS install wizard. */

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
    detail: "No Wi-Fi connection yet. Connect to a network or skip this step if the phone is online another way.",
    facts: "Not connected yet",
    canUseWifi: true,
  };
}
