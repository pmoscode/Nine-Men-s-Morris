package hub

import (
	"log"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/game"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/model"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/repository"
)

const (
	reconnectGrace = 60 * time.Second // time a player has to reconnect
	entryTTL       = 10 * time.Minute // lifetime of a room nobody has entered
	finishTTL      = 10 * time.Minute // time to request a rematch after game over
	maxRooms       = 1000
)

// WebSocket close codes telling the browser that reconnecting is pointless.
const (
	closeForbidden = 4403 // token does not belong to the room
	closeGone      = 4404 // room does not exist (any more)
	closeReplaced  = 4409 // same player connected from another tab
)

// reasonAbandoned marks a game that ended because a player did not come back.
const reasonAbandoned = "abandoned"

type RoomStatus int

const (
	RoomWaiting    RoomStatus = iota // waiting for second player
	RoomInProgress                   // game ongoing
	RoomFinished                     // game over
)

type Room struct {
	ID              string
	Tokens          [2]string // playerToken[0] = player 1, [1] = player 2
	PlayerNames     [2]string
	Players         [2]*Client // nil when disconnected
	Game            *game.GameState
	Status          RoomStatus
	CreatedAt       time.Time
	StartedAt       time.Time              // set when both players first connect
	cleanupTimers   [2]*time.Timer         // per-slot grace-period timers
	connGen         [2]int                 // incremented per connection; invalidates stale grace timers
	RematchReady    [2]bool                // which players have requested rematch
	entryTimer      *time.Timer            // cleanup timer until the first player connects
	finishTimer     *time.Timer            // cleanup timer after game over
	result          *model.GameOverPayload // set once the game is over
	closed          bool                   // room is being removed, no new connections
	AllowSpectators bool
	spectators      []*Client
	mu              sync.Mutex
}

type Hub struct {
	rooms map[string]*Room
	mu    sync.RWMutex
	repo  *repository.PlayerRepository

	// Limits, overridable in tests.
	reconnectGrace time.Duration
	entryTTL       time.Duration
	finishTTL      time.Duration
	maxRooms       int
}

func New(repo *repository.PlayerRepository) *Hub {
	return &Hub{
		rooms:          make(map[string]*Room),
		repo:           repo,
		reconnectGrace: reconnectGrace,
		entryTTL:       entryTTL,
		finishTTL:      finishTTL,
		maxRooms:       maxRooms,
	}
}

func (h *Hub) removeRoom(roomID, why string) {
	h.mu.Lock()
	delete(h.rooms, roomID)
	h.mu.Unlock()
	log.Printf("room %s removed: %s", roomID, why)
}

// closeWith sends a close frame with an application-specific code and closes conn.
func closeWith(conn *websocket.Conn, code int, reason string) {
	_ = conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
	_ = conn.Close()
}

// CreateRoom creates a new room, assigns player 1 token and returns roomID + token.
// Returns false if the server already holds the maximum number of rooms.
// The room expires if no player connects within entryTTL.
func (h *Hub) CreateRoom(playerName string, allowSpectators bool) (roomID, token string, ok bool) {
	roomID = uuid.NewString()[:8]
	token = uuid.NewString()

	room := &Room{
		ID:              roomID,
		Tokens:          [2]string{token, ""},
		PlayerNames:     [2]string{playerName, ""},
		Game:            game.NewGameState(),
		Status:          RoomWaiting,
		AllowSpectators: allowSpectators,
		CreatedAt:       time.Now(),
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.rooms) >= h.maxRooms {
		return "", "", false
	}
	room.entryTimer = time.AfterFunc(h.entryTTL, func() { h.expireUnentered(room) })
	h.rooms[roomID] = room

	return roomID, token, true
}

// expireUnentered removes a room that no player has ever connected to.
func (h *Hub) expireUnentered(room *Room) {
	room.mu.Lock()
	if room.closed || room.connGen != [2]int{} {
		room.mu.Unlock()
		return
	}
	room.closed = true
	room.mu.Unlock()
	h.removeRoom(room.ID, "never entered")
}

// JoinRoom assigns player 2 to the room and returns their token.
// Returns false if the room is full, finished, or doesn't exist.
func (h *Hub) JoinRoom(roomID, playerName string) (token string, ok bool) {
	h.mu.RLock()
	room, exists := h.rooms[roomID]
	h.mu.RUnlock()

	if !exists {
		return "", false
	}

	room.mu.Lock()
	defer room.mu.Unlock()

	// Allow if slot 2 is not yet assigned.
	if room.closed || room.Status == RoomFinished || room.Tokens[1] != "" {
		return "", false
	}

	token = uuid.NewString()
	room.Tokens[1] = token
	room.PlayerNames[1] = playerName
	return token, true
}

