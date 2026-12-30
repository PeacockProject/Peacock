import { stamp, winningLine, chooseSquare } from "./motion/ticTacToe.js";
import { readFile } from "node:fs/promises";
import { GLTFLoader } from "three/addons/loaders/GLTFLoader.js";
import { createPlayback } from "./motion/peacockPlayback.js";
import { petPose } from "./motion/petpet.js";
import test from "node:test";
import assert from "node:assert/strict";
import { advance, clips, enter, fps, leave, playbackRate, position, pose, respond, moves } from "./motion/peacock.js";

async function loadModel() {
  const file = await readFile(new URL("./motion/waddle.glb", import.meta.url));
  return new GLTFLoader().parseAsync(file.buffer.slice(file.byteOffset, file.byteOffset + file.length), "");
}

test("the runtime model is skinned and contains all the Blender Actions", async () => {
  const model = await loadModel();
  assert.ok(model.scene.getObjectByProperty("isSkinnedMesh", true));
  assert.deepEqual(model.animations.map(a => a.name).sort(), Object.keys(clips).sort());
  for (const clip of model.animations) {
    assert.equal(Math.round(clip.duration * fps) + 1, clips[clip.name]);
    assert.ok(clip.tracks.some(track => track.name.endsWith(".quaternion")));
  }
  assert.ok(model.animations.some(a => a.tracks.some(t => t.name.endsWith(".morphTargetInfluences"))));
});

test("Waddle enters in whole cycles, then only the middle spin repeats", () => {
  const walk = enter(600, 240);
  assert.deepEqual(walk, { name: "Waddle", frames: 10 * clips.Waddle });
  const idle = advance(walk, () => 0);
  assert.deepEqual(idle, { name: "Idle", frames: clips.Idle, last: "Waddle" });
  const start = advance(idle, () => 0);
  assert.deepEqual(start, { name: "Spin Start", frames: clips["Spin Start"] });
  for (let i = 0; i < 10; i++) {
    const turns = i + 1;
    const spin = advance(start, () => (i + .5) / 10);
    assert.deepEqual(spin, { name: "Spin", frames: turns * clips.Spin });
    const end = advance(spin);
    assert.deepEqual(end, { name: "Spin End", frames: clips["Spin End"] });
    assert.deepEqual(advance(end, () => .999), { name: "Idle", frames: 4 * clips.Idle, last: "Spin Start" });
  }
});

test("Bonk reaches the wall, holds contact, turns back and returns home", () => {
  for (const width of [120, 270]) {
    const edge = width * 1.75;
    const next = state => advance(state, () => .2, edge, width);
    const at = (state, frame) => position(state, frame, 3 * width, edge, width);
    let state = next({ name: "Idle" });
    for (const name of ["Turn", "Waddle", "Bonk", "Turn", "Waddle"]) {
      assert.equal(state.name, name);
      if (name === "Bonk") assert.equal(at(state, 55), edge);
      const following = next(state);
      assert.equal(at(state, state.frames), at(following, 0));
      state = following;
    }
    assert.equal(state.name, "Idle");
    assert.equal(at(state, 0), 0);
    assert.equal(state.last, "Turn");
  }
});

test("quiet actions can play but never repeat immediately", () => {
  for (const [roll, name] of [[.4, "Peek"], [.9, "Doze"]]) {
    const action = advance({ name: "Idle" }, () => roll);
    assert.equal(action.name, name);
    const idle = advance(action);
    assert.equal(idle.name, "Idle");
    for (const choice of [.1, .5, .9]) assert.notEqual(advance(idle, () => choice).name, name);
  }
});

