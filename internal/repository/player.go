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
const eloDefault = 1200

var (
	// ErrNameTaken is returned by Claim when the name belongs to someone else.
	ErrNameTaken = errors.New("name already taken")
	// ErrSamePlayer is returned by RecordResult when winner and loser are identical.
	ErrSamePlayer = errors.New("winner and loser are the same player")
)

type PlayerRepository struct {
	db *sql.DB
}

func NewPlayerRepository(dsn string) (*PlayerRepository, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		return nil, err
	}
	repo := &PlayerRepository{db: db}
	if err := repo.migrate(); err != nil {
		return nil, err
	}
	return repo, nil
}

func (r *PlayerRepository) Close() error {
	return r.db.Close()
}

func (r *PlayerRepository) migrate() error {
	_, err := r.db.Exec(`
		PRAGMA journal_mode=WAL;
		CREATE TABLE IF NOT EXISTS players (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			name       TEXT    NOT NULL UNIQUE,
			wins       INTEGER NOT NULL DEFAULT 0,
			losses     INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
	`)
	if err != nil {
		return err
	}
	// Idempotent: add columns introduced later. A NULL token_hash means the name
	// was registered before tokens existed and can still be claimed.
	for _, column := range []string{
		`elo INTEGER NOT NULL DEFAULT 1200`,
		`token_hash TEXT`,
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
// Returns the ELO delta (positive for winner, negative for loser).
func (r *PlayerRepository) RecordResult(winner, loser string) (winnerDelta, loserDelta int, err error) {
	if winner == loser {
		return 0, 0, ErrSamePlayer
	}
	tx, err := r.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()

	// Ensure both rows exist.
	for _, name := range []string{winner, loser} {
		if _, err := tx.Exec(
			`INSERT INTO players (name) VALUES (?) ON CONFLICT(name) DO NOTHING`,
			name,
		); err != nil {
			return 0, 0, err
		}
	}

	// Fetch current ELO ratings.
	var winnerElo, loserElo int
	if err := tx.QueryRow(`SELECT elo FROM players WHERE name = ?`, winner).Scan(&winnerElo); err != nil {
		return 0, 0, err
	}
	if err := tx.QueryRow(`SELECT elo FROM players WHERE name = ?`, loser).Scan(&loserElo); err != nil {
		return 0, 0, err
	}

	winnerDelta, loserDelta = calcElo(winnerElo, loserElo)
	newWinnerElo := winnerElo + winnerDelta
	newLoserElo := loserElo + loserDelta
	if newLoserElo < 100 {
		newLoserElo = 100
	}

	if _, err := tx.Exec(
		`UPDATE players SET wins = wins + 1, elo = ? WHERE name = ?`,
		newWinnerElo, winner,
	); err != nil {
		return 0, 0, err
	}
	if _, err := tx.Exec(
		`UPDATE players SET losses = losses + 1, elo = ? WHERE name = ?`,
		newLoserElo, loser,
	); err != nil {
		return 0, 0, err
	}

	return winnerDelta, loserDelta, tx.Commit()
}

// calcElo returns (winnerDelta, loserDelta) using standard ELO with K=32.
func calcElo(winnerElo, loserElo int) (int, int) {
	expected := 1.0 / (1.0 + math.Pow(10, float64(loserElo-winnerElo)/400.0))
	delta := int(math.Round(eloK * (1.0 - expected)))
	return delta, -delta
}

// List returns all players sorted by ELO desc.
func (r *PlayerRepository) List() ([]model.Player, error) {
	rows, err := r.db.Query(`
		SELECT id, name, wins, losses, elo
		FROM players
		ORDER BY elo DESC, wins DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var players []model.Player
	for rows.Next() {
		var p model.Player
		if err := rows.Scan(&p.ID, &p.Name, &p.Wins, &p.Losses, &p.Elo); err != nil {
			return nil, err
		}
		players = append(players, p)
	}
	return players, rows.Err()
}

// Get returns a single player by name.
func (r *PlayerRepository) Get(name string) (*model.Player, error) {
	row := r.db.QueryRow(
		`SELECT id, name, wins, losses, elo FROM players WHERE name = ?`,
		name,
	)
	var p model.Player
	if err := row.Scan(&p.ID, &p.Name, &p.Wins, &p.Losses, &p.Elo); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &p, nil
}
