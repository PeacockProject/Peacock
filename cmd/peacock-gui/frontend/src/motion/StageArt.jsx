import React from "react";
import Peacock from "./Peacock.jsx";
import { DotLottie } from "@lottiefiles/dotlottie-web";
import wasm from "@lottiefiles/dotlottie-web/dotlottie-player.wasm?url";
import film from "./peacock-install.lottie?url";
import { FULL, HEAD, PK } from "../shared.jsx";

DotLottie.setWasmUrl(wasm);

export default function StageArt({ stage }) {
  const applying = stage === "oobe_desktop";
  const finished = stage === "oobe_ready" || stage === "success";
  const [present, setPresent] = React.useState(applying);
  const onExit = React.useCallback(() => setPresent(false), []);
  React.useEffect(() => {
    if (!finished) setPresent(applying);
  }, [applying, finished]);

  if (stage === "minkernel") {
    return (
      <div className="stage-art" data-scene={stage} aria-hidden="true">
        <div className="boot-phone"><PK src={HEAD} /></div>
      </div>
    );
  }
  return (
    <>
      <AnimatedStage stage={stage} />
      {(applying || (present && finished)) && <Peacock leaving={finished} onExit={onExit} />}
    </>
  );
}

function AnimatedStage({ stage }) {
  const canvas = React.useRef(null);
  const [player, setPlayer] = React.useState(null);
  const [reduced, setReduced] = React.useState(() => window.matchMedia("(prefers-reduced-motion: reduce)").matches);

  React.useEffect(() => {
    const media = window.matchMedia("(prefers-reduced-motion: reduce)");
    const sync = () => setReduced(media.matches);
    media.addEventListener("change", sync);
    const animation = new DotLottie({
      canvas: canvas.current, src: film, autoplay: false,
      renderConfig: { autoResize: true },
    });
    const ready = () => {
      if (animation.stateMachineLoad("peacock") && animation.stateMachineStart()) {
        setPlayer(animation);
      }
    };
    animation.addEventListener("load", ready);
    return () => {
      media.removeEventListener("change", sync);
      animation.removeEventListener("load", ready);
      animation.destroy();
    };
  }, []);

  React.useEffect(() => {
    if (!player) return;
    player.stateMachineFireEvent(stage);
    if (reduced) {
      const marker = player.markers().find(m => m.name === stage);
      player.pause();
      if (marker) player.setFrame(marker.end - 1);
    } else {
      player.play();
    }
  }, [player, stage, reduced]);

  return (
    <div className="stage-art" data-scene={stage}>
      <canvas ref={canvas} width="360" height="196" aria-hidden="true" style={{ opacity: player ? 1 : 0 }} />
      {!player && <img src={FULL} alt="" width="360" height="196" />}
    </div>
  );
}