test("one walk cycle keeps its timing and inherits the heading from Turn", () => {
  const left = enter(480, 240);
  const turn = { name: "Turn", frames: clips.Turn };
  const right = advance(turn, Math.random, 480, 240);
  assert.equal(right.name, left.name);
  assert.equal(right.frames, left.frames);
  const heading = pose(turn, turn.frames - 1).yaw;
  assert.ok(heading > Math.PI / 2);
  for (let i = 0; i < left.frames; i++) {
    assert.equal(pose(left, i).time, pose(right, i).time);
    assert.equal(pose(left, i).yaw, 0);
    assert.equal(pose(right, i).yaw, heading);
  }
  const bonk = advance(right);
  assert.equal(pose(bonk, 45).yaw, heading);
  const reverse = advance(bonk);
  assert.equal(pose(reverse, 0).yaw, heading);
  assert.equal(pose(reverse, reverse.frames - 1).yaw, 0);
});

test("looping poses interpolate through the last frame without a pause or snap", async () => {
  const model = await loadModel();
  const player = createPlayback(model);
  for (const [name, bone] of [["Idle", "Head"], ["Waddle", "LegL"], ["RPS Wait", "Head"], ["TTT Wait", "Head"]]) {
    const sample = frame => {
      player.sample({ name }, frame, frame === 0);
      return model.scene.getObjectByName(bone).quaternion.clone();
    };
    const n = clips[name];
    const first = sample(0);
    const last = sample(n - 1);
    const middle = sample(n - .5);
    assert.ok(last.angleTo(first) > .0001, name);
    assert.ok(middle.angleTo(last.slerp(first, .5)) < .001, name);
    assert.ok(sample(n).angleTo(first) < .001, name);
  }
  player.dispose();
});

test("the outgoing pose blends away over 150 ms and reduced motion cuts directly to Idle", async () => {
  const model = await loadModel();
  const player = createPlayback(model);
  const chest = model.scene.getObjectByName("Chest");
  const walk = { name: "Waddle" }, idle = { name: "Idle" };
  player.sample(walk, 0);
  const start = chest.quaternion.clone();
  player.sample(walk, clips.Waddle - .25);
  player.sample(idle, 0);
  assert.ok(chest.quaternion.angleTo(start) < .001);
  player.sample(idle, fps * .075);
  const middle = chest.quaternion.clone();
  player.sample(idle, fps * .15);
  const end = chest.quaternion.clone();
  assert.ok(start.angleTo(end) > .1);
  assert.ok(middle.angleTo(start.slerp(end, .5)) < .001);
  player.sample(walk, 2);
  player.sample(idle, 0, true);
  assert.ok(chest.quaternion.angleTo(end) < .001);
  player.dispose();
});

test("only the middle spin holds poses for 100 ms", () => {
  for (const name of Object.keys(clips)) {
    const state = { name };
    if (name === "Spin") {
      assert.equal(playbackRate(state), 10);
      assert.equal(pose(state, .99).time, 0);
      assert.equal(pose(state, 1).time, 1 / fps);
    } else {
      assert.equal(playbackRate(state), fps);
      assert.equal(pose(state, .5).time, .5 / fps);
    }
  }
});

test("the stepped spin advances one pose at each loop and exit", async () => {
  const model = await loadModel();
  const player = createPlayback(model);
  const root = model.scene.getObjectByName("Root");
  const sample = (name, frame) => {
    player.sample({ name }, frame);
    return root.quaternion.clone();
  };
  const start = sample("Spin Start", clips["Spin Start"] - .5);
  const first = sample("Spin", 0);
  assert.ok(start.angleTo(first) > .1);
  const last = sample("Spin", clips.Spin - 1);
  assert.ok(last.angleTo(sample("Spin", clips.Spin - .01)) < .001);
  const step = 2 * Math.PI / clips.Spin;
  assert.ok(Math.abs(last.angleTo(sample("Spin", clips.Spin)) - step) < .001);
  const final = sample("Spin", 2 * clips.Spin - .5);
  const end = sample("Spin End", 0);
  assert.ok(Math.abs(final.angleTo(end) - step) < .001);
  assert.ok(end.angleTo(first) < .001);
  player.dispose();
});

