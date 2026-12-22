package handler

import (
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/repository"
)

const (
	nameCookie  = "player_name"
	tokenCookie = "player_token"

	yearSeconds = 60 * 60 * 24 * 365
	weekSeconds = 60 * 60 * 24 * 7
)

// setCookie sets a cookie that scripts cannot read.
func setCookie(c *gin.Context, name, value string, maxAge int) {
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(name, value, maxAge, "/", "", true, true)
}

// currentPlayer returns the player name if the request proves ownership of it.
func currentPlayer(c *gin.Context, repo *repository.PlayerRepository) (string, bool) {
	name, _ := c.Cookie(nameCookie)
	token, _ := c.Cookie(tokenCookie)
	ok, err := repo.Authenticate(name, token)
	if err != nil {
		log.Printf("authenticate player: %v", err)
		return "", false
	}
	if !ok {
		return "", false
	}
	return name, true
}

// safeNext returns next if it is a path on this site, otherwise the lobby.
func safeNext(next string) string {
	const fallback = "/lobby"
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.Contains(next, `\`) {
		return fallback
	}
	// url.Parse also rejects control characters, which browsers would strip.
	if u, err := url.Parse(next); err != nil || u.IsAbs() || u.Host != "" {
		return fallback
	}
	return next
}

// redirectToLogin asks for a name and returns to the current page afterwards.
func redirectToLogin(c *gin.Context) {
	c.Redirect(http.StatusFound, "/?next="+url.QueryEscape(c.Request.URL.RequestURI()))
}
