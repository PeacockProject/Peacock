const lines = [
  [0, 1, 2], [3, 4, 5], [6, 7, 8],
  [0, 3, 6], [1, 4, 7], [2, 5, 8],
  [0, 4, 8], [2, 4, 6],
];

export function winningLine(board) {
  return lines.find(([a, b, c]) => board[a] && board[a] === board[b] && board[a] === board[c]);
}

export function mark(board, index, symbol) {
  const next = board.slice();
  next[index] = symbol;
  return next;
}

export function chooseSquare(board, random) {
  const open = board.flatMap((cell, i) => cell ? [] : [i]);
  for (const symbol of ["O", "X"]) {
    const square = open.find(i => winningLine(mark(board, i, symbol)));
    if (square !== undefined) return square;
  }
  return open[Math.floor(random() * open.length)];
}

// The camera-right wing hits the bottom of its arc at frame index 14.
export function stamp(state, frame) {
  if (state.name !== "TTT Move" || state.pending === undefined || frame < 14) return state;
  return { ...state, board: mark(state.board, state.pending, "O"), pending: undefined };
}
