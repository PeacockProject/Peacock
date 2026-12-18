/* App.jsx: top-level mount.
 *
 * The device hub is the whole app: it watches the phone over MTP, ADB,
 * fastboot and PRP and switches cards automatically as the phone changes
 * mode. */
import React from "react";
import DeviceHub from "./DeviceHub.jsx";

export default function App() {
  return (
    <div className="viewwrap">
      <DeviceHub key="hub" appClass="" />
    </div>
  );
}
