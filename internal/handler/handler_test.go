package handler

import (
	"compress/gzip"
	"fmt"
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
	"github.com/pmoscode/Nine-Men-s-Morris/internal/game"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/hub"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/model"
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

func newTestPage(t *testing.T) *PageHandler {
	t.Helper()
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
	return page
}

func TestGamePageRendersBoard(t *testing.T) {
	page := newTestPage(t)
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

func highscoreFixture() []model.Player {
	ai := func(wins, losses int) map[string]model.Record {
		return map[string]model.Record{"hard": {Wins: wins, Losses: losses}}
	}
	return []model.Player{ // as returned by List: sorted by ELO
		{Name: "ann", Elo: 1300, Record: model.Record{Wins: 5}, AI: ai(1, 0)},
		{Name: "only-ai", Elo: 1200, AI: ai(3, 9)},
		{Name: "idle", Elo: 1200},
		{Name: "bob", Elo: 1180, Record: model.Record{Losses: 2}},
		{Name: "cem", Elo: 1100, Record: model.Record{Losses: 5, Draws: 1}, AI: ai(1, 4)},
	}
}

func TestHighscoreRanking(t *testing.T) {
	for by, want := range map[string]struct {
		order    string
		complete bool
	}{
		"":        {"1 ann, 2 bob, 3 cem, 0 only-ai", true},
		"unknown": {"1 ann, 2 bob, 3 cem, 0 only-ai", true},
		"hard":    {"1 only-ai, 2 ann, 3 cem, 0 bob", true},
		"easy":    {"0 ann, 0 bob, 0 cem, 0 only-ai", false},
	} {
		view := newHighscores(highscoreFixture(), by, "bob")
		var got []string
		for _, s := range view.Standings {
			got = append(got, fmt.Sprintf("%d %s", s.Rank, s.Name))
			if s.You != (s.Name == "bob") {
				t.Errorf("by %q: wrong own row %q", by, s.Name)
			}
		}
		if order := strings.Join(got, ", "); order != want.order {
			t.Errorf("by %q: got %s, want %s", by, order, want.order)
		}
		if view.Complete != want.complete {
			t.Errorf("by %q: complete = %v", by, view.Complete)
		}
		if first := view.Podium[1]; want.complete && (first == nil || first.Rank != 1) {
			t.Errorf("by %q: the winner belongs in the middle, got %+v", by, first)
		}
	}
}

func TestPodiumTakesAWin(t *testing.T) {
	view := newHighscores([]model.Player{
		{Name: "ann", AI: map[string]model.Record{"easy": {Wins: 1}}},
		{Name: "bob", AI: map[string]model.Record{"easy": {Draws: 1}}},
		{Name: "cem", AI: map[string]model.Record{"easy": {Losses: 1}}},
	}, "easy", "")
	if view.Podium[1] == nil || view.Podium[0] != nil || view.Podium[2] != nil || view.Complete {
		t.Errorf("only ann belongs on the podium: %+v", view.Podium)
	}
	if len(view.Standings) != 3 || view.Standings[2].Rank != 3 {
		t.Errorf("everybody keeps their rank in the list: %+v", view.Standings)
	}
}

func TestHighscorePageRenders(t *testing.T) {
	page := newTestPage(t)
	for name, players := range map[string][]model.Player{"empty": nil, "players": highscoreFixture(), "two": highscoreFixture()[:2]} {
		for _, by := range opponents {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/highscores", nil)
			page.render(c, "highscores", gin.H{"Board": newHighscores(players, by.ID, "ann")})
			if len(c.Errors) > 0 {
				t.Fatalf("%s by %s: %v", name, by.ID, c.Errors)
			}
			if got := strings.Count(w.Body.String(), `class="podium-place`); got != 3 {
				t.Errorf("%s by %s: got %d places", name, by.ID, got)
			}
			if strings.Contains(w.Body.String(), "ZgotmplZ") {
				t.Errorf("%s by %s: template rejected a value", name, by.ID)
			}
		}
	}
}

func TestAIGameIsCounted(t *testing.T) {
	repo, err := repository.NewPlayerRepository(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = repo.Close() }()
	if _, err := repo.Claim("ann", ""); err != nil {
		t.Fatal(err)
	}

	for _, winner := range []int8{1, 1, 0, 2} {
		s := &aiSession{
			gs:   &game.GameState{Phase: game.PhaseOver, Winner: winner},
			repo: repo, player: "ann", difficulty: "medium", aiPlayer: 2,
			send: make(chan []byte, 1),
		}
		s.finishGame()
		if len(s.send) != 1 {
			t.Error("result was not announced")
		}
		s.player = "" // not logged in: must not fail
		<-s.send
		s.finishGame()
	}
	players, err := repo.List()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := players[0].AI["medium"], (model.Record{Wins: 2, Draws: 1, Losses: 1}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestParseDifficulty(t *testing.T) {
	for value, want := range map[string]string{"easy": "easy", "hard": "hard", "": "medium", "x": "medium"} {
		if got := parseDifficulty(value); got != want {
			t.Errorf("%q: got %q, want %q", value, got, want)
		}
	}
}

// getPage requests a page like a browser would, with the given cookies.
func getPage(t *testing.T, handle gin.HandlerFunc, target string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c, engine := gin.CreateTestContext(w)
	engine.GET("/*path", handle)
	c.Request = httptest.NewRequest(http.MethodGet, target, nil)
	for _, cookie := range cookies {
		c.Request.AddCookie(cookie)
	}
	engine.ServeHTTP(w, c.Request)
	return w
}

func TestStaticPagesRender(t *testing.T) {
	page := newTestPage(t)
	for name, tc := range map[string]struct {
		handle   gin.HandlerFunc
		target   string
		want     string
		diagrams int
	}{
		"start":      {page.Index, "/", "Play a friend or the computer", 1},
		"invitation": {page.Index, "/?next=%2Fgame%2Fabc", "You have been invited", 1},
		"rules":      {page.Rules, "/rules", "for 50 moves", 5},
	} {
		w := getPage(t, tc.handle, tc.target)
		body := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(body, tc.want) {
			t.Errorf("%s: status %d, %q missing", name, w.Code, tc.want)
		}
		if got := strings.Count(body, "board-art diagram"); got != tc.diagrams {
			t.Errorf("%s: got %d diagrams, want %d", name, got, tc.diagrams)
		}
		if strings.Contains(body, "ZgotmplZ") {
			t.Errorf("%s: template rejected a value", name)
		}
	}
}

func TestLobbyExplainsUnavailableGame(t *testing.T) {
	repo, err := repository.NewPlayerRepository(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = repo.Close() }()
	token, err := repo.Claim("ann", "")
	if err != nil {
		t.Fatal(err)
	}
	cookies := []*http.Cookie{{Name: nameCookie, Value: "ann"}, {Name: tokenCookie, Value: token}}
	page := newTestPage(t)
	page.repo, page.hub = repo, hub.New(repo)

	target := getPage(t, page.Game, "/game/nope", cookies...).Header().Get("Location")
	if target != "/lobby?gone=1" {
		t.Fatalf("got redirect to %q", target)
	}
	const notice = "That game is not open to you"
	if !strings.Contains(getPage(t, page.Lobby, target, cookies...).Body.String(), notice) {
		t.Error("the lobby does not explain why the game did not open")
	}
	if strings.Contains(getPage(t, page.Lobby, "/lobby", cookies...).Body.String(), notice) {
		t.Error("notice shown without a reason")
	}
}

func TestDiagramsShowTheRules(t *testing.T) {
	positions := func(list []BoardPos) string {
		var out []string
		for _, p := range list {
			out = append(out, fmt.Sprint(p.I))
		}
		return strings.Join(out, " ")
	}
	if got := positions(movingDiagram.Targets); got != "1 8 17" {
		t.Errorf("moving: got targets %s", got)
	}
	if got, want := len(flyingDiagram.Targets), 24-3-5; got != want {
		t.Errorf("flying: got %d targets, want %d", got, want)
	}
	if got := positions(millDiagram.Removable); got != "19 1" {
		t.Errorf("mill: got removable %s", got)
	}
	if len(millDiagram.Mills) != 2 {
		t.Errorf("mill: got %d mills, want one per player", len(millDiagram.Mills))
	}
	if moves := game.ValidMoves(blockedDiagram.state, 1); len(moves) != 0 {
		t.Errorf("blocked: white can still move: %v", moves)
	}
}

func TestNameLengthCountsCharacters(t *testing.T) {
	repo, err := repository.NewPlayerRepository(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = repo.Close() }()
	for name, want := range map[string]int{
		strings.Repeat("ü", 30): http.StatusOK,
		strings.Repeat("ü", 31): http.StatusBadRequest,
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"`+name+`"}`))
		NewLobby(nil, repo).Register(c)
		if w.Code != want {
			t.Errorf("%d characters: got %d, want %d", len([]rune(name)), w.Code, want)
		}
	}
}
