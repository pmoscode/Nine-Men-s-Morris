package handler

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/hub"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/repository"
)

func TestSafeNext(t *testing.T) {
	for next, want := range map[string]string{
		"/ai?difficulty=hard":     "/ai?difficulty=hard",
		"/game/abc123":            "/game/abc123",
		"":                        "/lobby",
		"lobby":                   "/lobby",
		"https://evil.example":    "/lobby",
		"//evil.example":          "/lobby",
		`/\evil.example`:          "/lobby",
		"/\t/evil.example":        "/lobby",
		"javascript:alert(1)":     "/lobby",
		" javascript:alert(1)":    "/lobby",
		"JaVaScRiPt:alert(1)//ab": "/lobby",
	} {
		if got := safeNext(next); got != want {
			t.Errorf("safeNext(%q) = %q, want %q", next, got, want)
		}
	}
}

func TestUpgraderOrigin(t *testing.T) {
	up := NewUpgrader([]string{"https://muehle.example.com/"})
	for origin, want := range map[string]bool{
		"":                           true,
		"http://localhost:8080":      true,
		"https://muehle.example.com": true,
		"https://evil.example":       false,
		"http://localhost:9999":      false,
		"null":                       false,
	} {
		r := httptest.NewRequest(http.MethodGet, "http://localhost:8080/ai/ws", nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if got := up.CheckOrigin(r); got != want {
			t.Errorf("origin %q: got %v, want %v", origin, got, want)
		}
	}
}

func TestRateLimiter(t *testing.T) {
	l := &rateLimiter{buckets: map[string]*bucket{}, perSecond: 1, burst: 2}
	now := time.Now()
	for i, want := range []bool{true, true, false} {
		if got := l.allow("a", now); got != want {
			t.Errorf("request %d: got %v, want %v", i+1, got, want)
		}
	}
	if !l.allow("b", now) {
		t.Error("clients must not share a bucket")
	}
	if !l.allow("a", now.Add(time.Second)) {
		t.Error("bucket not refilled")
	}
	l.allow("c", now.Add(5*time.Minute))
	if len(l.buckets) != 1 {
		t.Errorf("idle clients not forgotten: %d buckets", len(l.buckets))
	}
}

func TestSessionLimiter(t *testing.T) {
	l := &sessionLimiter{perIP: map[string]int{}, maxTotal: 3, maxPerIP: 2}
	for i, want := range []bool{true, true, false} {
		if got := l.acquire("a"); got != want {
			t.Errorf("session %d: got %v, want %v", i+1, got, want)
		}
	}
	if !l.acquire("b") || l.acquire("c") {
		t.Error("total limit not enforced")
	}
	l.release("a")
	if !l.acquire("c") {
		t.Error("released session not reusable")
	}
}

func TestPlayerIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo, err := repository.NewPlayerRepository(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = repo.Close() }()
	lobby := NewLobby(hub.New(repo), repo)
	r := gin.New()
	r.POST("/register", lobby.Register)
	r.POST("/create", lobby.CreateRoom)

	post := func(path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"name":"alice"}`))
		for _, c := range cookies {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	first := post("/register")
	if first.Code != http.StatusOK {
		t.Fatalf("register: %d", first.Code)
	}
	cookies := first.Result().Cookies()
	for _, c := range cookies {
		if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode {
			t.Errorf("cookie %s lacks protection: %+v", c.Name, c)
		}
	}
	if got := post("/register").Code; got != http.StatusConflict {
		t.Errorf("foreign name: got %d, want 409", got)
	}
	if got := post("/create", &http.Cookie{Name: nameCookie, Value: "alice"}).Code; got != http.StatusUnauthorized {
		t.Errorf("name without token: got %d, want 401", got)
	}
	if got := post("/create", cookies...).Code; got != http.StatusOK {
		t.Errorf("owner: got %d, want 200", got)
	}
}

func TestGamePageRendersBoard(t *testing.T) {
	gin.SetMode(gin.TestMode)
	assets, err := NewAssets(os.DirFS("../.."), "static")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := assets.files["css/app.css"]; !ok { // generated, may be missing here
		assets.files["css/app.css"] = &asset{version: "test"}
	}
	page, err := NewPage(os.DirFS("../.."), assets, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/ai", nil)
	page.render(c, "game", gin.H{"Positions": boardPositions(), "Lines": boardLines()})
	if len(c.Errors) > 0 {
		t.Fatal(c.Errors)
	}
	for class, want := range map[string]int{`class="hit"`: 24, `class="mark"`: 24, `class="hole"`: 24, "<line ": 32} {
		if got := strings.Count(w.Body.String(), class); got != want {
			t.Errorf("%s: got %d, want %d", class, got, want)
		}
	}
}

func TestAssets(t *testing.T) {
	gin.SetMode(gin.TestMode)
	script := strings.Repeat("console.log(1);", 100)
	assets, err := NewAssets(fstest.MapFS{
		"static/js/a.js":   {Data: []byte(script)},
		"static/f.woff2":   {Data: []byte("\x01\x02\x03")},
		"templates/x.html": {Data: []byte("secret")},
	}, "static")
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.GET("/static/*filepath", assets.Serve)
	get := func(url string, header ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, url, nil)
		for i := 0; i < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	url, err := assets.URL("js/a.js")
	if err != nil {
		t.Fatal(err)
	}
	w := get(url)
	if w.Code != http.StatusOK || w.Body.String() != script || w.Header().Get("Cache-Control") != cacheForever {
		t.Errorf("versioned: got %d, %v", w.Code, w.Header())
	}

	w = get(url, "Accept-Encoding", "br, gzip")
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	if body, err := io.ReadAll(zr); err != nil || string(body) != script {
		t.Errorf("gzip: wrong content (%v)", err)
	}
	etag := w.Header().Get("ETag")

	if w = get(url, "Accept-Encoding", "gzip;q=0"); w.Header().Get("Content-Encoding") != "" {
		t.Error("gzip sent although refused")
	}
	if w = get("/static/js/a.js", "Accept-Encoding", "gzip", "If-None-Match", etag); w.Code != http.StatusNotModified || w.Header().Get("Cache-Control") != cacheRevalidate {
		t.Errorf("unversioned: got %d, %v", w.Code, w.Header())
	}
	if w = get("/static/js/a.js?v=old"); w.Header().Get("Cache-Control") != cacheRevalidate {
		t.Error("outdated version must not be cached for good")
	}
	if w = get("/static/f.woff2", "Accept-Encoding", "gzip"); w.Header().Get("Content-Encoding") != "" || w.Header().Get("Content-Type") != "font/woff2" {
		t.Errorf("font: got %v", w.Header())
	}
	for _, path := range []string{"/static/", "/static/js", "/static/../templates/x.html"} {
		if w = get(path); w.Code != http.StatusNotFound {
			t.Errorf("%s: got %d, want 404", path, w.Code)
		}
	}
	if _, err := assets.URL("missing.js"); err == nil {
		t.Error("expected an error for an unknown file")
	}
}
