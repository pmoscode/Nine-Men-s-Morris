'use strict';

// ─── Sound engine (Web Audio API, no external files) ─────────────────────────

function mkSounds(isMuted) {
  const AudioCtx = window.AudioContext || window.webkitAudioContext;
  let ctx = null;

  function ac() {
    if (!ctx) ctx = new AudioCtx();
    if (ctx.state === 'suspended') ctx.resume();
    return ctx;
  }

  function tone(freq, type, gain, dur, when) {
    if (isMuted()) return;
    const c = ac();
    const t = c.currentTime + (when || 0);
    const osc = c.createOscillator();
    const g   = c.createGain();
    osc.connect(g);
    g.connect(c.destination);
    osc.type = type;
    osc.frequency.setValueAtTime(freq, t);
    g.gain.setValueAtTime(gain, t);
    g.gain.exponentialRampToValueAtTime(0.001, t + dur);
    osc.start(t);
    osc.stop(t + dur + 0.02);
  }

  return {
    place()  { tone(220, 'sine', 0.28, 0.14); tone(170, 'triangle', 0.12, 0.11); },
    move()   { tone(260, 'sine', 0.22, 0.11); },
    remove() { tone(140, 'triangle', 0.32, 0.18); tone(100, 'sine', 0.14, 0.14, 0.05); },
    mill()   {
      tone(523, 'sine', 0.18, 0.12);
      tone(659, 'sine', 0.18, 0.12, 0.11);
      tone(784, 'sine', 0.22, 0.22, 0.22);
    },
    win() {
      tone(523,  'sine', 0.16, 0.14);
      tone(659,  'sine', 0.16, 0.14, 0.15);
      tone(784,  'sine', 0.16, 0.14, 0.30);
      tone(1047, 'sine', 0.22, 0.5,  0.45);
    },
    draw() {
      tone(392, 'sine', 0.16, 0.2);
      tone(392, 'sine', 0.16, 0.4, 0.22);
    },
    lose() {
      tone(392, 'sine', 0.16, 0.2);
      tone(349, 'sine', 0.16, 0.2, 0.22);
      tone(294, 'sine', 0.20, 0.4, 0.44);
    },
  };
}

// ─── Board data (mirrors internal/game/board.go) ─────────────────────────────

// All 16 mills
const MILLS = [
  [0,1,2],[2,3,4],[4,5,6],[6,7,0],
  [8,9,10],[10,11,12],[12,13,14],[14,15,8],
  [16,17,18],[18,19,20],[20,21,22],[22,23,16],
  [1,9,17],[3,11,19],[5,13,21],[7,15,23],
];

// Close codes from internal/hub: reconnecting would not help.
const CLOSE_REASONS = { 4403: 'gone', 4404: 'gone', 4409: 'replaced' };

// Matches the server's grace period for reconnecting players.
const RECONNECT_WINDOW_MS = 60_000;

// Board looks; the colours are defined per id in board.css.
const MATERIALS = [
  { id: 'walnut', label: 'Walnut', color: '#8a5a36' },
  { id: 'slate',  label: 'Slate',  color: '#56626b' },
  { id: 'night',  label: 'Night',  color: '#2f2940' },
];

// ─── Alpine component ─────────────────────────────────────────────────────────

