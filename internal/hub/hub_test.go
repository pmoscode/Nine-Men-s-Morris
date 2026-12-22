package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/game"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/repository"
)

type message struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

type gameOver struct {
	Winner int    `json:"winner"`
	Reason string `json:"reason"`
	Stats  []struct {
		Name     string `json:"name"`
		EloDelta int    `json:"eloDelta"`
	} `json:"stats"`
}

func newTestHub(t *testing.T) (*Hub, string) {
	t.Helper()
	repo, err := repository.NewPlayerRepository(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	h := New(repo)
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		q := r.URL.Query()
		if q.Has("spectate") {
			h.ConnectSpectator(conn, q.Get("room"))
		} else {
			h.Connect(conn, q.Get("room"), q.Get("token"))
		}
	}))
	t.Cleanup(func() {
		srv.Close()
		_ = repo.Close()
	})
	return h, "ws" + strings.TrimPrefix(srv.URL, "http")
}

func dial(t *testing.T, url string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// next reads messages until one of the given type arrives.
func next(t *testing.T, conn *websocket.Conn, msgType string) message {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		var m message
		if err := conn.ReadJSON(&m); err != nil {
			t.Fatalf("waiting for %q: %v", msgType, err)
		}
		if m.Type == msgType {
			return m
		}
	}
}

func expectClose(t *testing.T, conn *websocket.Conn, code int) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		_, _, err := conn.ReadMessage()
		if err == nil {
			continue
		}
		var ce *websocket.CloseError
		if !errors.As(err, &ce) || ce.Code != code {
			t.Fatalf("expected close code %d, got %v", code, err)
		}
		return
	}
}

func send(t *testing.T, conn *websocket.Conn, v map[string]any) {
	t.Helper()
	if err := conn.WriteJSON(v); err != nil {
		t.Fatal(err)
	}
}

type match struct {
	h        *Hub
	url      string
	room     *Room
	urls     [2]string
	players  [2]*websocket.Conn
	spectate string
}

func startMatch(t *testing.T, name1, name2 string, configure func(*Hub)) *match {
	t.Helper()
	h, url := newTestHub(t)
	if configure != nil {
		configure(h)
	}
	id, token1, ok := h.CreateRoom(name1, true)
	if !ok {
		t.Fatal("create room failed")
	}
	token2, ok := h.JoinRoom(id, name2)
	if !ok {
		t.Fatal("join room failed")
	}
	m := &match{h: h, url: url, room: h.rooms[id], spectate: url + "?spectate=1&room=" + id}
	for i, token := range []string{token1, token2} {
		m.urls[i] = url + "?room=" + id + "&token=" + token
		m.players[i] = dial(t, m.urls[i])
		if i == 0 {
			next(t, m.players[0], "waiting")
		}
	}
	for _, p := range m.players {
		next(t, p, "game_start")
		next(t, p, "state_update")
	}
	return m
}

// oneMoveBeforeWin prepares a position in which player 1 wins by removing stone 8.
func (m *match) oneMoveBeforeWin() {
	m.room.mu.Lock()
	defer m.room.mu.Unlock()
	gs := game.NewGameState()
	gs.Phase = game.PhaseMove
	gs.ToPlace = [2]int{}
	gs.MustRemove = true
	for _, p := range []int{0, 1, 2} {
		gs.Board[p] = 1
	}
	for _, p := range []int{8, 12, 20} {
		gs.Board[p] = 2
	}
	*m.room.Game = *gs
}

func (m *match) win(t *testing.T) {
	t.Helper()
	m.oneMoveBeforeWin()
	send(t, m.players[0], map[string]any{"type": "remove", "pos": 8})
}

func decode[T any](t *testing.T, m message) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(m.Payload, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func roomCount(h *Hub) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.rooms)
}

func eventuallyEmpty(t *testing.T, h *Hub) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if roomCount(h) == 0 {
			return
		}
	}
	t.Fatalf("%d rooms left", roomCount(h))
}

func TestRoomExpiresWhenNeverEntered(t *testing.T) {
	t.Parallel()
	h, _ := newTestHub(t)
	h.entryTTL = 30 * time.Millisecond
	h.CreateRoom("alice", false)
	eventuallyEmpty(t, h)
}

func TestEnteredRoomDoesNotExpire(t *testing.T) {
	t.Parallel()
	h, url := newTestHub(t)
	h.entryTTL = 150 * time.Millisecond
	id, token, _ := h.CreateRoom("alice", false)
	next(t, dial(t, url+"?room="+id+"&token="+token), "waiting")
	time.Sleep(300 * time.Millisecond)
	if roomCount(h) != 1 {
		t.Error("room with a waiting player was removed")
	}
}

