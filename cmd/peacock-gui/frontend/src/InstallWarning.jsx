import React from "react";
import InlineText from "./InlineText.jsx";

export function InstallWarning({ unlock = false }) {
  return (
    <p className="erase-warning">
      Peacock OS is for development only. It’s far from ready for everyday use
      and comes with no warranty.{" "}
      {unlock && "Unlocking the bootloader erases all phone data. "}
      Flashing can leave your phone unable to boot. Back up your files first.
    </p>
  );
}

export function UnlockGuide({ guide }) {
  return (
    <>
      <InstallWarning unlock />
      <details>
        <summary className="btn secondary">Show unlock instructions</summary>
        <p className="prose">{guide.blurb}</p>
        <ol className="steps">
          {guide.steps.map((step, i) => (
            <li key={i}>
              <span className="step-n">{i + 1}</span>
              <span><InlineText text={step} /></span>
            </li>
          ))}
        </ol>
      </details>
    </>
  );
}
