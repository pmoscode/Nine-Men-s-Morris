'use strict';

function lobby() {
  return {
    loading: false,
    shareLink: '',
    copied: false,
    joinID: '',
    joinError: '',
    createError: '',
    pendingRoomID: '',
    allowSpectators: false,

    async createRoom() {
      this.createError = '';
      this.loading = true;
      try {
        const res = await fetch('/api/room/create', {
          method: 'POST',
          headers: {'Content-Type': 'application/json'},
          body: JSON.stringify({allowSpectators: this.allowSpectators}),
        });
        const data = await res.json();
        if (!res.ok) { this.createError = data.error || 'Could not create the room'; return; }
        this.pendingRoomID = data.roomID;
        this.shareLink = window.location.origin + '/game/' + data.roomID;
      } finally {
        this.loading = false;
      }
    },

    async copyLink() {
      await navigator.clipboard.writeText(this.shareLink);
      this.copied = true;
      setTimeout(() => this.copied = false, 2000);
    },

    enterRoom() {
      window.location.href = '/game/' + this.pendingRoomID;
    },

    async joinRoom() {
      this.joinError = '';
      const id = this.joinID.trim();
      if (!id) return;
      this.loading = true;
      try {
        const res = await fetch('/api/room/join/' + id, {method: 'POST'});
        const data = await res.json();
        if (!res.ok) { this.joinError = data.error || 'Room not found'; return; }
        window.location.href = '/game/' + data.roomID;
      } finally {
        this.loading = false;
      }
    },
  };
}

function roomList() {
  return {
    rooms: [],

    async refresh() {
      try {
        const res = await fetch('/api/rooms');
        if (res.ok) this.rooms = await res.json();
      } catch (_) {}
    },

    init() {
      this.refresh();
      setInterval(() => this.refresh(), 5000);
    },
  };
}
