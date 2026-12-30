import { AnimationMixer, LoopOnce } from "three";
import { blendFrames, clips, fps, playbackRate, pose } from "./peacock.js";

// Blender exports samples 0..N-1. Supply the pose at N so Three interpolates
// through the final interval, including the last 18 degrees of each spin.
function connect(clip, next) {
  const duration = clips[clip.name] / fps;
  const targets = new Map(next.tracks.map(track => [track.name, track]));
  const result = clip.clone();
  for (const track of result.tracks) {
    const target = targets.get(track.name);
    if (!target) continue;
    const size = track.getValueSize();
    track.times = Float32Array.of(...track.times, duration);
    track.values = Float32Array.of(...track.values, ...target.values.subarray(0, size));
  }
  result.duration = duration;
  return result;
}

export function createPlayback(model) {
  const mixer = new AnimationMixer(model.scene);
  const clipsByName = new Map(model.animations.map(clip => [clip.name, clip]));
  const joins = { Idle: "Idle", Waddle: "Waddle", Spin: "Spin", "Spin Start": "Spin", "RPS Wait": "RPS Wait", "TTT Wait": "TTT Wait" };
  const actions = new Map(model.animations.map(clip => {
    const target = clipsByName.get(joins[clip.name]);
    const action = mixer.clipAction(target ? connect(clip, target) : clip);
    return [clip.name, action.setLoop(LoopOnce, 1)];
  }));
  let active, outgoing, reversed;

  function sample(state, frame, immediate = false) {
    const next = actions.get(state.name);
    if (next !== active || immediate) {
      outgoing?.stop();
      // The spin phases already meet at matching poses and angular velocities.
      // A longer fade here would slow the rotation at each join.
      const spinJoin = state.name === "Spin" || state.name === "Spin End";
      if (immediate || spinJoin) active?.stop();
      outgoing = immediate || spinJoin ? null : active;
      // A player can interrupt the waiting loop at any point.
      if (outgoing && state.exitFrom === undefined && !outgoing.getClip().name.endsWith(" Wait")) {
        outgoing.time = reversed ? 0 : outgoing.getClip().duration;
      }
      active = next.reset().play();
      active.paused = true;
      reversed = state.reverse;
    }

    // Keep the fade at 150 ms even when the pose clock runs slower. Pausing the
    // tab or redrawing on resize must not advance the transition.
    const { time, yaw } = pose(state, frame);
    active.time = time;
    const t = outgoing ? Math.min(1, frame * fps / (playbackRate(state) * blendFrames)) : 1;
    const weight = t * t * (3 - 2 * t);
    active.setEffectiveWeight(weight);
    if (outgoing) {
      outgoing.setEffectiveWeight(1 - weight);
      if (t === 1) {
        outgoing.stop();
        outgoing = null;
      }
    }
    mixer.update(0);
    model.scene.rotation.y = yaw;
  }

  function dispose() {
    mixer.stopAllAction();
    mixer.uncacheRoot(model.scene);
  }

  return { sample, dispose };
}