func TestRoomLimit(t *testing.T) {
	t.Parallel()
	h, _ := newTestHub(t)
	h.maxRooms = 2
	h.CreateRoom("a", false)
	h.CreateRoom("b", false)
	if _, _, ok := h.CreateRoom("c", false); ok {
		t.Error("room limit not enforced")
	}
}

func TestFinalBoardIsSentBeforeGameOver(t *testing.T) {
	t.Parallel()
	m := startMatch(t, "alice", "bob", nil)
	spectator := dial(t, m.spectate)
	next(t, spectator, "state_update")
	m.win(t)

	for _, conn := range []*websocket.Conn{m.players[1], spectator} {
		state := decode[game.GameState](t, next(t, conn, "state_update"))
		if state.Phase != game.PhaseOver || state.Board[8] != 0 {
			t.Errorf("final board missing: %+v", state)
		}
		over := decode[gameOver](t, next(t, conn, "game_over"))
		if over.Winner != 1 || over.Reason != "" || len(over.Stats) != 2 {
			t.Errorf("unexpected result: %+v", over)
		}
	}
}

func TestGameAgainstOneselfIsNotRated(t *testing.T) {
	t.Parallel()
	m := startMatch(t, "alice", "alice", nil)
	m.win(t)
	if over := decode[gameOver](t, next(t, m.players[1], "game_over")); len(over.Stats) != 0 {
		t.Errorf("expected no rating, got %+v", over.Stats)
	}
	if p, _ := m.h.repo.Get("alice"); p != nil {
		t.Errorf("result was recorded: %+v", p)
	}
}

func TestAbandonedGameCountsAsLoss(t *testing.T) {
	t.Parallel()
	m := startMatch(t, "alice", "bob", func(h *Hub) { h.reconnectGrace = 50 * time.Millisecond })
	send(t, m.players[0], map[string]any{"type": "place", "pos": 0})
	next(t, m.players[1], "state_update")
	send(t, m.players[1], map[string]any{"type": "place", "pos": 8})
	next(t, m.players[0], "state_update")
	next(t, m.players[0], "state_update")
	_ = m.players[0].Close()

	next(t, m.players[1], "opponent_disconnected")
	over := decode[gameOver](t, next(t, m.players[1], "game_over"))
	if over.Winner != 2 || over.Reason != "abandoned" {
		t.Errorf("unexpected result: %+v", over)
	}
	if p, _ := m.h.repo.Get("alice"); p == nil || p.Losses != 1 {
		t.Errorf("loss not recorded: %+v", p)
	}
	eventuallyEmpty(t, m.h)
}

func TestLeavingBeforeBothPlacedIsNotRated(t *testing.T) {
	t.Parallel()
	m := startMatch(t, "alice", "bob", func(h *Hub) { h.reconnectGrace = 50 * time.Millisecond })
	_ = m.players[0].Close()
	next(t, m.players[1], "opponent_left")
	if p, _ := m.h.repo.Get("alice"); p != nil {
		t.Errorf("result was recorded: %+v", p)
	}
}

func TestReconnectRestoresGame(t *testing.T) {
	t.Parallel()
	m := startMatch(t, "alice", "bob", nil)
	send(t, m.players[0], map[string]any{"type": "place", "pos": 5})
	next(t, m.players[1], "state_update")
	_ = m.players[0].Close()
	next(t, m.players[1], "opponent_disconnected")

	back := dial(t, m.urls[0])
	next(t, back, "game_start")
	if state := decode[game.GameState](t, next(t, back, "state_update")); state.Board[5] != 1 {
		t.Error("board not restored")
	}
	next(t, m.players[1], "opponent_reconnected")
}

func TestReconnectAfterGameOverDoesNotRestart(t *testing.T) {
	t.Parallel()
	m := startMatch(t, "alice", "bob", nil)
	m.win(t)
	next(t, m.players[1], "game_over")
	back := dial(t, m.urls[1])
	if over := decode[gameOver](t, next(t, back, "game_over")); over.Winner != 1 {
		t.Errorf("unexpected result: %+v", over)
	}
}