// Connect attaches a WebSocket connection to the appropriate room slot.
// Supports initial connections and reconnections. A second connection with the
// same token replaces the first one.
func (h *Hub) Connect(conn *websocket.Conn, roomID, token string) {
	h.mu.RLock()
	room, exists := h.rooms[roomID]
	h.mu.RUnlock()

	if !exists {
		closeWith(conn, closeGone, "room not found")
		return
	}

	room.mu.Lock()

	if room.closed {
		room.mu.Unlock()
		closeWith(conn, closeGone, "room not found")
		return
	}

	slot := -1
	for i, t := range room.Tokens {
		if t != "" && t == token {
			slot = i
			break
		}
	}
	if slot == -1 {
		room.mu.Unlock()
		closeWith(conn, closeForbidden, "invalid token")
		return
	}

	// Cancel pending cleanup timers (first connection or reconnect).
	if room.entryTimer != nil {
		room.entryTimer.Stop()
		room.entryTimer = nil
	}
	if room.cleanupTimers[slot] != nil {
		room.cleanupTimers[slot].Stop()
		room.cleanupTimers[slot] = nil
	}
	room.connGen[slot]++

	replaced := room.Players[slot]
	client := newClient(conn, h, roomID, room.PlayerNames[slot], slot+1)
	room.Players[slot] = client
	opponent := room.Players[1-slot]

	// Messages are queued while holding room.mu, so they cannot interleave with
	// moves and the game state is never read concurrently.
	switch {
	case room.Status == RoomWaiting && opponent != nil:
		room.Status = RoomInProgress
		room.StartedAt = time.Now()
		h.sendGameStart(room)
		h.broadcastStateUnlocked(room)

	case room.Status == RoomWaiting:
		client.Send(model.ServerMessage{Type: model.MsgWaiting})

	default: // reconnect to a running or finished game
		client.Send(playerStartMessage(room, slot))
		client.Send(model.ServerMessage{Type: model.MsgStateUpdate, Payload: room.Game})
		if room.Status == RoomFinished && room.result != nil {
			client.Send(model.ServerMessage{Type: model.MsgGameOver, Payload: room.result})
		}
		if opponent == nil {
			client.Send(model.ServerMessage{Type: model.MsgOpponentDisconnected})
		} else {
			opponent.Send(model.ServerMessage{Type: model.MsgOpponentReconnected})
			if room.RematchReady[1-slot] {
				client.Send(model.ServerMessage{Type: model.MsgRematchOffer})
			}
		}
	}
	room.mu.Unlock()

	if replaced != nil {
		closeWith(replaced.conn, closeReplaced, "connected elsewhere")
	}

	go client.WritePump()
	go client.ReadPump()
}

func playerStartMessage(room *Room, slot int) model.ServerMessage {
	return model.ServerMessage{
		Type: model.MsgGameStart,
		Payload: model.GameStartPayload{
			YourPlayer: slot + 1,
			Opponent:   room.PlayerNames[1-slot],
			StartedAt:  room.StartedAt.Unix(),
		},
	}
}

func spectatorStartMessage(room *Room) model.ServerMessage {
	return model.ServerMessage{
		Type: model.MsgGameStart,
		Payload: model.GameStartPayload{
			YourPlayer: 0,
			Player1:    room.PlayerNames[0],
			Player2:    room.PlayerNames[1],
			StartedAt:  room.StartedAt.Unix(),
		},
	}
}

// sendGameStart announces a new game to everyone in the room.
// room.mu must be held by caller.
func (h *Hub) sendGameStart(room *Room) {
	for slot, p := range room.Players {
		if p != nil {
			p.Send(playerStartMessage(room, slot))
		}
	}
	for _, s := range room.spectators {
		s.Send(spectatorStartMessage(room))
	}
}

// handleMessage processes a ClientMessage from a connected client.
func (h *Hub) handleMessage(c *Client, msg model.ClientMessage) {
	h.mu.RLock()
	room, exists := h.rooms[c.roomID]
	h.mu.RUnlock()
	if !exists {
		return
	}

	room.mu.Lock()
	defer room.mu.Unlock()

	if c.isSpectator {
		return // spectators cannot send game messages
	}
	if room.closed || room.Players[c.PlayerSlot-1] != c {
		return // room is gone or this connection was replaced
	}

	if msg.Type == "rematch" {
		h.handleRematch(room, c)
		return
	}

	if room.Status != RoomInProgress {
		return
	}

	gs := room.Game
	player := int8(c.PlayerSlot)
	var errMsg string

	switch msg.Type {
	case "place":
		errMsg = game.ApplyPlace(gs, msg.Pos, player)
	case "move":
		errMsg = game.ApplyMove(gs, msg.From, msg.To, player)
	case "remove":
		errMsg = game.ApplyRemove(gs, msg.Pos, player)
	default:
		c.Send(model.ServerMessage{Type: model.MsgError, Payload: map[string]string{"message": "Unbekannte Aktion"}})
		return
	}

	if errMsg != "" {
		c.Send(model.ServerMessage{Type: model.MsgError, Payload: map[string]string{"message": errMsg}})
		return
	}

	if gs.Phase == game.PhaseOver {
		room.Status = RoomFinished
		h.finishGame(room, "")
		return
	}

	h.broadcastStateUnlocked(room)
}

