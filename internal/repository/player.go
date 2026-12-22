package repository

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"math"
	"strings"

	"github.com/pmoscode/Nine-Men-s-Morris/internal/model"

	_ "modernc.org/sqlite"
)

const eloK = 32
const eloMin = 100

var (
	// ErrNameTaken is returned by Claim when the name belongs to someone else.
	ErrNameTaken = errors.New("name already taken")
	// ErrUnknownPlayer is returned by RecordAIResult for names that are not registered.
	ErrUnknownPlayer = errors.New("unknown player")
	// ErrSamePlayer is returned by RecordResult when winner and loser are identical.
	ErrSamePlayer = errors.New("winner and loser are the same player")
)

type PlayerRepository struct {
	db *sql.DB
}

func NewPlayerRepository(dsn string) (*PlayerRepository, error) {
	db, err := sql.Open("sqlite", withOptions(dsn))
	if err != nil {
		return nil, err
	}
	// SQLite allows one writer at a time. Queueing for a single connection is much
	// faster than many connections polling for the lock.
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		return nil, err
	}
	repo := &PlayerRepository{db: db}
	if err := repo.migrate(); err != nil {
		return nil, err
	}
	return repo, nil
}

// withOptions adds the settings every new connection needs. The busy timeout
// covers other processes using the file, e.g. a backup.
func withOptions(dsn string) string {
	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	return dsn + separator + "_txlock=immediate" +
		"&_pragma=busy_timeout(5000)" + // first, as switching to WAL needs a lock, too
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=synchronous(NORMAL)"
}

func (r *PlayerRepository) Close() error {
	return r.db.Close()
}

func (r *PlayerRepository) migrate() error {
	_, err := r.db.Exec(`
		CREATE TABLE IF NOT EXISTS players (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			name       TEXT    NOT NULL UNIQUE,
			wins       INTEGER NOT NULL DEFAULT 0,
			losses     INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS ai_results (
			player_id  INTEGER NOT NULL REFERENCES players(id),
			difficulty TEXT    NOT NULL,
			wins       INTEGER NOT NULL DEFAULT 0,
			draws      INTEGER NOT NULL DEFAULT 0,
			losses     INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (player_id, difficulty)
		) WITHOUT ROWID;
	`)
	if err != nil {
		return err
	}
	// Idempotent: add columns introduced later. A NULL token_hash means the name
	// was registered before tokens existed and can still be claimed.
	for _, column := range []string{
		`elo INTEGER NOT NULL DEFAULT 1200`,
		`token_hash TEXT`,
		`draws INTEGER NOT NULL DEFAULT 0`,
	} {
		_, err = r.db.Exec(`ALTER TABLE players ADD COLUMN ` + column)
		if err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return err
		}
	}
	return nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Claim registers name and returns the secret token that proves its ownership.
// Passing the current token of an already registered name returns it unchanged.
// Returns ErrNameTaken if the name belongs to another token.
func (r *PlayerRepository) Claim(name, currentToken string) (string, error) {
	owned, err := r.Authenticate(name, currentToken)
	if err != nil {
		return "", err
	}
	if owned {
		return currentToken, nil
	}

	token := rand.Text()
	res, err := r.db.Exec(`
		INSERT INTO players (name, token_hash) VALUES (?, ?)
		ON CONFLICT(name) DO UPDATE SET token_hash = excluded.token_hash
		WHERE players.token_hash IS NULL`,
		name, hashToken(token),
	)
	if err != nil {
		return "", err
	}
	if n, err := res.RowsAffected(); err != nil {
		return "", err
	} else if n == 0 {
		return "", ErrNameTaken
	}
	return token, nil
}

// Authenticate reports whether token proves ownership of name.
func (r *PlayerRepository) Authenticate(name, token string) (bool, error) {
	if name == "" || token == "" {
		return false, nil
	}
	var stored sql.NullString
	err := r.db.QueryRow(`SELECT token_hash FROM players WHERE name = ?`, name).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return stored.Valid && subtle.ConstantTimeCompare([]byte(stored.String), []byte(hashToken(token))) == 1, nil
}

// RecordResult increments wins/losses and updates ELO for both players.
// Returns the ELO change of both players.
func (r *PlayerRepository) RecordResult(winner, loser string) (winnerDelta, loserDelta int, err error) {
	return r.record(winner, loser, 1)
}

// RecordDraw increments the draws and updates ELO for both players.
// Returns the ELO change of both players.
func (r *PlayerRepository) RecordDraw(a, b string) (deltaA, deltaB int, err error) {
	return r.record(a, b, 0.5)
}

