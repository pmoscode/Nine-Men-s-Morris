package handler

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/hub"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/model"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/repository"
)

type LobbyHandler struct {
	hub  *hub.Hub
	repo *repository.PlayerRepository
}

func NewLobby(h *hub.Hub, repo *repository.PlayerRepository) *LobbyHandler {
	return &LobbyHandler{hub: h, repo: repo}
}

func (h *LobbyHandler) Register(c *gin.Context) {
	var body struct {
		Name string `json:"name" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Name required"})
		return
	}

	name := strings.TrimSpace(body.Name)
	if name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Name must not be empty"})
		return
	}
	if utf8.RuneCountInString(name) > 30 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Name too long (max. 30 characters)"})
		return
	}

	currentToken, _ := c.Cookie(tokenCookie)
	token, err := h.repo.Claim(name, currentToken)
	if errors.Is(err, repository.ErrNameTaken) {
		c.JSON(http.StatusConflict, gin.H{"error": "This name is already taken"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Database error"})
		return
	}

	setCookie(c, nameCookie, name, yearSeconds)
	setCookie(c, tokenCookie, token, yearSeconds)
	c.JSON(http.StatusOK, gin.H{"name": name})
}

func (h *LobbyHandler) CreateRoom(c *gin.Context) {
	name, ok := currentPlayer(c, h.repo)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Please enter your name first"})
		return
	}

	var body struct {
		AllowSpectators bool `json:"allowSpectators"`
	}
	_ = c.ShouldBindJSON(&body) // optional body; ignore binding errors

	roomID, token, ok := h.hub.CreateRoom(name, body.AllowSpectators)
	if !ok {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Too many open rooms, try again later"})
		return
	}
	setCookie(c, "room_token_"+roomID, token, weekSeconds)
	c.JSON(http.StatusOK, gin.H{"roomID": roomID, "token": token})
}

func (h *LobbyHandler) ListRooms(c *gin.Context) {
	rooms := h.hub.ListRooms()
	if rooms == nil {
		rooms = []model.RoomInfo{}
	}
	c.JSON(http.StatusOK, rooms)
}

func (h *LobbyHandler) JoinRoom(c *gin.Context) {
	name, ok := currentPlayer(c, h.repo)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Please enter your name first"})
		return
	}

	roomID := c.Param("roomID")
	token, ok := h.hub.JoinRoom(roomID, name)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "Room not found or already full"})
		return
	}

	setCookie(c, "room_token_"+roomID, token, weekSeconds)
	c.JSON(http.StatusOK, gin.H{"roomID": roomID, "token": token})
}