// handleDisconnect is called when a client's ReadPump exits.
// It starts a grace-period timer; if the player reconnects in time, the timer
// is cancelled in Connect(). Otherwise the opponent is notified and the room cleaned up.
func (h *Hub) handleDisconnect(c *Client) {
	h.mu.RLock()
	room, exists := h.rooms[c.roomID]
	h.mu.RUnlock()
	if !exists {
		return
	}

	room.mu.Lock()

	// Spectator disconnect: just remove from the slice, no grace period needed.
	if c.isSpectator {
		for i, s := range room.spectators {
			if s == c {
				room.spectators = append(room.spectators[:i], room.spectators[i+1:]...)
				break
			}
		}
		room.mu.Unlock()
		return
	}

	defer room.mu.Unlock()
	slot := c.PlayerSlot - 1

	// Ignore stale disconnect events (e.g. from a replaced connection).
	if room.closed || room.Players[slot] != c {
		return
	}

	room.Players[slot] = nil
	room.RematchReady[slot] = false

	// Inform the opponent immediately so they know a reconnect attempt is underway.
	if opponent := room.Players[1-slot]; opponent != nil && room.Status != RoomWaiting {
		opponent.Send(model.ServerMessage{Type: model.MsgOpponentDisconnected})
	}

	// Finished rooms are cleaned up by finishTimer — no reconnect grace period needed.
	if room.Status == RoomFinished {
		return
	}

	// Start grace-period timer for both waiting and in-progress rooms so that
	// a page refresh or brief disconnect does not immediately kill the room.
	gen := room.connGen[slot]
	room.cleanupTimers[slot] = time.AfterFunc(h.reconnectGrace, func() {
		h.graceExpired(room, slot, gen)
	})
}

// graceExpired closes the room because the player in slot did not reconnect.
// If the game was under way and the opponent is still there, the opponent wins.
func (h *Hub) graceExpired(room *Room, slot, gen int) {
	room.mu.Lock()
	if room.closed || room.Players[slot] != nil || room.connGen[slot] != gen {
		room.mu.Unlock()
		return
	}
	room.closed = true
	opponent := room.Players[1-slot]
	gs := room.Game

	// Only rate games in which both players have made at least one move.
	started := gs.ToPlace[0] < 9 && gs.ToPlace[1] < 9
	if room.Status == RoomInProgress && opponent != nil && started {
		gs.Winner = int8(opponent.PlayerSlot)
		gs.Phase = game.PhaseOver
		gs.MustRemove = false
		room.Status = RoomFinished
		h.finishGame(room, reasonAbandoned)
	} else {
		msg := model.ServerMessage{Type: model.MsgOpponentLeft}
		if opponent != nil {
			opponent.Send(msg)
		}
		for _, s := range room.spectators {
			s.Send(msg)
		}
	}
	room.mu.Unlock()
	h.removeRoom(room.ID, "player did not reconnect")
}

// finishGame records the result and announces it together with the final board.
// room.mu must be held by caller.
func (h *Hub) finishGame(room *Room, reason string) {
	gs := room.Game
	if gs.Draw != "" {
		reason = gs.Draw
	}
	payload := &model.GameOverPayload{
		Winner: int(gs.Winner),
		Reason: reason,
		Stats:  []model.PlayerStats{},
	}

	// The winner comes first; in a draw the order does not matter.
	first, second := room.PlayerNames[0], room.PlayerNames[1]
	if gs.Winner == 2 {
		first, second = second, first
	}
	// Games against oneself are playable but not rated.
	if first != second {
		record := h.repo.RecordResult
		if gs.Winner == 0 {
			record = h.repo.RecordDraw
		}
		firstDelta, secondDelta, err := record(first, second)
		if err != nil {
			log.Printf("record result error: %v", err)
		}
		for _, p := range []struct {
			name  string
			delta int
		}{{first, firstDelta}, {second, secondDelta}} {
			if player, _ := h.repo.Get(p.name); player != nil {
				payload.Stats = append(payload.Stats, model.PlayerStats{
					Name: player.Name, Wins: player.Wins, Losses: player.Losses, Draws: player.Draws,
					Elo: player.Elo, EloDelta: p.delta,
				})
			}
		}
	}
	room.result = payload

	h.broadcastStateUnlocked(room)
	msg := model.ServerMessage{Type: model.MsgGameOver, Payload: payload}
	for _, p := range room.Players {
		if p != nil {
			p.Send(msg)
		}
	}
	for _, s := range room.spectators {
		s.Send(msg)
	}

	if room.closed {
		return // caller removes the room
	}
	// Keep the room alive so players can request a rematch.
	room.finishTimer = time.AfterFunc(h.finishTTL, func() { h.expireFinished(room) })
}

