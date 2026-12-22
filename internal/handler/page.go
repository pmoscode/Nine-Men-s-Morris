package handler

import (
	"bytes"
	"compress/gzip"
	"html/template"
	"io/fs"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/game"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/hub"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/repository"
)

// BoardPos is a board position passed to the game template.
type BoardPos struct {
	I, X, Y int
}

// BoardLine connects two adjacent board positions.
type BoardLine struct {
	X1, Y1, X2, Y2 int
}

type PageHandler struct {
	tmpls map[string]*template.Template
	repo  *repository.PlayerRepository
	hub   *hub.Hub
}

func NewPage(embeddedFS fs.FS, assets *Assets, repo *repository.PlayerRepository, h *hub.Hub) (*PageHandler, error) {
	pages := []string{"index", "lobby", "game", "highscores", "rules"}
	funcs := template.FuncMap{
		"asset": assets.URL,
		"place": func(rank int, player *standing, byElo bool) gin.H {
			return gin.H{"Rank": rank, "Player": player, "ByElo": byElo, "First": rank == 1}
		},
	}
	tmpls := make(map[string]*template.Template, len(pages))

	for _, name := range pages {
		t, err := template.New("").Funcs(funcs).ParseFS(embeddedFS,
			"templates/layout.html",
			"templates/board.html",
			"templates/"+name+".html",
		)
		if err != nil {
			return nil, err
		}
		tmpls[name] = t
	}
	return &PageHandler{tmpls: tmpls, repo: repo, hub: h}, nil
}

func (h *PageHandler) render(c *gin.Context, page string, data gin.H) {
	// Render completely before sending, so an error never yields half a page.
	var html bytes.Buffer
	data["Page"] = page
	if err := h.tmpls[page].ExecuteTemplate(&html, "layout", data); err != nil {
		_ = c.Error(err)
		c.Status(http.StatusInternalServerError)
		return
	}

	// Pages contain the player's name and room token.
	c.Header("Cache-Control", "private, no-cache")
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Header("Vary", "Accept-Encoding")
	c.Status(http.StatusOK)
	if !acceptsGzip(c.Request) {
		_, _ = c.Writer.Write(html.Bytes())
		return
	}
	c.Header("Content-Encoding", "gzip")
	w := gzip.NewWriter(c.Writer)
	_, _ = w.Write(html.Bytes())
	_ = w.Close()
}

func (h *PageHandler) Index(c *gin.Context) {
	if _, ok := currentPlayer(c, h.repo); ok {
		c.Redirect(http.StatusFound, safeNext(c.Query("next")))
		return
	}
	h.render(c, "index", gin.H{
		"Invited":   strings.HasPrefix(c.Query("next"), "/game/"),
		"Diagram":   startDiagram,
		"Positions": boardPositions(),
		"Lines":     boardLines(),
	})
}

func (h *PageHandler) Lobby(c *gin.Context) {
	name, ok := currentPlayer(c, h.repo)
	if !ok {
		c.Redirect(http.StatusFound, "/")
		return
	}
	h.render(c, "lobby", gin.H{
		"PlayerName": name,
		"RoomGone":   c.Query("gone") != "",
		"Levels": []gin.H{ // the stronger, the more stones: hard has a mill
			{"ID": "easy", "Name": "Easy", "Stones": 1},
			{"ID": "medium", "Name": "Medium", "Stones": 2},
			{"ID": "hard", "Name": "Hard", "Stones": 3},
		},
	})
}

func boardPositions() []BoardPos {
	positions := make([]BoardPos, len(game.SVGPositions))
	for i, p := range game.SVGPositions {
		positions[i] = BoardPos{I: i, X: p[0], Y: p[1]}
	}
	return positions
}

func boardLines() []BoardLine {
	lines := make([]BoardLine, len(game.Lines))
	for i, l := range game.Lines {
		a, b := game.SVGPositions[l[0]], game.SVGPositions[l[1]]
		lines[i] = BoardLine{X1: a[0], Y1: a[1], X2: b[0], Y2: b[1]}
	}
	return lines
}

func (h *PageHandler) Game(c *gin.Context) {
	name, ok := currentPlayer(c, h.repo)
	if !ok {
		redirectToLogin(c)
		return
	}

	roomID := c.Param("roomID")
	cookieName := "room_token_" + roomID
	token, _ := c.Cookie(cookieName)

	if token == "" {
		// Player arrived via share link – auto-join server-side before rendering.
		token, ok = h.hub.JoinRoom(roomID, name)
		if !ok {
			c.Redirect(http.StatusFound, "/lobby?gone=1")
			return
		}
		setCookie(c, cookieName, token, weekSeconds)
	}

	h.render(c, "game", gin.H{
		"PlayerName":   name,
		"RoomID":       roomID,
		"Token":        token,
		"Positions":    boardPositions(),
		"Lines":        boardLines(),
		"Spectator":    false,
		"AIDifficulty": "",
	})
}

func (h *PageHandler) Spectate(c *gin.Context) {
	roomID := c.Param("roomID")
	if !h.hub.RoomAllowsSpectators(roomID) {
		c.Redirect(http.StatusFound, "/lobby?gone=1")
		return
	}
	playerName, _ := currentPlayer(c, h.repo)
	h.render(c, "game", gin.H{
		"PlayerName":   playerName,
		"RoomID":       roomID,
		"Token":        "",
		"Positions":    boardPositions(),
		"Lines":        boardLines(),
		"Spectator":    true,
		"AIDifficulty": "",
	})
}

func (h *PageHandler) AI(c *gin.Context) {
	name, ok := currentPlayer(c, h.repo)
	if !ok {
		redirectToLogin(c)
		return
	}
	h.render(c, "game", gin.H{
		"PlayerName":   name,
		"RoomID":       "",
		"Token":        "",
		"Positions":    boardPositions(),
		"Lines":        boardLines(),
		"Spectator":    false,
		"AIDifficulty": parseDifficulty(c.Query("difficulty")),
	})
}

func (h *PageHandler) Rules(c *gin.Context) {
	h.render(c, "rules", gin.H{
		"Positions":     boardPositions(),
		"Lines":         boardLines(),
		"Placing":       placingDiagram,
		"Moving":        movingDiagram,
		"Flying":        flyingDiagram,
		"Mill":          millDiagram,
		"Blocked":       blockedDiagram,
		"MaxQuietMoves": game.MaxQuietMoves,
	})
}
