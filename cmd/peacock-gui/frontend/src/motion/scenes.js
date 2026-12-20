// Each action begins where the previous one settled. Installation is the
// exception: each sixth of the reported progress delivers another package.
export function storyFrame(film, stage, percent) {
  const action = film.markers.find((m) => m.cm === stage) ?? film.markers[0];
  const progress = Math.min(100, Math.max(0, Number(percent) || 0));
  const frame = action.cm === "install" ? action.tm + 16 + progress * 1.8 : action.tm + action.dr - 1;
  return { start: action.tm, frame };
}

export function storyPlayer(animation, film) {
  const reduce = window.matchMedia("(prefers-reduced-motion: reduce)");
  let frame = 0;
  let target = 0;
  let current;
  // Some devices go straight to ADB or fastboot without an MTP event.
  const contact = storyFrame(film, "mtp");
  let afterContact;
  let request;
  let lastTime;

  function advance(now) {
    const elapsed = Math.max(0, Math.min(50, now - lastTime));
    lastTime = now;
    const speed = Math.max(film.fr, Math.abs(target - frame) / 0.5);
    frame += Math.sign(target - frame) * Math.min(Math.abs(target - frame), (speed * elapsed) / 1000);
    animation.goToAndStop(frame, true);
    if (frame === target && afterContact) {
      frame = afterContact.start;
      target = afterContact.frame;
      afterContact = null;
    }
    if (frame !== target) request = requestAnimationFrame(advance);
  }

  function sync() {
    cancelAnimationFrame(request);
    if (document.hidden) return;
    if (reduce.matches) {
      target = afterContact?.frame ?? target;
      afterContact = null;
      frame = target;
    }
    lastTime = performance.now();
    advance(lastTime);
  }

  reduce.addEventListener("change", sync);
  document.addEventListener("visibilitychange", sync);
  return {
    resetDelay() {
      if (current === "done") return 30000;
      return current ? 1500 : 0;
    },
    move(stage, percent) {
      const next = storyFrame(film, stage, percent);
      if (current === stage && target === next.frame) return;
      // Enter skipped or retried steps directly. Never play through an
      // unreported success or a reboot just to get to the next marker.
      const connecting = current === "none" || afterContact || (current === "mtp" && frame < contact.frame);
      if (connecting && next.start > contact.frame + 1 && !["attention", "oobe"].includes(stage)) {
        frame = Math.max(frame, contact.start);
        target = contact.frame;
        afterContact = next;
        current = stage;
        sync();
        return;
      }
      afterContact = null;
      if (stage !== current && (next.start !== target + 1 || stage === "attention")) {
        frame = next.start;
      }
      current = stage;
      target = next.frame;
      sync();
    },
    destroy() {
      cancelAnimationFrame(request);
      reduce.removeEventListener("change", sync);
      document.removeEventListener("visibilitychange", sync);
      animation.destroy();
    },
  };
}