func (h *Hub) expireFinished(room *Room) {
	room.mu.Lock()
	if room.closed || room.Status != RoomFinished {
		room.mu.Unlock()
		return
	}
	room.closed = true
	room.mu.Unlock()
	h.removeRoom(room.ID, "finished")
}

// handleRematch processes a rematch request from a player in a finished room.
// room.mu must be held by caller.
func (h *Hub) handleRematch(room *Room, c *Client) {
	if room.Status != RoomFinished {
		return
	}
	slot := c.PlayerSlot - 1
	if room.RematchReady[slot] {
		return // already requested
	}
	room.RematchReady[slot] = true

	if room.RematchReady[0] && room.RematchReady[1] {
		// Both players want a rematch — reset the game in-place.
		// (Disconnecting clears RematchReady, so both are connected here.)
		if room.finishTimer != nil {
			room.finishTimer.Stop()
			room.finishTimer = nil
		}
		room.Game = game.NewGameState()
		room.Status = RoomInProgress
		room.StartedAt = time.Now()
		room.RematchReady = [2]bool{}
		room.result = nil
		h.sendGameStart(room)
		h.broadcastStateUnlocked(room)
		return
	}

	// Only this player has requested — notify the opponent.
	opponent := room.Players[1-slot]
	if opponent != nil {
		opponent.Send(model.ServerMessage{Type: model.MsgRematchOffer})
	}
}

// broadcastStateUnlocked sends the current state to everyone in the room.
// room.mu must be held by caller.
func (h *Hub) broadcastStateUnlocked(room *Room) {
	msg := model.ServerMessage{Type: model.MsgStateUpdate, Payload: room.Game}
	for _, p := range room.Players {
		if p != nil {
			p.Send(msg)
		}
	}
	for _, s := range room.spectators {
		s.Send(msg)
	}
}

// RoomExists returns true if the given room is waiting for a second player.
func (h *Hub) RoomExists(roomID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	r, ok := h.rooms[roomID]
	if !ok {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.Status == RoomWaiting && r.Tokens[1] == ""
}

// ListRooms returns info about all non-finished rooms.
func (h *Hub) ListRooms() []model.RoomInfo {
	h.mu.RLock()
	defer h.mu.RUnlock()

	rooms := slices.SortedFunc(maps.Values(h.rooms), func(a, b *Room) int {
		return a.CreatedAt.Compare(b.CreatedAt)
	})
	list := make([]model.RoomInfo, 0, len(rooms))
	for _, r := range rooms {
		r.mu.Lock()
		if r.Status == RoomFinished {
			r.mu.Unlock()
			continue
		}
		info := model.RoomInfo{
			ID:              r.ID,
			Player1:         r.PlayerNames[0],
			AllowSpectators: r.AllowSpectators,
			SpectatorCount:  len(r.spectators),
		}
		if r.Status == RoomInProgress {
			info.Status = "playing"
			info.Player2 = r.PlayerNames[1]
		} else {
			info.Status = "waiting"
		}
		r.mu.Unlock()
		list = append(list, info)
	}
	slices.SortStableFunc(list, func(a, b model.RoomInfo) int {
		return strings.Compare(b.Status, a.Status) // "waiting" before "playing"
	})
	return list
}

// RoomAllowsSpectators returns true if the room exists, is in progress, and allows spectators.
func (h *Hub) RoomAllowsSpectators(roomID string) bool {
	h.mu.RLock()
	r, ok := h.rooms[roomID]
	h.mu.RUnlock()
	if !ok {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.AllowSpectators && r.Status == RoomInProgress
}

// ConnectSpectator attaches a read-only WebSocket connection to a room.
func (h *Hub) ConnectSpectator(conn *websocket.Conn, roomID string) {
	h.mu.RLock()
	room, exists := h.rooms[roomID]
	h.mu.RUnlock()

	if !exists {
		closeWith(conn, closeGone, "room not found")
		return
	}

	room.mu.Lock()
	if room.closed || !room.AllowSpectators || room.Status != RoomInProgress {
		room.mu.Unlock()
		closeWith(conn, closeGone, "room not available")
		return
	}

	client := newSpectatorClient(conn, h, roomID)
	room.spectators = append(room.spectators, client)
	client.Send(spectatorStartMessage(room))
	client.Send(model.ServerMessage{Type: model.MsgStateUpdate, Payload: room.Game})
	room.mu.Unlock()

	go client.WritePump()
	go client.ReadPump()
}
