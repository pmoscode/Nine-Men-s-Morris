'use strict';

const REFRESH_MS = 5000;

function lobby() {
  return {
    me: '',
    loading: false,
    allowSpectators: false,
    createError: '',
    joinID: '',
    joinError: '',
    rooms: [],
    loaded: false, // the list of rooms has arrived

    init() {
      this.me = this.$el.dataset.player;
      this.refresh();
      setInterval(() => this.refresh(), REFRESH_MS);
    },

    async refresh() {
      try {
        const res = await fetch('/api/rooms');
        if (!res.ok) return;
        this.rooms = await res.json();
        this.loaded = true;
      } catch { /* offline: keep the list and try again */ }
    },

    isMine(room) {
      return room.player1 === this.me;
    },

    // Returns the server's answer, or {error} with a message for the player.
    async post(url, body) {
      this.loading = true;
      try {
        const res = await fetch(url, {
          method: 'POST',
          headers: {'Content-Type': 'application/json'},
          body: JSON.stringify(body || {}),
        });
        const data = await res.json();
        return res.ok ? data : {error: data.error || 'Something went wrong, try again'};
      } catch {
        return {error: 'No connection to the server, try again'};
      } finally {
        this.loading = false;
      }
    },

    // The room itself shows the link for the opponent.
    async createRoom() {
      const {error, roomID} = await this.post('/api/room/create', {allowSpectators: this.allowSpectators});
      this.createError = error || '';
      if (roomID) window.location.href = '/game/' + roomID;
    },

    async joinRoom() {
      // Accepts the code as well as the whole link.
      const id = this.joinID.trim().split(/[?#]/)[0].split('/').filter(Boolean).pop();
      if (!id) return;
      if (this.rooms.some(r => r.id === id && this.isMine(r))) {
        window.location.href = '/game/' + id;
        return;
      }
      const {error, roomID} = await this.post('/api/room/join/' + encodeURIComponent(id));
      this.joinError = error || '';
      if (roomID) window.location.href = '/game/' + roomID;
    },
  };
}