function muehleGame() {
  const _el = document.getElementById('muehle-root');
  const roomID      = _el.dataset.roomId       || '';
  const myName      = _el.dataset.playerName   || '';
  const token       = _el.dataset.token        || '';
  const spectator   = _el.dataset.spectator    === 'true';
  const aiDifficulty = _el.dataset.aiDifficulty || '';

  let board = null; // see board.js; kept out of Alpine's reactive data

  return {
    // state
    roomID,
    myName,
    spectator,
    aiDifficulty,
    myPlayer: null,     // 1 or 2
    phase: 'connecting', // connecting | waiting | playing | over | abandoned
    gs: null,           // GameState from server
    playerNames: ['', ''],
    selected: null,     // position index of selected own stone (move phase)
    statusMsg: '',
    gameOverStats: [],
    myWon: false,
    winner: 0,          // 1 or 2 once the game is over, 0 = draw
    overReason: '',     // 'abandoned' if the loser did not come back; 'repetition' or 'quiet' for a draw
    abandonReason: '',  // opponent | connection | gone | replaced
    opponentGone: false,
    reconnecting: false,
    _lostAt: 0,         // when the connection was lost; 0 = connected
    _retries: 0,
    rematchRequested: false, // this player clicked Rematch
    rematchOffered: false,   // opponent wants a rematch
    muted: false,
    _sounds: null,
    startedAt: 0,   // Unix seconds; 0 = not started
    elapsedSec: 0,
    shareLink: '',
    copied: false,
    ws: null,
    _timerId: null,

    materials: MATERIALS,
    material: MATERIALS[0].id,
    tilted: true,

    // ── lifecycle ──────────────────────────────────────────────────────────────

    // Called by Alpine automatically; do not add x-init="init()" as well.
    init() {
      this.shareLink = window.location.href;
      this.muted = localStorage.getItem('muehle_muted') === '1';
      this._sounds = mkSounds(() => this.muted);
      const material = localStorage.getItem('muehle_material');
      if (MATERIALS.some(m => m.id === material)) this.material = material;
      this.tilted = localStorage.getItem('muehle_tilt') !== '0';
      board = createBoard(document.getElementById('board'), {
        onPick: (pos) => this.handlePositionClick(pos),
        onCancel: () => { this.selected = null; },
      });
      // Token is pre-assigned server-side and passed directly – no async join needed.
      this.connect(token);
    },

    connect(token) {
      const proto = location.protocol === 'https:' ? 'wss' : 'ws';
      let url;
      if (this.spectator) {
        url = `${proto}://${location.host}/ws/${this.roomID}/spectate`;
      } else if (this.aiDifficulty) {
        url = `${proto}://${location.host}/ai/ws?difficulty=${this.aiDifficulty}`;
      } else {
        url = `${proto}://${location.host}/ws/${this.roomID}?token=${token}`;
      }
      this.ws = new WebSocket(url);

      this.ws.onmessage = (evt) => {
        // Only a message proves that the server accepted the connection.
        this._lostAt = 0;
        this._retries = 0;
        this.reconnecting = false;
        this.handleServerMessage(JSON.parse(evt.data));
      };

      this.ws.onclose = (evt) => this.handleClose(evt);
    },

    handleClose(evt) {
      if (this.phase === 'abandoned') return;
      if (this.phase === 'over') {
        this.opponentGone = true; // no rematch without a connection
        return;
      }
      const reason = CLOSE_REASONS[evt.code];
      if (reason) return this._abandon(reason);
      // AI games live and die with their connection.
      if (this.aiDifficulty) return this._abandon('connection');

      const now = Date.now();
      if (!this._lostAt) this._lostAt = now;
      if (now - this._lostAt > RECONNECT_WINDOW_MS) return this._abandon('connection');

      this.reconnecting = true;
      this.selected = null;
      const delay = Math.min(500 * 2 ** this._retries++, 5000);
      setTimeout(() => this.connect(token), delay);
    },

    _abandon(reason) {
      this.abandonReason = reason;
      this.reconnecting = false;
      this.phase = 'abandoned';
      this._stopTimer();
    },

    get abandonText() {
      return {
        connection: 'Connection lost',
        gone: 'This game is no longer available',
        replaced: 'This game was opened in another tab',
      }[this.abandonReason] || 'Opponent has left the game';
    },

    get finished() {
      return this.phase === 'over' || this.phase === 'abandoned';
    },

    // The winner's stone, both for a draw.
    get resultStones() {
      if (this.phase !== 'over') return [];
      return this.winner === 0 ? [1, 2] : [this.winner];
    },

    get overTitle() {
      if (this.winner === 0) return 'Draw';
      if (this.spectator) return `${this.playerNames[this.winner - 1] || 'Player ' + this.winner} won`;
      return this.myWon ? 'You won!' : 'Defeat';
    },

    get overText() {
      if (this.overReason === 'repetition') return 'The same position occurred three times';
      if (this.overReason === 'quiet') return '50 moves without a capture';
      if (this.overReason === 'abandoned') {
        return this.spectator ? 'The opponent left the game' : 'Your opponent left the game';
      }
      if (this.spectator) return 'The game is over';
      return this.myWon ? 'Congratulations!' : 'Better luck next time';
    },

    get rematchLabel() {
      if (this.opponentGone) return 'Opponent left';
      if (this.rematchRequested) return 'Waiting …';
      return this.rematchOffered ? 'Accept rematch' : 'Rematch';
    },

    // ── server message handling ────────────────────────────────────────────────

    handleServerMessage(msg) {
      switch (msg.type) {
        case 'waiting':
          this.phase = 'waiting';
          break;

        case 'game_start':
          this.myPlayer = msg.payload.yourPlayer;
          if (this.myPlayer === 0) {
            // spectator: server sends both names directly
            this.playerNames = [msg.payload.player1 || '?', msg.payload.player2 || '?'];
          } else {
            const opponentName = msg.payload.opponent;
            if (this.myPlayer === 1) {
              this.playerNames = [this.myName, opponentName];
            } else {
              this.playerNames = [opponentName, this.myName];
            }
          }
          this.phase = 'playing';
          this.opponentGone = false;
          this.rematchRequested = false;
          this.rematchOffered = false;
          this.selected = null;
          this.gs = null;
          if (msg.payload.startedAt) {
            this.startedAt = msg.payload.startedAt;
            this._startTimer();
          }
          this.updateStatus();
          break;

        case 'state_update':
          this.applyState(msg.payload);
          break;

        case 'game_over':
          this.winner = msg.payload.winner;
          this.overReason = msg.payload.reason || '';
          if (this.overReason === 'abandoned') this.opponentGone = true;
          this.myWon = this.winner === this.myPlayer;
          this.gameOverStats = msg.payload.stats || [];
          this.phase = 'over';
          this._stopTimer();
          if (this._sounds) {
            const sound = this.winner === 0 ? 'draw' : this.myWon || this.spectator ? 'win' : 'lose';
            setTimeout(() => this._sounds[sound](), 200);
          }
          break;

        case 'error':
          this.statusMsg = msg.payload?.message || 'Invalid move';
          setTimeout(() => this.updateStatus(), 2000);
          break;

        case 'opponent_left':
          this._abandon('opponent');
          break;

        case 'opponent_disconnected':
          this.opponentGone = true;
          break;

        case 'opponent_reconnected':
          this.opponentGone = false;
          break;

        case 'rematch_offer':
          this.rematchOffered = true;
          break;
      }
    },

    applyState(state) {
      if (!state) return;
      state.OnBoard1 = state.Board.filter(v => v === 1).length;
      state.OnBoard2 = state.Board.filter(v => v === 2).length;

      if (this.gs && this._sounds) {
        const prev = this.gs;
        const diff = [];
        for (let i = 0; i < 24; i++) {
          if (prev.Board[i] !== state.Board[i]) diff.push(i);
        }
        // Sounds follow the stone's landing, not the start of its movement.
        const land = landingDelay();
        const play = (name, delay) => setTimeout(() => this._sounds[name](), delay);
        if (diff.length === 1) play(prev.Board[diff[0]] === 0 ? 'place' : 'remove', land);
        else if (diff.length === 2) play('move', land);
        if (!prev.MustRemove && state.MustRemove) play('mill', land + 120);
      }

      this.gs = state;
      this.selected = null;
      this.updateStatus();
    },

    // ── status message ─────────────────────────────────────────────────────────

    updateStatus() {
      if (!this.gs || !this.myPlayer) return;
      const gs = this.gs;
      const myTurn = gs.Turn === this.myPlayer;

      if (gs.MustRemove) {
        this.statusMsg = myTurn
          ? 'Mill! Choose an opponent stone to remove.'
          : `${this.playerNames[gs.Turn - 1]} is closing a mill …`;
        return;
      }
      if (!myTurn) {
        this.statusMsg = `${this.playerNames[gs.Turn - 1]} is to move …`;
        return;
      }
      if (gs.Phase === 0) { // PhasePlace
        this.statusMsg = `Your turn – place a stone (${gs.ToPlace[this.myPlayer - 1]} left)`;
      } else {
        const flying = gs.Board.filter(v => v === this.myPlayer).length === 3;
        this.statusMsg = flying
          ? 'Your turn – choose a stone to fly'
          : 'Your turn – choose a stone to move';
      }
    },

    isToMove(player) {
      return this.phase === 'playing' && this.gs !== null && this.gs.Turn === player;
    },

    // ── board ──────────────────────────────────────────────────────────────────

    // Runs via x-effect whenever something it reads changes.
    renderBoard() {
      const gs = this.gs;
      if (!gs || !board) return; // keep the last position while a new state is on its way

      const valid = this.reconnecting ? [] : gs.Board.flatMap((_, i) => (this.isValidTarget(i) ? [i] : []));
      const selectable = this.phase === 'playing' && !this.reconnecting && !this.spectator
        && gs.Phase === 1 && gs.Turn === this.myPlayer && !gs.MustRemove
        ? gs.Board.flatMap((v, i) => (v === this.myPlayer ? [i] : []))
        : [];
      board.update({
        board: [...gs.Board],
        toPlace: [...gs.ToPlace],
        me: this.myPlayer || 1,
        selected: this.selected,
        targets: new Set(this.selected !== null ? valid : []),
        removable: new Set(gs.MustRemove ? valid : []),
        usable: new Set([...valid, ...selectable]),
      });
    },

    setMaterial(id) {
      this.material = id;
      localStorage.setItem('muehle_material', id);
    },

    toggleTilt() {
      this.tilted = !this.tilted;
      localStorage.setItem('muehle_tilt', this.tilted ? '1' : '0');
    },

    // ── click handling ─────────────────────────────────────────────────────────

    handlePositionClick(pos) {
      if (this.spectator) return;
      if (!this.gs || this.phase !== 'playing' || this.reconnecting) return;
      const gs = this.gs;
      if (gs.Turn !== this.myPlayer) return;

      // Remove phase: player must remove an opponent stone
      if (gs.MustRemove) {
        if (gs.Board[pos] !== 0 && gs.Board[pos] !== this.myPlayer) {
          this.send({ type: 'remove', pos });
        }
        return;
      }

      const myTurn = gs.Turn === this.myPlayer;
      if (!myTurn) return;

      // Place phase
      if (gs.Phase === 0) {
        if (gs.Board[pos] === 0) {
          this.send({ type: 'place', pos });
        }
        return;
      }

      // Move / fly phase
      if (this.selected === null) {
        // Select own stone
        if (gs.Board[pos] === this.myPlayer) {
          this.selected = pos;
        }
      } else {
        if (pos === this.selected) {
          // Deselect
          this.selected = null;
        } else if (gs.Board[pos] === this.myPlayer) {
          // Select a different own stone
          this.selected = pos;
        } else if (gs.Board[pos] === 0) {
          // Move to empty square
          this.send({ type: 'move', from: this.selected, to: pos });
        }
      }
    },

    // ── valid target highlighting ──────────────────────────────────────────────

    isValidTarget(pos) {
      if (this.spectator) return false;
      if (!this.gs || this.phase !== 'playing') return false;
      const gs = this.gs;
      if (gs.Turn !== this.myPlayer) return false;

      if (gs.MustRemove) {
        // Highlight removable opponent stones
        const opponent = 3 - this.myPlayer;
        if (gs.Board[pos] !== opponent) return false;
        // If stone is in a mill, only valid if all opponent stones are in mills
        if (this.isMillStone(pos)) {
          const allInMills = gs.Board
            .map((v, i) => v === opponent ? this.isMillStone(i) : true)
            .every(Boolean);
          return allInMills;
        }
        return true;
      }

      if (gs.Phase === 0) {
        return gs.Board[pos] === 0;
      }

      if (this.selected !== null) {
        if (gs.Board[pos] !== 0) return false;
        const flying = gs.Board.filter(v => v === this.myPlayer).length === 3;
        if (flying) return true;
        // Adjacent check
        const adj = this.adjacent(this.selected);
        return adj.includes(pos);
      }

      return false;
    },

    isMillStone(pos) {
      if (!this.gs) return false;
      const board = this.gs.Board;
      const player = board[pos];
      if (player === 0) return false;
      return MILLS.some(mill =>
        mill.includes(pos) && mill.every(p => board[p] === player)
      );
    },

    adjacent(pos) {
      const adj = [
        [1,7],[0,2,9],[1,3],[2,4,11],[3,5],[4,6,13],[5,7],[6,0,15],
        [9,15],[1,8,10,17],[9,11],[3,10,12,19],[11,13],[5,12,14,21],[13,15],[7,14,8,23],
        [17,23],[16,18,9],[17,19],[18,20,11],[19,21],[20,22,13],[21,23],[22,16,15],
      ];
      return adj[pos] || [];
    },

    // ── helpers ────────────────────────────────────────────────────────────────

    _startTimer() {
      this._stopTimer();
      this.elapsedSec = Math.floor(Date.now() / 1000) - this.startedAt;
      this._timerId = setInterval(() => {
        this.elapsedSec = Math.floor(Date.now() / 1000) - this.startedAt;
      }, 1000);
    },

    _stopTimer() {
      if (this._timerId !== null) {
        clearInterval(this._timerId);
        this._timerId = null;
      }
    },

    get timeLabel() {
      const m = Math.floor(this.elapsedSec / 60);
      const s = this.elapsedSec % 60;
      return String(m).padStart(2, '0') + ':' + String(s).padStart(2, '0');
    },

    send(msg) {
      if (this.ws && this.ws.readyState === WebSocket.OPEN) {
        this.ws.send(JSON.stringify(msg));
      }
    },

    async copyLink() {
      try {
        await navigator.clipboard.writeText(this.shareLink);
      } catch { // no clipboard access, e.g. without HTTPS
        this.$refs.link.select();
        return;
      }
      this.copied = true;
      setTimeout(() => this.copied = false, 2000);
    },

    requestRematch() {
      if (this.rematchRequested || this.opponentGone) return;
      this.rematchRequested = true;
      this.send({ type: 'rematch' });
    },

    toggleMute() {
      this.muted = !this.muted;
      localStorage.setItem('muehle_muted', this.muted ? '1' : '0');
    },

    get phaseLabel() {
      if (!this.gs) return '';
      const labels = ['Placing', 'Moving', 'Game over'];
      return labels[this.gs.Phase] || '';
    },
  };
}
