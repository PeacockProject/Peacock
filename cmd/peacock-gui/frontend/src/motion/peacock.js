import { chooseSquare, mark, stamp, winningLine } from "./ticTacToe.js";
import actions from "./waddleActions.json" with { type: "json" };

export const { clips, fps } = actions;
export const blendFrames = fps * .15;
const choices = ["Spin Start", "Turn", "Peek", "TTT Invite", "RPS Invite", "Phone Out", "Doze"];

const reactions = ["Phone Meh", "Phone Laugh", "Phone Cringe", "Phone Depressed"];

// Only the repeating turn holds each authored pose for 100 ms.
const spinRate = 10;

export function playbackRate(state) {
  return state.name === "Spin" ? spinRate : fps;
}

function play(name, cycles = 1) {
  return { name, frames: cycles * clips[name] };
}

export const moves = ["Rock", "Paper", "Scissors"];
export const revealFrame = 24;

function rest(last, random) {
  return { ...play("Idle", 1 + Math.floor(random() * 4)), last };
}

export function respond(state, move, random = Math.random) {
  if (state.name === "TTT Wait") {
    if (move === null) return rest("TTT Invite", random);
    if (state.draw) return move === "again" ? advance(play("TTT Invite")) : state;
    if (!Number.isInteger(move) || state.board[move] !== null) return state;
    const board = mark(state.board, move, "X");
    if (winningLine(board)) return { ...play("TTT Lose"), board };
    if (!board.includes(null)) return { ...state, board, draw: true };
    return { ...play("TTT Move"), board, pending: chooseSquare(board, random) };
  }
  if (state.name !== "RPS Wait") return state;
  if (move === null) return rest("RPS Invite", random);
  if (!moves.includes(move)) return state;
  const bird = moves[Math.floor(random() * moves.length)];
  return { ...play("RPS Throw"), move, bird };
}

export function result({ move, bird }) {
  if (move === bird) return "Tie";
  return (moves.indexOf(move) + 1) % 3 === moves.indexOf(bird) ? "Waddle wins" : "You win";
}

export function enter(distance, width) {
  // Two planted steps move the bird about a quarter of the frame width.
  return play("Waddle", Math.max(1, Math.round(distance / (width * .25))));
}

// Preserve the current location during the turn, including mid-walk and at the wall.
// Fractions keep the exit destination offscreen even if the window is resized.
export function leave(state, frame, distance, edge, width) {
  const x = position(state, frame, distance, edge, width);
  const walk = { ...enter(distance - x + .15 * width, width), facingRight: true, exitFrom: x / distance };
  const yaw = pose(state, frame).yaw;
  if (yaw >= actions.heading.at(-1) - .01) return walk;
  return { ...play("Turn"), exitFrom: walk.exitFrom, initialYaw: yaw, walk };
}

export function pose(state, frame) {
  const count = clips[state.name];
  const phase = (state.name === "Spin" ? Math.floor(frame) : frame) % count;
  const sample = state.reverse ? Math.max(0, count - 1 - phase) : phase;
  const headings = actions.heading;
  let yaw = state.facingRight || state.name === "Bonk" ? headings.at(-1) : 0;
  if (state.name === "Turn") {
    const i = Math.min(headings.length - 1, Math.floor(sample));
    yaw = headings[i] + ((headings[i + 1] ?? headings[i]) - headings[i]) * (sample - i);
    if (state.initialYaw) yaw += state.initialYaw * (1 - yaw / headings.at(-1));
  }
  return { yaw, time: sample / fps };
}

export function advance(state, random = Math.random, edge, width) {
  if (state.exitFrom !== undefined) return state.walk ?? null;
  if (state.facingRight) return play("Bonk");
  switch (state.name) {
    case "Idle": {
      const available = choices.filter(name => name !== state.last);
      return play(available[Math.floor(random() * available.length)]);
    }
    case "TTT Invite": return { ...play("TTT Wait"), board: Array(9).fill(null) };
    case "TTT Wait": return state;
    case "TTT Move": {
      const { board } = stamp(state, state.frames);
      return { ...play(winningLine(board) ? "TTT Win" : "TTT Wait"), board };
    }
    case "TTT Win":
    case "TTT Lose": return rest("TTT Invite", random);
    case "RPS Invite": return play("RPS Wait");
    case "RPS Wait": return state;
    case "RPS Throw": {
      const outcome = result(state);
      if (outcome === "Tie") return { ...play("RPS Wait"), rematch: true };
      return { ...play(outcome === "Waddle wins" ? "RPS Win" : "RPS Lose"), move: state.move, bird: state.bird };
    }
    case "RPS Win":
    case "RPS Lose": return rest("RPS Invite", random);
    case "Phone Out":
      return { ...play("Phone Swipe"), remaining: 1 + Math.floor(random() * 15) };
    case "Phone Swipe": {
      const reaction = reactions[Math.floor(random() * reactions.length)];
      return { ...play(reaction), remaining: state.remaining - 1 };
    }
    case "Phone Meh":
    case "Phone Laugh":
    case "Phone Cringe":
    case "Phone Depressed":
      return state.remaining ? { ...play("Phone Swipe"), remaining: state.remaining } : play("Phone Away");
    case "Phone Away": return rest("Phone Out", random);
    case "Spin Start": return play("Spin", 1 + Math.floor(random() * 10));
    case "Spin": return play("Spin End");
    case "Turn":
      return state.reverse
        ? { ...enter(edge, width), returning: true }
        : { ...enter(edge, width), facingRight: true };
    case "Bonk": return { ...play("Turn"), reverse: true };
    default: {
      const last = state.returning ? "Turn" : state.name === "Spin End" ? "Spin Start" : state.name;
      return rest(last, random);
    }
  }
}

// Ease just the ends of a trip. Intermediate steps keep a constant speed.
function travel(frame, duration) {
  const ramp = Math.min(blendFrames, duration / 2);
  const speed = 1 / (duration - ramp);
  if (frame < ramp) return speed * frame ** 2 / (2 * ramp);
  if (frame > duration - ramp) return 1 - speed * (duration - frame) ** 2 / (2 * ramp);
  return speed * (frame - ramp / 2);
}

export function position(state, frame, distance, edge, width) {
  const progress = travel(frame, state.frames);
  if (state.exitFrom !== undefined) {
    const start = state.exitFrom * distance;
    return state.name === "Turn" ? start : start + (distance + .15 * width - start) * progress;
  }
  // Back up enough to clear the fan as the bird turns away from the wall.
  const clearance = Math.min(edge, width * .16);
  if (state.facingRight) return edge * progress;
  if (state.name === "Waddle") return (state.returning ? edge - clearance : distance) * (1 - progress);
  if (state.name === "Bonk") return edge;
  if (state.reverse) return edge - clearance * travel(Math.min(frame, state.frames / 2), state.frames / 2);
  return 0;
}
