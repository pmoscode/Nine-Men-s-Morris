# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

Browser-based Nine Men's Morris (Mühle) game — a fully self-contained Go binary with an embedded frontend. Supports multiplayer (WebSocket), single-player vs. AI, spectator mode, a persistent SQLite highscore backend, and rematch functionality.

## Commands

All tasks are managed via [Task](https://taskfile.dev) (`task`):

```bash
task tw:install   # Download TailwindCSS standalone binary to bin/ (auto-detected OS/arch)
task tw:build     # Generate static/css/app.css (minified, one-shot)
task tw:watch     # Regenerate CSS on file changes (development)
task build        # Build Go binary to bin/muehle (runs tw:build first)
task run          # Run the app locally on :8080 (runs tw:build first)
task test         # Run all tests
task lint         # Run golangci-lint
task tidy         # go mod tidy
task check        # gofmt check, go vet, golangci-lint, all tests
task tag:patch    # Release x.y.Z+1: upgrade deps, check, then tag and push main + tag (publishes the Docker image)
task tag:minor    # Release x.Y+1.0: same
```

Run a single test package:
```bash
go test ./internal/game/...
go test ./internal/ai/...
```

Run a single test by name:
```bash
go test -run TestFormsMill ./internal/game/...
```

**CSS must be built before running** — `static/css/app.css` is embedded into the binary at compile time via `embed.FS`. The `bin/tailwindcss` binary is not committed to git; run `task tw:install` first.

## Architecture

### Self-Contained Embedding

All templates, CSS, and JS are embedded into the Go binary at build time:
```go
//go:embed templates/* static/*
var embeddedFiles embed.FS
```
This means `static/css/app.css` must exist before `go build`.

`handler.Assets` serves `static/` from memory (gzip, `ETag`). Always reference files in templates with `{{asset "js/game.js"}}`: it adds a content hash, which lets browsers cache them for good.

### Request Lifecycle

```
HTTP/WebSocket → Gin router (main.go) → Handler (internal/handler/) → Hub or Repository
```

- **`internal/hub/`** — In-memory room registry (`Hub`, mutex-protected map). A `Room` holds two `Client` pointers, game state, and spectator list. All concurrent access is guarded by `hub.mu` (RWMutex) for the map and `room.mu` (Mutex) for per-room state.
- **`internal/game/`** — Pure game logic, no I/O. `board.go` defines the 24-position layout and adjacency. `rules.go` implements `ApplyPlace`/`ApplyMove`/`ApplyRemove` and mill detection. `state.go` holds `GameState` (only value types — struct copy = deep copy) and detects draws: third repetition or `MaxQuietMoves` without a capture (`Winner` 0, reason in `Draw`).
- **`internal/ai/`** — Iteratively deepened alpha-beta search with a transposition table. `BestMove(gs, level)` returns the best `Move`; the levels are defined in `aiLevel()` (`internal/handler/ai_ws.go`). `position.go` reimplements the rules on bitboards for speed: change it together with `internal/game/`, `TestMatchesGameRules` compares both.
- **`internal/handler/`** — Gin handlers. `ws.go` upgrades connections and delegates to `hub.Connect`. `ai_ws.go` runs a self-contained AI session (no `Hub` involved). `lobby.go` handles room create/join/list.
- **`internal/repository/`** — SQLite via `modernc.org/sqlite` (pure Go, no CGO). `RecordResult`/`RecordDraw` do upsert-based tracking and ELO updates. Games against the AI are counted per difficulty in `ai_results` (`RecordAIResult`, no ELO); `wins`/`draws`/`losses` in `players` are games between players only. All queries share a single connection: never run a query while a transaction or `rows` is open, it would block forever. Connection settings (WAL, busy timeout) belong in `withOptions()`.

### WebSocket Protocol

**Player connection flow:** `POST /api/room/create` → get `{roomID, token}` → `GET /ws/:roomID?token=…`. Origins other than the own host must be listed in `ALLOWED_ORIGINS`.

**Client → Server message types:** `place` `{pos}`, `move` `{from, to}`, `remove` `{pos}`, `rematch`

**Server → Client message types:** `waiting`, `game_start`, `state_update`, `game_over`, `error`, `opponent_left`, `opponent_disconnected`, `opponent_reconnected`, `rematch_offer`

**Close codes** after which the client must not reconnect: `4403` invalid token, `4404` room gone, `4409` opened in another tab

### Board Coordinates

24 positions encoded as integers 0–23:
- Outer ring: 0–7
- Middle ring: 8–15
- Inner ring: 16–23

16 possible mills are defined as a static array in `internal/game/board.go`.

`game.SVGPositions` is the only source of the drawing coordinates: `templates/board.html` and `templates/game.html` render lines, holes and hit targets from it, and `board.js` reads the positions back from the DOM.

### Board Rendering

- `static/js/game.js` — Alpine component: connection, rules for highlighting, status texts. `renderBoard()` (via `x-effect`) passes a plain view object to the board.
- `static/js/board.js` — draws and animates the stones, pointer/keyboard input. All 18 stones exist permanently and move between hand tray, board and the opponent's tray; `reconcile()` derives the moves by comparing states.
- `static/css/board.css` — materials are sets of CSS variables under `[data-material=…]`. A new material needs an entry there and in `MATERIALS` in `game.js`. The 640px breakpoint must match `narrowScreen` in `board.js`.

### Pages and Styles

- Colours are `@theme` variables in `static/css/input.css`; use them as Tailwind classes (`text-muted`, `text-accent`) or `var(--color-…)`, not as hex values. Buttons, inputs, the wooden `.plank` and the `.disc` stones are in `base.css`; start page, lobby, rules and waiting room in `pages.css`.
- `.plank` and `.disc` need an element with `data-material` around them.
- `templates/board.html` contains the board drawing for the game and for small boards: `{{template "diagram-defs" .}}` once per page (needs `Positions` and `Lines`), then `{{template "diagram" .X}}`. Diagrams are built in `internal/handler/diagram.go`, which computes the highlighted points from the rules in `internal/game/`.

### Highscores

`newHighscores()` (`internal/handler/highscore.go`) ranks the players for the selected group of games (`?by=players|easy|medium|hard`); styles are in `static/css/highscores.css`. New stylesheets must be imported in `static/css/input.css`.

### Player Identity

Players register a name — no passwords. `PlayerRepository.Claim` issues a secret token (HttpOnly cookie `player_token`, stored as a hash) that binds the name to the browser. Handlers must use `currentPlayer()` and never trust the `player_name` cookie alone. Names without a `token_hash` (registered before tokens existed) belong to whoever enters them first.

The room token (UUID, cookie `room_token_<roomID>`) authorises WebSocket connections and reconnections.

### Frontend Constraints

A strict CSP is set in `internal/handler/security.go`: no inline `<script>` and no third-party resources. Put page scripts into `static/js/`; Alpine and the Inter font are vendored under `static/`. Alpine calls a component's `init()` itself — do not add `x-init="init()"`.

### Reconnect Handling

If a player disconnects mid-game, the hub starts a 60-second grace timer. Reconnecting with the same token cancels the timer and restores game state. The client retries automatically. After the grace period the remaining player wins (`game_over` with `reason: "abandoned"`, rated) if both players have placed a stone; otherwise they receive `opponent_left`. The room is deleted either way.

## Tech Stack

| Layer | Technology |
|---|---|
| Backend | Go 1.27, Gin, gorilla/websocket |
| Database | SQLite via `modernc.org/sqlite` (no CGO) |
| Templating | `html/template` + `embed.FS` |
| CSS | TailwindCSS 4 (local standalone binary) |
| Frontend | AlpineJS + native JS (`static/js/game.js`) |
| Container | Docker multi-stage build (downloads TailwindCSS in builder stage) |
