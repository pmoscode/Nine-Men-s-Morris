package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/hub"
)

type WSHandler struct {
	hub      *hub.Hub
	upgrader *websocket.Upgrader
}

func NewWS(h *hub.Hub, upgrader *websocket.Upgrader) *WSHandler {
	return &WSHandler{hub: h, upgrader: upgrader}
}

func (h *WSHandler) Handle(c *gin.Context) {
	roomID := c.Param("roomID")
	token := c.Query("token")

	if token == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Token fehlt"})
		return
	}

	conn, err := h.upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}

	h.hub.Connect(conn, roomID, token)
}

func (h *WSHandler) HandleSpectator(c *gin.Context) {
	roomID := c.Param("roomID")

	conn, err := h.upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}

	h.hub.ConnectSpectator(conn, roomID)
}
