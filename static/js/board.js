'use strict';

// Draws the stones on the server-rendered SVG board and handles pointer and
// keyboard input. It knows nothing about the network or the rules: game.js passes
// in what to show and which positions can be used.

const STONES_PER_PLAYER = 9;
const MOVE_MS = 340;

const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)');
const narrowScreen = window.matchMedia('(max-width: 640px)'); // same as in board.css

// Time from a state update until the stone has reached its position.
function landingDelay() {
  return reducedMotion.matches ? 0 : MOVE_MS * 0.8;
}

function createBoard(svg, { onPick, onCancel }) {
  const hits = [...svg.querySelectorAll('.hit')]; // index = board position
  const marks = [...svg.querySelectorAll('.mark')];
  const points = hits.map(h => ({ x: +h.getAttribute('cx'), y: +h.getAttribute('cy') }));
  const stoneLayer = svg.querySelector('.stones');
  const millLayer = svg.querySelector('.mills');
  const origin = svg.querySelector('.last-origin');

  let me = 1;
  let known = false;     // false until the first game state arrived
  let last = null;       // { from, to } of the most recent move
  let view = null;
  let captures = 0;
  const millLines = new Map();

  function cloneStone(player, extraClass) {
    const el = svg.querySelector(`#stone-${player}`).cloneNode(true);
    el.removeAttribute('id');
    if (extraClass) el.classList.add(extraClass);
    return el;
  }

  // Every stone exists from the start and only changes places, so moves can be animated.
  // place: board position | 'hand' | 'out'
  const stones = [1, 2].flatMap(player => Array.from({ length: STONES_PER_PLAYER }, () => {
    const el = cloneStone(player);
    stoneLayer.append(el);
    return { el, lift: el.querySelector('.lift'), player, place: 'hand', capturedAt: 0, transform: '' };
  }));

  const ghosts = [null, cloneStone(1, 'ghost'), cloneStone(2, 'ghost')];
  ghosts.slice(1).forEach(g => svg.insertBefore(g, stoneLayer));

  // ── stones ─────────────────────────────────────────────────────────────────

  // Own stones wait at the start of a player's tray, captured ones pile up from its end.
  function traySlot(owner, index, fromEnd) {
    const along = 96 + 51 * (fromEnd ? STONES_PER_PLAYER - 1 - index : index);
    return narrowScreen.matches
      ? { x: along, y: owner === me ? 632 : -32 }
      : { x: owner === 1 ? -40 : 640, y: along };
  }

  function layout(animate) {
    for (const player of [1, 2]) {
      const own = stones.filter(s => s.player === player);
      own.filter(s => s.place === 'hand')
        .forEach((s, i) => moveTo(s, traySlot(player, i, false), 0.8, animate));
      own.filter(s => s.place === 'out').sort((a, b) => a.capturedAt - b.capturedAt)
        .forEach((s, i) => moveTo(s, traySlot(3 - player, i, true), 0.8, animate));
      own.filter(s => typeof s.place === 'number')
        .forEach(s => moveTo(s, points[s.place], 1, animate));
    }
  }

  function moveTo(stone, { x, y }, scale, animate) {
    const from = stone.transform;
    const to = `translate(${x}px, ${y}px) scale(${scale})`;
    if (from === to) return;
    stone.transform = to;
    stone.el.style.transform = to;
    if (!animate || !from) return;

    stoneLayer.append(stone.el); // travel above the other stones
    stone.el.animate([{ transform: from }, { transform: to }],
      { duration: MOVE_MS, easing: 'cubic-bezier(.3,.7,.3,1)' });
    // Slides stay on the board; stones from or to a tray are lifted.
    const slides = from.endsWith('scale(1)') && scale === 1;
    if (!slides) {
      stone.lift.animate(
        [{ transform: 'none' }, { transform: 'translateY(-30px) scale(1.14)', offset: 0.4 }, { transform: 'none' }],
        { duration: MOVE_MS, easing: 'ease-in-out' });
    }
  }

  // Reassigns stones so that they match the board. Returns the moves made.
  function reconcile({ board, toPlace }) {
    const moves = [];
    for (const player of [1, 2]) {
      const own = stones.filter(s => s.player === player);
      const missing = new Set(board.flatMap((v, i) => (v === player ? [i] : [])));
      const freed = own.filter(s => typeof s.place === 'number' && !missing.delete(s.place));

      for (const to of missing) {
        const stone = freed.pop()
          || own.findLast(s => s.place === 'hand')
          || own.find(s => s.place === 'out');
        moves.push({ from: typeof stone.place === 'number' ? stone.place : null, to });
        stone.place = to;
      }
      for (const stone of freed) capture(stone);

      // The number of stones in hand is authoritative (reconnect, rematch).
      const spare = [...own.filter(s => s.place === 'hand'), ...own.filter(s => s.place === 'out')];
      spare.forEach((stone, i) => {
        if (i < toPlace[player - 1]) stone.place = 'hand';
        else if (stone.place === 'hand') capture(stone);
      });
    }
    return moves;
  }

  function capture(stone) {
    stone.place = 'out';
    stone.capturedAt = ++captures;
  }

  // ── markers ────────────────────────────────────────────────────────────────

  function drawMills(board, animate) {
    MILLS.forEach((mill, i) => {
      const owner = board[mill[0]];
      const closed = owner !== 0 && mill.every(p => board[p] === owner);
      const line = millLines.get(i);
      if (closed && !line) {
        const [a, , b] = mill.map(p => points[p]);
        const el = document.createElementNS(svg.namespaceURI, 'line');
        for (const [k, v] of Object.entries({ x1: a.x, y1: a.y, x2: b.x, y2: b.y, pathLength: 1 })) el.setAttribute(k, v);
        if (animate) el.classList.add('is-new');
        millLayer.append(el);
        millLines.set(i, el);
      } else if (!closed && line) {
        line.remove();
        millLines.delete(i);
      }
    });
  }

  function drawMarks() {
    marks.forEach((mark, i) => {
      const isTarget = view.targets.has(i);
      mark.setAttribute('r', isTarget ? 12 : 30);
      mark.classList.toggle('is-target', isTarget);
      mark.classList.toggle('is-removable', view.removable.has(i));
      mark.classList.toggle('is-selected', view.selected === i);
      mark.classList.toggle('is-last', last !== null && last.to === i);
      hits[i].classList.toggle('is-usable', view.usable.has(i));
      hits[i].setAttribute('aria-label', describe(i));
    });
    const from = last && last.from !== null ? points[last.from] : null;
    origin.classList.toggle('is-hidden', !from);
    if (from) {
      origin.setAttribute('cx', from.x);
      origin.setAttribute('cy', from.y);
    }
    for (const s of stones) s.el.classList.toggle('is-selected', s.place === view.selected);
  }

  function describe(i) {
    const ring = ['Outer', 'Middle', 'Inner'][Math.floor(i / 8)];
    const spot = ['top left', 'top', 'top right', 'right', 'bottom right', 'bottom', 'bottom left', 'left'][i % 8];
    const parts = [`${ring} ring ${spot}`, ['empty', 'white stone', 'black stone'][view.board[i]]];
    if (view.selected === i) parts.push('selected');
    if (view.targets.has(i)) parts.push('possible move');
    if (view.removable.has(i)) parts.push('can be removed');
    return parts.join(', ');
  }

  // A translucent stone previews where a click would put the player's stone.
  let hovered = null;
  function drawGhost() {
    const show = hovered !== null && view !== null && view.usable.has(hovered) && view.board[hovered] === 0;
    ghosts.forEach((g, player) => {
      if (!g) return;
      const visible = show && player === me;
      g.classList.toggle('is-hidden', !visible);
      if (visible) g.style.transform = `translate(${points[hovered].x}px, ${points[hovered].y}px)`;
    });
  }

  // ── input ──────────────────────────────────────────────────────────────────

  // Only one position is in the tab order; arrow keys move along the lines.
  let current = 0;
  function focusPosition(i) {
    hits[current].tabIndex = -1;
    current = i;
    hits[i].tabIndex = 0;
    hits[i].focus();
  }

  function neighbour(i, dx, dy) {
    const { x, y } = points[i];
    let best = null;
    let bestDistance = Infinity;
    points.forEach((p, j) => {
      const along = (p.x - x) * dx + (p.y - y) * dy;
      const onLine = dx ? p.y === y : p.x === x;
      if (onLine && along > 0 && along < bestDistance) {
        best = j;
        bestDistance = along;
      }
    });
    return best;
  }

  const ARROWS = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] };

  hits.forEach((hit, i) => {
    hit.addEventListener('click', () => onPick(i));
    hit.addEventListener('pointerenter', (e) => {
      if (e.pointerType !== 'mouse') return;
      hovered = i;
      drawGhost();
    });
    hit.addEventListener('pointerleave', () => { hovered = null; drawGhost(); });
    hit.addEventListener('focus', () => {
      if (!hit.matches(':focus-visible')) return;
      hovered = i;
      drawGhost();
    });
    hit.addEventListener('blur', () => { hovered = null; drawGhost(); });
    hit.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' || e.key === ' ') {
        onPick(i);
      } else if (e.key === 'Escape') {
        onCancel();
      } else if (ARROWS[e.key]) {
        const next = neighbour(i, ...ARROWS[e.key]);
        if (next !== null) focusPosition(next);
      } else {
        return;
      }
      e.preventDefault();
    });
  });

  // ── public ─────────────────────────────────────────────────────────────────

  function fitScreen() {
    svg.setAttribute('viewBox', narrowScreen.matches ? '0 -80 600 776' : '-85 -5 770 625');
    layout(false);
  }
  narrowScreen.addEventListener('change', fitScreen);
  fitScreen();

  return {
    // next: { board, toPlace, me, selected, targets, removable, usable } – the last three are Sets.
    update(next) {
      const animate = known && !reducedMotion.matches;
      view = next;
      if (me !== next.me) {
        me = next.me;
        layout(false);
      }
      const moves = reconcile(next);
      if (known && moves.length === 1) last = moves[0];
      if (last && next.board[last.to] === 0) last = null;
      layout(animate);
      drawMills(next.board, animate);
      drawMarks();
      drawGhost();
      known = true;
    },
  };
}
