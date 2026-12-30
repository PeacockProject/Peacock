// The source GIF contains five distinct 107×112 frames at 70 ms each.
const frameMs = 70;
const pressure = [0, .58, 1, .64, 0];
const cycleMs = pressure.length * frameMs;

export function petPose(elapsed, reduced) {
  if (elapsed >= cycleMs * (reduced ? 1 : 3)) return null;
  if (reduced) return { tile: 0, squeeze: 0 };
  const phase = elapsed % cycleMs / frameMs;
  const tile = Math.floor(phase);
  // Interpolate between frame centers so the deepest squeeze lands mid-pat.
  const from = Math.floor(phase - .5);
  const t = phase - .5 - from;
  const a = pressure[from] ?? 0;
  const b = pressure[from + 1] ?? 0;
  return { tile, squeeze: a + (b - a) * t * t * (3 - 2 * t) };
}
