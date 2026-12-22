package handler

import (
	"encoding/json"
	"log"
	"net/http"
	"runtime"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	aiengine "github.com/pmoscode/Nine-Men-s-Morris/internal/ai"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/game"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/model"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/repository"
)

const (
	aiWriteWait  = 10 * time.Second
	aiPongWait   = 60 * time.Second
	aiMoveTime   = 450 * time.Millisecond // minimum, so the player can follow the moves
	aiPingPeriod = (aiPongWait * 9) / 10

	maxAISessions      = 200
	maxAISessionsPerIP = 20
)

// AIWSHandler creates single-player AI game sessions over WebSocket.
type AIWSHandler struct {
	upgrader *websocket.Upgrader
	repo     *repository.PlayerRepository
	sessions *sessionLimiter
	searches chan struct{} // bounds the number of concurrent move searches
}

func NewAIWS(upgrader *websocket.Upgrader, repo *repository.PlayerRepository) *AIWSHandler {
	return &AIWSHandler{
		upgrader: upgrader,
		repo:     repo,
		sessions: &sessionLimiter{
			perIP:    map[string]int{},
			maxTotal: maxAISessions,
			maxPerIP: maxAISessionsPerIP,
		},
		// Leave CPU time for multiplayer games.
		searches: make(chan struct{}, max(1, runtime.NumCPU()/2)),
	}
}

func (h *AIWSHandler) Handle(c *gin.Context) {
	difficulty := parseDifficulty(c.Query("difficulty"))
	player, _ := currentPlayer(c, h.repo) // empty: play without being counted

	ip := c.ClientIP()
	if !h.sessions.acquire(ip) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Too many AI games"})
		return
	}

	conn, err := h.upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		h.sessions.release(ip)
		return
	}

	s := &aiSession{
		gs:         game.NewGameState(),
		repo:       h.repo,
		player:     player,
		difficulty: difficulty,
		aiPlayer:   2, // human is always player 1
		level:      aiLevel(difficulty),
		conn:       conn,
		send:       make(chan []byte, 64),
		searches:   h.searches,
	}

	go s.writePump()
	go func() {
		defer h.sessions.release(ip)
		s.readPump()
	}()
}

// parseDifficulty falls back to medium for unknown values.
func parseDifficulty(value string) string {
	if slices.Contains(model.Difficulties, value) {
		return value
	}
	return "medium"
}

func aiLevel(difficulty string) aiengine.Level {
	switch difficulty {
	case "easy":
		return aiengine.Level{Depth: 2, Blunder: 0.4}
	case "hard":
		return aiengine.Level{Depth: 20, Time: 300 * time.Millisecond}
	default: // medium
		return aiengine.Level{Depth: 3}
	}
}

func difficultyLabel(d string) string {
	switch d {
	case "easy":
		return "Easy"
	case "hard":
		return "Hard"
	default:
		return "Medium"
	}
}

// ── AI session ────────────────────────────────────────────────────────────────

type aiSession struct {
	gs         *game.GameState
	repo       *repository.PlayerRepository
	player     string // registered name of the human, empty if unknown
	difficulty string
	aiPlayer   int8
	level      aiengine.Level
	conn       *websocket.Conn
	send       chan []byte
	searches   chan struct{}
}

func (s *aiSession) enqueue(msg model.ServerMessage) {
	data, err := json.Marshal(msg)
	if err != nil {
		log.Printf("ai marshal: %v", err)
		return
	}
	select {
	case s.send <- data:
	default:
		log.Printf("ai send buffer full, dropping")
	}
}

func (s *aiSession) sendState() {
	s.enqueue(model.ServerMessage{Type: model.MsgStateUpdate, Payload: s.gs})
}

