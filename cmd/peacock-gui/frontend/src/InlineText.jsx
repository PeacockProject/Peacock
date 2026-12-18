/* InlineText.jsx: tiny renderer that turns `backtick` spans into <code>. */
import React from "react";

export default function InlineText({ text }) {
  const raw = String(text || "");
  const parts = raw.split(/(`[^`]+`)/g);
  return (
    <React.Fragment>
      {parts.map((part, i) => {
        if (part.length > 1 && part.startsWith("`") && part.endsWith("`")) {
          return <code key={i}>{part.slice(1, -1)}</code>;
        }
        return <React.Fragment key={i}>{part}</React.Fragment>;
      })}
    </React.Fragment>
  );
}
