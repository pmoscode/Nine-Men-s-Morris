package model

import "fmt"

// Difficulties lists the levels of the AI, weakest first.
var Difficulties = []string{"easy", "medium", "hard"}

// Outcome is the result of a game from one player's perspective.
type Outcome int

const (
	Won Outcome = iota
	Drawn
	Lost
)

// Record counts finished games.
type Record struct {
	Wins   int `json:"wins"`
	Draws  int `json:"draws"`
	Losses int `json:"losses"`
}

func (r Record) Games() int { return r.Wins + r.Draws + r.Losses }

// WinRate returns the share of won games, counting draws as games not won.
func (r Record) WinRate() string {
	if r.Games() == 0 {
		return "–"
	}
	return fmt.Sprintf("%.0f%%", float64(r.Wins)/float64(r.Games())*100)
}

type Player struct {
	ID     int64             `json:"id"`
	Name   string            `json:"name"`
	Elo    int               `json:"elo"`
	Record                   // games against other players
	AI     map[string]Record `json:"ai,omitempty"` // games against the AI by difficulty; set by List
}
