import test from "node:test";
import assert from "node:assert/strict";

import { openExternalURL } from "./externalLink.js";

test("openExternalURL hands http links to the Wails runtime", () => {
  const opened = [];
  const runtime = { BrowserOpenURL: (url) => opened.push(url) };

  assert.equal(openExternalURL("https://wiki.peacockos.org", runtime), true);
  assert.deepEqual(opened, ["https://wiki.peacockos.org"]);
});

test("openExternalURL rejects non-http schemes and empty values", () => {
  let called = false;
  const runtime = { BrowserOpenURL: () => { called = true; } };

  for (const url of ["javascript:alert(1)", "file:///etc/passwd", "data:text/html,x", "", null, undefined]) {
    assert.equal(openExternalURL(url, runtime), false);
  }
  assert.equal(called, false);
});

test("openExternalURL leaves plain browser previews to the anchor", () => {
  assert.equal(openExternalURL("https://wiki.peacockos.org", null), false);
  assert.equal(openExternalURL("https://wiki.peacockos.org", {}), false);
});

test("openExternalURL treats a failing runtime call as not handled", () => {
  const runtime = { BrowserOpenURL: () => { throw new Error("bridge unavailable"); } };
  assert.equal(openExternalURL("https://wiki.peacockos.org", runtime), false);
});