// finishGame counts the game for the player and announces the result.
func (s *aiSession) finishGame() {
	if s.player != "" {
		outcome := model.Won
		switch s.gs.Winner {
		case 0:
			outcome = model.Drawn
		case s.aiPlayer:
			outcome = model.Lost
		}
		if err := s.repo.RecordAIResult(s.player, s.difficulty, outcome); err != nil {
			log.Printf("record ai result: %v", err)
		}
	}
	s.enqueue(model.ServerMessage{
		Type: model.MsgGameOver,
		Payload: model.GameOverPayload{
			Winner: int(s.gs.Winner),
			Reason: s.gs.Draw,
			Stats:  []model.PlayerStats{},
		},
	})
}

// readPump is the main game loop for an AI session.
func (s *aiSession) readPump() {
	defer func() { _ = s.conn.Close() }()

	s.conn.SetReadLimit(512)
	if err := s.conn.SetReadDeadline(time.Now().Add(aiPongWait)); err != nil {
		return
	}
	s.conn.SetPongHandler(func(string) error {
		return s.conn.SetReadDeadline(time.Now().Add(aiPongWait))
	})

	// Send game start immediately — no waiting for a second player.
	s.enqueue(model.ServerMessage{
		Type: model.MsgGameStart,
		Payload: model.GameStartPayload{
			YourPlayer: 1,
			Opponent:   "KI (" + difficultyLabel(s.difficulty) + ")",
			StartedAt:  time.Now().Unix(),
		},
	})
	s.sendState()

	for {
		_, raw, err := s.conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseAbnormalClosure) {
				log.Printf("ai ws read: %v", err)
			}
			return
		}
		if s.gs.Phase == game.PhaseOver {
			continue // game already ended, ignore stray messages
		}
		var msg model.ClientMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		s.handleHumanMove(msg)
	}
}

func (s *aiSession) writePump() {
	ticker := time.NewTicker(aiPingPeriod)
	defer func() {
		ticker.Stop()
		_ = s.conn.Close()
	}()
	for {
		select {
		case data, ok := <-s.send:
			if err := s.conn.SetWriteDeadline(time.Now().Add(aiWriteWait)); err != nil {
				return
			}
			if !ok {
				_ = s.conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}
			if err := s.conn.WriteMessage(websocket.TextMessage, data); err != nil {
				return
			}
		case <-ticker.C:
			if err := s.conn.SetWriteDeadline(time.Now().Add(aiWriteWait)); err != nil {
				return
			}
			if err := s.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

func (s *aiSession) handleHumanMove(msg model.ClientMessage) {
	human := int8(1)
	var errMsg string

	switch msg.Type {
	case "place":
		errMsg = game.ApplyPlace(s.gs, msg.Pos, human)
	case "move":
		errMsg = game.ApplyMove(s.gs, msg.From, msg.To, human)
	case "remove":
		errMsg = game.ApplyRemove(s.gs, msg.Pos, human)
	default:
		return
	}

	if errMsg != "" {
		s.enqueue(model.ServerMessage{
			Type:    model.MsgError,
			Payload: map[string]string{"message": errMsg},
		})
		return
	}

	s.sendState()

	if s.gs.Phase == game.PhaseOver {
		s.finishGame()
		return
	}

	// Let the AI respond for as long as it is its turn
	// (handles the case where the AI closes a mill and must also remove).
	for s.gs.Phase != game.PhaseOver && s.gs.Turn == s.aiPlayer {
		start := time.Now()
		s.searches <- struct{}{}
		move := aiengine.BestMove(s.gs, s.level)
		<-s.searches
		time.Sleep(aiMoveTime - time.Since(start))

		switch move.Type {
		case "place":
			game.ApplyPlace(s.gs, move.Pos, s.aiPlayer)
		case "move":
			game.ApplyMove(s.gs, move.From, move.To, s.aiPlayer)
		case "remove":
			game.ApplyRemove(s.gs, move.Pos, s.aiPlayer)
		}

		s.sendState()

		if s.gs.Phase == game.PhaseOver {
			s.finishGame()
			return
		}
	}
}
