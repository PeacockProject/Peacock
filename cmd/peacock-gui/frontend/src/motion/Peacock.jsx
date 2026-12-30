import React from "react";
import { FULL } from "../shared.jsx";
import { moves, result } from "./peacock.js";
import { winningLine } from "./ticTacToe.js";
import "./rps.css";

function TicTacToe({ state, choose }) {
  const { board, draw, name } = state;
  const line = winningLine(board);
  const waiting = name === "TTT Wait";
  const fresh = !board.includes("X");
  let prompt = fresh ? "Tic-tac-toe? Place an X" : "Your turn · X";
  if (!waiting) prompt = "Waddle’s turn · O";
  if (line) prompt = board[line[0]] === "X" ? "You win!" : "Waddle wins!";
  if (draw) prompt = "Draw! Play again?";

  return (
    <div className="rps tic-tac-toe">
      <strong role="status">{prompt}</strong>
      <div className="ttt-grid" role="group" aria-label="Tic-tac-toe">
        {board.map((cell, i) => (
          <button key={i} type="button" disabled={!waiting || !!cell}
            aria-label={`Row ${Math.floor(i / 3) + 1}, column ${i % 3 + 1}, ${cell || "empty"}`}
            data-mark={cell} className={line?.includes(i) ? "winning" : ""}
            onClick={() => choose(i)}>{cell}</button>
        ))}
      </div>
      {waiting && (
        <div className="rps-moves">
          {draw && <button type="button" onClick={() => choose("again")}>Play again</button>}
          <button type="button" onClick={() => choose(null)}>{fresh ? "Decline" : "Leave game"}</button>
        </div>
      )}
    </div>
  );
}

function Challenge({ state, count, choose }) {
  if (state.name === "RPS Wait") {
    return (
      <div className="rps" role="group" aria-label="Rock paper scissors">
        <strong role="status">{state.rematch ? "Tie! Play again?" : "Rock, paper, scissors?"}</strong>
        <div className="rps-moves">
          {moves.map(move => (
            <button type="button" key={move} onClick={() => choose(move)}>{move}</button>
          ))}
          <button type="button" onClick={() => choose(null)}>Decline</button>
        </div>
      </div>
    );
  }
  return (
    <div className="rps" role="status">
      {count ? (
        <strong>{moves[3 - count]}…</strong>
      ) : (
        <>
          <strong>{result(state)}!</strong>
          <span>You chose {state.move.toLowerCase()} · Waddle chose {state.bird.toLowerCase()}</span>
        </>
      )}
    </div>
  );
}

export default function Peacock({ leaving, onExit }) {
  const [round, setRound] = React.useState(null);
  const stage = React.useRef(null);
  const [leave, setLeave] = React.useState(null);
  const [fallback, setFallback] = React.useState(false);

  React.useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    import("./peacock3d.js")
      .then(({ mount }) => {
        if (!signal.aborted) return mount(stage.current, signal, setRound);
      })
      .then(exit => {
        if (!signal.aborted && exit) setLeave(() => exit);
      })
      .catch(error => {
        if (signal.aborted) return;
        console.warn("Could not display the 3D peacock", error);
        setFallback(true);
      });
    return () => controller.abort();
  }, []);

  React.useEffect(() => {
    if (!leaving) return;
    if (leave) leave(onExit);
    else if (fallback) onExit();
  }, [leaving, leave, onExit, fallback]);

  return (
    <div className="waddle-stage">
      <div ref={stage} className="waddle-track">
        {fallback && <img src={FULL} alt="" />}
      </div>
      {!leaving && round && (round.state.board ? <TicTacToe {...round} /> : <Challenge {...round} />)}
    </div>
  );
}