// record stores a game in which a scored 1 (win) or 0.5 (draw) against b.
func (r *PlayerRepository) record(a, b string, score float64) (deltaA, deltaB int, err error) {
	if a == b {
		return 0, 0, ErrSamePlayer
	}
	tx, err := r.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }() // no effect after Commit

	elo := map[string]int{}
	for _, name := range []string{a, b} {
		// Ensure the row exists.
		if _, err := tx.Exec(`INSERT INTO players (name) VALUES (?) ON CONFLICT(name) DO NOTHING`, name); err != nil {
			return 0, 0, err
		}
		var rating int
		if err := tx.QueryRow(`SELECT elo FROM players WHERE name = ?`, name).Scan(&rating); err != nil {
			return 0, 0, err
		}
		elo[name] = rating
	}

	delta := calcElo(elo[a], elo[b], score)
	deltaA = max(delta, eloMin-elo[a])
	deltaB = max(-delta, eloMin-elo[b])

	update := func(column, name string, delta int) error {
		_, err := tx.Exec(`UPDATE players SET `+column+` = `+column+` + 1, elo = elo + ? WHERE name = ?`, delta, name)
		return err
	}
	columnA, columnB := "wins", "losses"
	if score == 0.5 {
		columnA, columnB = "draws", "draws"
	}
	if err := update(columnA, a, deltaA); err != nil {
		return 0, 0, err
	}
	if err := update(columnB, b, deltaB); err != nil {
		return 0, 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return deltaA, deltaB, nil
}

// calcElo returns the rating change of a player scoring score (1 = win, 0.5 = draw)
// against an opponent, using standard ELO. The opponent's change is the negative.
func calcElo(elo, opponentElo int, score float64) int {
	expected := 1.0 / (1.0 + math.Pow(10, float64(opponentElo-elo)/400.0))
	return int(math.Round(eloK * (score - expected)))
}

// RecordAIResult counts a finished game of a registered player against the AI.
// These games do not affect the ELO rating.
func (r *PlayerRepository) RecordAIResult(name, difficulty string, outcome model.Outcome) error {
	var wins, draws, losses int
	switch outcome {
	case model.Won:
		wins = 1
	case model.Drawn:
		draws = 1
	case model.Lost:
		losses = 1
	}
	res, err := r.db.Exec(`
		INSERT INTO ai_results (player_id, difficulty, wins, draws, losses)
		SELECT id, ?, ?, ?, ? FROM players WHERE name = ?
		ON CONFLICT(player_id, difficulty) DO UPDATE SET
			wins   = wins   + excluded.wins,
			draws  = draws  + excluded.draws,
			losses = losses + excluded.losses`,
		difficulty, wins, draws, losses, name,
	)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrUnknownPlayer
	}
	return nil
}

// List returns all players including their games against the AI, sorted by ELO desc.
func (r *PlayerRepository) List() ([]model.Player, error) {
	rows, err := r.db.Query(`
		SELECT p.id, p.name, p.wins, p.losses, p.draws, p.elo,
		       a.difficulty, COALESCE(a.wins, 0), COALESCE(a.draws, 0), COALESCE(a.losses, 0)
		FROM players p
		LEFT JOIN ai_results a ON a.player_id = p.id
		ORDER BY p.elo DESC, p.wins DESC, p.id
	`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var players []model.Player
	for rows.Next() { // one row per player and difficulty played
		var p model.Player
		var difficulty sql.NullString
		var ai model.Record
		if err := rows.Scan(&p.ID, &p.Name, &p.Wins, &p.Losses, &p.Draws, &p.Elo,
			&difficulty, &ai.Wins, &ai.Draws, &ai.Losses); err != nil {
			return nil, err
		}
		if len(players) == 0 || players[len(players)-1].ID != p.ID {
			p.AI = map[string]model.Record{}
			players = append(players, p)
		}
		if difficulty.Valid {
			players[len(players)-1].AI[difficulty.String] = ai
		}
	}
	return players, rows.Err()
}

// Get returns a single player by name.
func (r *PlayerRepository) Get(name string) (*model.Player, error) {
	row := r.db.QueryRow(
		`SELECT id, name, wins, losses, draws, elo FROM players WHERE name = ?`,
		name,
	)
	var p model.Player
	if err := row.Scan(&p.ID, &p.Name, &p.Wins, &p.Losses, &p.Draws, &p.Elo); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &p, nil
}