test("the walk accelerates and settles without braking between cycles", () => {
  const state = enter(600, 240);
  const x = frame => position(state, frame, 600, 300, 240);
  const step = frame => x(frame) - x(frame + 1);
  assert.equal(x(0), 600);
  assert.equal(x(state.frames), 0);
  assert.ok(step(0) < step(1));
  assert.ok(step(state.frames - 1) < step(state.frames - 2));
  assert.ok(Math.abs(step(clips.Waddle - 1) - step(clips.Waddle)) < 1e-6);
});

test("a tap plays the five hand frames at 70 ms each for three pats", () => {
  for (let cycle = 0; cycle < 3; cycle++) {
    for (let tile = 0; tile < 5; tile++) {
      const start = cycle * 350 + tile * 70;
      assert.equal(petPose(start, false).tile, tile);
      assert.equal(petPose(start + 69, false).tile, tile);
    }
    assert.equal(petPose(cycle * 350 + 175, false).squeeze, 1);
  }
  assert.equal(petPose(0, false).squeeze, 0);
  assert.equal(petPose(1049, false).squeeze, 0);
  assert.equal(petPose(1050, false), null);
});

test("reduced motion gives a single still pat without squeezing", () => {
  for (const time of [0, 175, 349]) {
    assert.deepEqual(petPose(time, true), { tile: 0, squeeze: 0 });
  }
  assert.equal(petPose(350, true), null);
});

test("RPS waits for the player, accepts a decline and avoids immediate reinvites", () => {
  const invite = advance({ name: "Idle" }, () => .7);
  assert.equal(invite.name, "RPS Invite");
  const wait = advance(invite);
  assert.equal(wait.name, "RPS Wait");
  assert.equal(advance(wait), wait);
  const idle = respond(wait, null);
  assert.equal(idle.name, "Idle");
  assert.notEqual(advance(idle, () => .7).name, invite.name);
  assert.equal(respond(idle, "Rock"), idle);
});

test("all nine throws resolve from Waddle's perspective and ties offer another round", () => {
  for (const [i, move] of moves.entries()) {
    for (const [j, bird] of moves.entries()) {
      const turn = respond({ name: "RPS Wait" }, move, () => (j + .5) / 3);
      assert.equal(turn.name, "RPS Throw");
      assert.equal(turn.bird, bird);
      assert.equal(respond(turn, "Paper"), turn);
      const reaction = advance(turn);
      const expected = [
        ["RPS Wait", "RPS Win", "RPS Lose"],
        ["RPS Lose", "RPS Wait", "RPS Win"],
        ["RPS Win", "RPS Lose", "RPS Wait"],
      ];
      assert.equal(reaction.name, expected[i][j]);
      if (i === j) assert.ok(reaction.rematch);
      else assert.equal(advance(reaction).name, "Idle");
    }
  }
});

test("tic-tac-toe loops until a choice, rejects invalid moves and stamps O on the downbeat", () => {
  const invite = advance({ name: "Idle" }, () => .55);
  assert.equal(invite.name, "TTT Invite");
  const start = advance(invite);
  assert.equal(advance(start), start);
  assert.equal(respond(start, null).name, "Idle");
  for (const index of [-1, 9, "0", 1.5]) assert.equal(respond(start, index), start);
  const move = respond(start, 4, () => 0);
  assert.equal(move.name, "TTT Move");
  assert.equal(move.board[4], "X");
  assert.equal(respond(move, 2), move);
  assert.equal(stamp(move, 13.99), move);
  const placed = stamp(move, 14);
  assert.equal(placed.board[0], "O");
  assert.equal(stamp(placed, 15), placed);
  const next = advance(placed);
  assert.equal(respond(next, 4), next);
  assert.equal(respond(next, 0), next);
  assert.equal(respond(next, null).name, "Idle");
});

test("Waddle takes a win before blocking and otherwise blocks an immediate threat", () => {
  const board = ["X", "X", null, "O", "O", null, null, null, null];
  assert.equal(chooseSquare(board), 5);
  board[3] = null;
  assert.equal(chooseSquare(board), 2);
});

