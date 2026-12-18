/* App.jsx: top-level for peacock-installer.
 *
 * The installer is single-purpose: it boots straight into the install
 * wizard. It shares InstallFlow, Run, shared atoms, and app.css with
 * peacock-builder through symlinks. The API is injected from this binary's
 * bindings because a bare `./api.js` import inside InstallFlow resolves to
 * the builder's api. */
import React from "react";
import InstallFlow from "./InstallFlow.jsx";
import * as api from "./api.js";

export default function App() {
  // onHome resets the wizard so an operator can run it again against
  // another disk without restarting the binary.
  const [iteration, setIteration] = React.useState(0);
  const onHome = React.useCallback(() => setIteration(n => n + 1), []);
  return (
    <div className="viewwrap">
      <InstallFlow key={"i-" + iteration} onHome={onHome} appClass="" api={api} />
    </div>
  );
}
