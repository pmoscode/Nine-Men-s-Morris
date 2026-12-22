package main

import (
	"embed"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/handler"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/hub"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/repository"
)

//go:embed templates/* static/*
var embeddedFiles embed.FS

func dbPath() string {
	if p := os.Getenv("DB_PATH"); p != "" {
		return p
	}
	return filepath.Join(".", "database", "muehle.db")
}

func port() string {
	if p := os.Getenv("PORT"); p != "" {
		return ":" + p
	}
	return ":8080"
}

// envList reads a comma-separated environment variable.
// Empty or unset returns nil.
func envList(name string) []string {
	var values []string
	for _, v := range strings.Split(os.Getenv(name), ",") {
		if t := strings.TrimSpace(v); t != "" {
			values = append(values, t)
		}
	}
	return values
}

func main() {
	db := dbPath()
	if err := os.MkdirAll(filepath.Dir(db), 0755); err != nil {
		log.Fatalf("db dir: %v", err)
	}
	repo, err := repository.NewPlayerRepository(db)
	if err != nil {
		log.Fatalf("db init: %v", err)
	}
	defer func() { _ = repo.Close() }()

	h := hub.New(repo)

	assets, err := handler.NewAssets(embeddedFiles, "static")
	if err != nil {
		log.Fatalf("static files: %v", err)
	}
	if _, err := assets.URL("css/app.css"); err != nil {
		log.Fatalf("%v – run \"task tw:build\" before building", err)
	}
	pageHandler, err := handler.NewPage(embeddedFiles, assets, repo, h)
	if err != nil {
		log.Fatalf("template init: %v", err)
	}

	lobbyHandler := handler.NewLobby(h, repo)
	upgrader := handler.NewUpgrader(envList("ALLOWED_ORIGINS"))
	wsHandler := handler.NewWS(h, upgrader)
	aiWSHandler := handler.NewAIWS(upgrader, repo)
	hsHandler := handler.NewHighscore(repo)

	r := gin.Default()
	if err := r.SetTrustedProxies(envList("TRUSTED_PROXIES")); err != nil {
		log.Fatalf("trusted proxies: %v", err)
	}

	r.Use(handler.SecurityHeaders())

	r.GET("/static/*filepath", assets.Serve)
	r.HEAD("/static/*filepath", assets.Serve)

	// Pages
	r.GET("/", pageHandler.Index)
	r.GET("/lobby", pageHandler.Lobby)
	r.GET("/game/:roomID", pageHandler.Game)
	r.GET("/spectate/:roomID", pageHandler.Spectate)
	r.GET("/ai", pageHandler.AI)
	r.GET("/highscores", pageHandler.Highscores)
	r.GET("/rules", pageHandler.Rules)

	// API (limits are per client IP)
	writes := r.Group("/api", handler.RateLimit(1, 60))
	writes.POST("/player/register", lobbyHandler.Register)
	writes.POST("/room/create", lobbyHandler.CreateRoom)
	writes.POST("/room/join/:roomID", lobbyHandler.JoinRoom)
	r.GET("/api/rooms", lobbyHandler.ListRooms)
	r.GET("/api/highscores", hsHandler.List)

	// WebSocket
	sockets := r.Group("/", handler.RateLimit(2, 120))
	sockets.GET("/ws/:roomID", wsHandler.Handle)
	sockets.GET("/ws/:roomID/spectate", wsHandler.HandleSpectator)
	sockets.GET("/ai/ws", aiWSHandler.Handle)

	addr := port()
	log.Printf("Nine Men's Morris server listening on %s", addr)
	// WebSocket connections are hijacked and manage their own deadlines.
	srv := &http.Server{
		Addr:              addr,
		Handler:           r.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}
