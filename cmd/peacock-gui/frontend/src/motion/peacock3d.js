import { stamp } from "./ticTacToe.js";
import {
  LinearFilter, MeshBasicMaterial, Sprite, SpriteMaterial, SRGBColorSpace, TextureLoader,
  OrthographicCamera, Scene, Vector3, WebGLRenderer,
} from "three";
import { GLTFLoader } from "three/addons/loaders/GLTFLoader.js";
import { petPose } from "./petpet.js";
import handUrl from "./petpet.png";
import modelUrl from "./waddle.glb?url";
import { advance, clips, enter, leave, playbackRate, position, respond, revealFrame } from "./peacock.js";
import { createPlayback } from "./peacockPlayback.js";

export async function mount(stage, signal, onRound = () => {}) {
  const canvas = document.createElement("canvas");
  const context = canvas.getContext("webgl2", { alpha: true, antialias: true });
  if (!context) throw new Error("WebGL 2 is unavailable");
  const response = await fetch(modelUrl, { signal });
  if (!response.ok) throw new Error("Failed to load Waddle");
  const model = await new GLTFLoader().parseAsync(await response.arrayBuffer(), "");
  if (signal.aborted) return;

  const renderer = new WebGLRenderer({ canvas, context, alpha: true });
  const scene = new Scene();
  const bird = model.scene;
  scene.add(bird);
  bird.traverse(mesh => {
    if (!mesh.isMesh) return;
    const material = mesh.material;
    mesh.material = new MeshBasicMaterial({ color: material.emissive, side: material.side });
    material.dispose();
    mesh.frustumCulled = false;
  });
  const playback = createPlayback(model);
  const head = bird.getObjectByName("Head");
  const texture = new TextureLoader().load(handUrl);
  texture.colorSpace = SRGBColorSpace;
  // Sample between pixel centers so linear filtering cannot pick up the next wrist.
  const frameWidth = 107;
  const sheetWidth = frameWidth * 5;
  texture.repeat.x = (frameWidth - 1) / sheetWidth;
  texture.generateMipmaps = false;
  texture.minFilter = LinearFilter;
  const hand = new Sprite(new SpriteMaterial({ map: texture, depthTest: false, depthWrite: false }));
  hand.scale.set(1.9, 1.9 * 112 / frameWidth, 1);
  hand.renderOrder = 1;
  hand.visible = false;
  scene.add(hand);
  let petElapsed = null;

  // Match the Blender camera. Extend the projection to the window edge so the
  // bird can move in world space without translating or flipping the canvas.
  const camera = new OrthographicCamera(-3.2, 3.2, 8 / 3, -8 / 3, .1, 50);
  camera.position.set(-5, 6.5, 14);
  camera.lookAt(.1, 2.12, 0);
  const right = new Vector3(1, 0, 0).applyQuaternion(camera.quaternion);
  const motion = window.matchMedia("(prefers-reduced-motion: reduce)");
  let onExit;
  let width, distance, edge, state, request, last, frame = 0;

  function resize() {
    const rect = stage.getBoundingClientRect();
    if (!rect.height) return;
    width = rect.height * 1.2;
    const left = (rect.width - width) / 2;
    distance = document.documentElement.clientWidth - rect.left - left;
    edge = Math.max(0, distance - width * .8);
    camera.right = camera.left + 6.4 * distance / width;
    camera.updateProjectionMatrix();
    renderer.setPixelRatio(Math.min(2, window.devicePixelRatio));
    renderer.setSize(distance, rect.height);
    canvas.style.left = left + "px";
    if (!state) state = enter(distance, width);
    draw();
  }

  function choose(move) {
    const next = respond(state, move);
    if (next === state) return;
    state = next;
    frame = 0;
    draw();
  }

  // Only notify React when the prompt, count or reveal changes.
  let shown, beat;
  function draw() {
    const count = state.name === "RPS Throw" && frame < revealFrame ? 3 - Math.floor(frame / 8) : 0;
    if (state !== shown || count !== beat) {
      shown = state;
      beat = count;
      onRound(state.name === "RPS Wait" || state.move || state.board ? { state, count, choose } : null);
    }
    playback.sample(state, frame, motion.matches);
    bird.position.copy(right).multiplyScalar(position(state, frame, distance, edge, width) * 6.4 / width);
    bird.scale.setScalar(1);
    hand.visible = petElapsed !== null;
    if (hand.visible) {
      const { tile, squeeze } = petPose(petElapsed, motion.matches);
      // Anchor the hand before compression so the GIF supplies the downward motion.
      head.localToWorld(hand.position.set(-.12, 0, .14));
      hand.position.y += .38;
      texture.offset.x = (tile * frameWidth + .5) / sheetWidth;
      bird.scale.set(1 + .1 * squeeze, 1 - .22 * squeeze, 1 + .1 * squeeze);
    }
    renderer.render(scene, camera);
  }

  function tick(now) {
    if (!state || now - last < 1000 / 60 - 1) {
      request = requestAnimationFrame(tick);
      return;
    }
    const delta = Math.min(now - last, 100);
    last = now;
    if (petElapsed !== null) {
      petElapsed += delta;
      if (!petPose(petElapsed, motion.matches)) petElapsed = null;
    } else {
      const rate = playbackRate(state);
      frame += delta * rate / 1000;
      state = stamp(state, frame);
      if (frame >= state.frames) {
        const remainingSeconds = (frame - state.frames) / rate;
        const next = advance(state, Math.random, edge, width);
        if (!next) {
          canvas.hidden = true;
          onExit();
          return;
        }
        state = next;
        frame = remainingSeconds * playbackRate(state);
      }
    }
    draw();
    if (!motion.matches || petElapsed !== null) request = requestAnimationFrame(tick);
  }

  function pet(event) {
    if (!state || onExit || context.isContextLost()) return;
    if (event.type === "keydown") {
      if (event.repeat || (event.key !== "Enter" && event.key !== " ")) return;
      event.preventDefault();
    } else if (event.detail) {
      // The canvas spans the entire walk. Test just the clicked pixel, including
      // the current skinned pose, so tapping empty space does nothing.
      const rect = canvas.getBoundingClientRect();
      const x = Math.floor((event.clientX - rect.left) * canvas.width / rect.width);
      const y = canvas.height - 1 - Math.floor((event.clientY - rect.top) * canvas.height / rect.height);
      const pixel = new Uint8Array(4);
      renderer.render(scene, camera);
      context.readPixels(x, y, 1, 1, context.RGBA, context.UNSIGNED_BYTE, pixel);
      if (!pixel[3]) return;
    }
    cancelAnimationFrame(request);
    petElapsed = 0;
    last = performance.now();
    draw();
    request = requestAnimationFrame(tick);
  }

  function sync() {
    cancelAnimationFrame(request);
    if (document.hidden || context.isContextLost()) return;
    if (motion.matches) {
      if (onExit) return onExit();
      petElapsed = null;
      state = { name: "Idle", frames: clips.Idle };
      frame = 0;
    }
    resize();
    last = performance.now();
    if (!motion.matches) request = requestAnimationFrame(tick);
  }

  const observer = new ResizeObserver(resize);
  signal.addEventListener("abort", () => {
    cancelAnimationFrame(request);
    observer.disconnect();
    playback.dispose();
    texture.dispose();
    hand.material.dispose();
    bird.traverse(mesh => {
      if (!mesh.isMesh) return;
      mesh.geometry.dispose();
      mesh.material.dispose();
      mesh.skeleton?.dispose();
    });
    renderer.dispose();
    canvas.remove();
  }, { once: true });
  canvas.tabIndex = 0;
  canvas.setAttribute("role", "button");
  canvas.setAttribute("aria-label", "Pet Waddle");
  canvas.style.pointerEvents = "auto";
  canvas.style.touchAction = "manipulation";
  canvas.addEventListener("click", pet, { signal });
  canvas.addEventListener("keydown", pet, { signal });
  stage.append(canvas);
  observer.observe(stage);
  window.addEventListener("resize", resize, { signal });
  motion.addEventListener("change", sync, { signal });
  document.addEventListener("visibilitychange", sync, { signal });
  canvas.addEventListener("webglcontextlost", sync, { signal });
  canvas.addEventListener("webglcontextrestored", sync, { signal });
  sync();

  return done => {
    if (onExit || signal.aborted) return;
    if (!state || motion.matches || context.isContextLost()) return done();
    onExit = done;
    petElapsed = null;
    state = leave(state, frame, distance, edge, width);
    frame = 0;
    canvas.tabIndex = -1;
    canvas.style.pointerEvents = "none";
    draw();
  };
}