test("tic-tac-toe highlights either winner and allows a fresh board after a draw", () => {
  function game(moves) {
    let state = advance({ name: "TTT Invite" });
    for (const index of moves) {
      state = respond(state, index, () => 0);
      if (state.name === "TTT Move") state = advance(state);
    }
    return state;
  }
  const lose = game([0, 2, 4, 8]);
  assert.equal(lose.name, "TTT Lose");
  assert.deepEqual(winningLine(lose.board), [0, 4, 8]);
  const win = game([0, 2, 6, 5]);
  assert.equal(win.name, "TTT Win");
  assert.deepEqual(winningLine(win.board), [1, 4, 7]);
  for (const s of [win, lose]) assert.equal(advance(s).name, "Idle");
  const draw = game([0, 2, 4, 5, 7]);
  assert.ok(draw.draw);
  assert.equal(respond(draw, 0), draw);
  assert.deepEqual(respond(draw, "again").board, Array(9).fill(null));
});

test("phone sessions alternate one swipe and one reaction for up to 15 clips", () => {
  const out = advance({ name: "Idle" }, () => .8);
  assert.equal(out.name, "Phone Out");
  for (let count = 1; count <= 15; count++) {
    let state = advance(out, () => (count - .5) / 15);
    for (let i = 0; i < count; i++) {
      assert.equal(state.name, "Phone Swipe");
      state = advance(state, () => (i % 4 + .5) / 4);
      assert.equal(state.name, ["Phone Meh", "Phone Laugh", "Phone Cringe", "Phone Depressed"][i % 4]);
      state = advance(state);
    }
    assert.equal(state.name, "Phone Away");
    assert.equal(advance(state).last, "Phone Out");
  }
});

test("the phone stays stowed outside the scrolling sequence and its feed moves", async () => {
  const model = await loadModel();
  const player = createPlayback(model);
  const phone = model.scene.getObjectByName("Phone");
  const feed = model.scene.getObjectByName("Feed");
  for (const name of Object.keys(clips)) {
    for (const frame of [0, clips[name] - 1]) {
      player.sample({ name }, frame, true);
      const visible = name.startsWith("Phone ") && !(name === "Phone Out" && frame === 0)
        && !(name === "Phone Away" && frame > 0);
      assert.ok(visible ? phone.scale.x > .99 : phone.scale.x < .002, name);
    }
  }
  player.sample({ name: "Phone Swipe" }, 0, true);
  const first = feed.position.clone();
  player.sample({ name: "Phone Swipe" }, 8);
  assert.ok(first.distanceTo(feed.position) > .2);
  player.dispose();
});

test("setup completion exits to the right from games, phone, spin, and wall trips", () => {
  const distance = 660, width = 250, edge = 460;
  const at = (state, frame) => position(state, frame, distance, edge, width);
  const states = ["RPS Wait", "TTT Move", "Phone Laugh", "Spin", "Turn", "Bonk", "Idle"]
    .map(name => ({ name, frames: clips[name] }));
  states.push(enter(distance, width), { ...enter(edge, width), facingRight: true },
    { ...enter(edge, width), returning: true }, { name: "Turn", frames: clips.Turn, reverse: true });
  for (const state of states) {
    const t = state.frames / 2;
    let exit = leave(state, t, distance, edge, width);
    assert.ok(Math.abs(at(state, t) - at(exit, 0)) < .001);
    assert.ok(Math.abs(pose(exit, 0).yaw - pose(state, t).yaw) < .001);
    if (exit.name === "Turn") {
      const walk = advance(exit);
      assert.equal(at(exit, exit.frames), at(walk, 0));
      exit = walk;
    }
    assert.equal(exit.name, "Waddle");
    assert.ok(exit.facingRight);
    assert.ok(at(exit, exit.frames) > distance);
    assert.equal(advance(exit), null);
  }
});