func TestSecondConnectionReplacesFirst(t *testing.T) {
	t.Parallel()
	m := startMatch(t, "alice", "bob", nil)
	second := dial(t, m.urls[0])
	next(t, second, "state_update")
	expectClose(t, m.players[0], closeReplaced)
	send(t, second, map[string]any{"type": "place", "pos": 3})
	if state := decode[game.GameState](t, next(t, second, "state_update")); state.Board[3] != 1 {
		t.Error("new connection cannot play")
	}
}

func TestRejectedConnections(t *testing.T) {
	t.Parallel()
	m := startMatch(t, "alice", "bob", nil)
	expectClose(t, dial(t, m.url+"?room=missing&token=x"), closeGone)
	expectClose(t, dial(t, m.url+"?room="+m.room.ID+"&token=wrong"), closeForbidden)
	expectClose(t, dial(t, m.url+"?spectate=1&room=missing"), closeGone)

	// An unassigned second slot must not match an empty token.
	id, _, _ := m.h.CreateRoom("carol", false)
	expectClose(t, dial(t, m.url+"?room="+id+"&token="), closeForbidden)
}

func TestRematch(t *testing.T) {
	t.Parallel()
	m := startMatch(t, "alice", "bob", nil)
	m.win(t)
	next(t, m.players[0], "game_over")
	next(t, m.players[1], "game_over")
	send(t, m.players[0], map[string]any{"type": "rematch"})
	next(t, m.players[1], "rematch_offer")
	send(t, m.players[1], map[string]any{"type": "rematch"})
	for _, p := range m.players {
		next(t, p, "game_start")
		if state := decode[game.GameState](t, next(t, p, "state_update")); state.Phase != game.PhasePlace {
			t.Error("board was not reset")
		}
	}
}

// Meaningful with -race: spectators join while the players are moving.
func TestSpectatorsJoinDuringMoves(t *testing.T) {
	t.Parallel()
	m := startMatch(t, "alice", "bob", nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 25 {
			conn, _, err := websocket.DefaultDialer.Dial(m.spectate, nil)
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
		}
	}()
	for i, pos := range []int{0, 8, 3, 10, 5, 12, 14, 1} {
		send(t, m.players[i%2], map[string]any{"type": "place", "pos": pos})
		next(t, m.players[0], "state_update")
		next(t, m.players[1], "state_update")
	}
	<-done
}

func TestDrawIsRatedForBoth(t *testing.T) {
	t.Parallel()
	m := startMatch(t, "alice", "bob", nil)

	// Skip the placement phase.
	m.h.mu.RLock()
	for _, room := range m.h.rooms {
		room.mu.Lock()
		room.Game.Phase = game.PhaseMove
		room.Game.ToPlace = [2]int{}
		for i, v := range map[int]int8{0: 1, 3: 1, 12: 1, 22: 1, 5: 2, 8: 2, 18: 2, 15: 2} {
			room.Game.Board[i] = v
		}
		room.mu.Unlock()
	}
	m.h.mu.RUnlock()

	// Both players move back and forth until the position occurs a third time.
	moves := [][3]int{{0, 0, 1}, {1, 5, 6}, {0, 1, 0}, {1, 6, 5}}
	for i := range 9 {
		mv := moves[i%4]
		send(t, m.players[mv[0]], map[string]any{"type": "move", "from": mv[1], "to": mv[2]})
		for _, conn := range m.players {
			next(t, conn, "state_update")
		}
	}

	over := decode[gameOver](t, next(t, m.players[1], "game_over"))
	if over.Winner != 0 || over.Reason != game.DrawRepetition || len(over.Stats) != 2 {
		t.Errorf("unexpected result: %+v", over)
	}
	for _, name := range []string{"alice", "bob"} {
		if p, _ := m.h.repo.Get(name); p == nil || p.Draws != 1 || p.Wins+p.Losses != 0 {
			t.Errorf("draw not recorded for %s: %+v", name, p)
		}
	}
}

func TestListRoomsOrder(t *testing.T) {
	h := New(nil)
	var ids []string
	for range 4 {
		id, _, _ := h.CreateRoom("ann", false)
		ids = append(ids, id)
	}
	start := time.Now()
	for i, id := range ids { // the clock may be too coarse for four rooms in a row
		h.rooms[id].CreatedAt = start.Add(time.Duration(i) * time.Second)
	}
	h.rooms[ids[0]].Status = RoomInProgress

	var got []string
	for _, r := range h.ListRooms() {
		got = append(got, r.ID)
	}
	if want := []string{ids[1], ids[2], ids[3], ids[0]}; !slices.Equal(got, want) {
		t.Errorf("got %v, want waiting rooms first, oldest on top: %v", got, want)
	}
}
