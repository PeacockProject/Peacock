import test from "node:test";
import assert from "node:assert/strict";
import { forwardingActive, hasReviewedDisk, installNetworkState } from "./installFlow.js";

test("review survives disk reordering but rejects missing or relabeled targets", () => {
  const disks = [{ id: "a" }, { id: "b", label: "SD (64 GB)" }];
  assert.ok(hasReviewedDisk(disks, "b", "SD (64 GB)"));
  assert.ok(hasReviewedDisk(disks.reverse(), "a", "a"));
  assert.ok(!hasReviewedDisk(disks, "b", "SD (32 GB)"));
  assert.ok(!hasReviewedDisk(disks, "c", "SD (64 GB)"));
  assert.ok(!hasReviewedDisk([], "", ""));
});

test("desktop forwarding makes the phone network optional", () => {
  const st = installNetworkState({ connected: false }, true);
  assert.equal(st.kind, "forwarding");
  assert.equal(st.badge, "Desktop internet");
  assert.match(st.facts, /Desktop internet forwarding/);
  assert.equal(st.canUseWifi, true);
});

test("Wi-Fi remains the primary connected state", () => {
  const st = installNetworkState({ connected: true, ssid: "Home" }, true);
  assert.equal(st.kind, "wifi");
  assert.equal(st.facts, "Connected to Home");
  assert.equal(st.canUseWifi, false);
});

test("without forwarding the wizard still shows the offline network step", () => {
  const st = installNetworkState({ connected: false }, false);
  assert.equal(st.kind, "offline");
  assert.equal(st.badge, "Not connected");
  assert.equal(st.facts, "Not connected yet");
  assert.equal(st.canUseWifi, true);
});

test("forwardingActive only accepts an active status object", () => {
  assert.equal(forwardingActive(null), false);
  assert.equal(forwardingActive({}), false);
  assert.equal(forwardingActive({ active: false }), false);
  assert.equal(forwardingActive({ active: true }), true);
});
