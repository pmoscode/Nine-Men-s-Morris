package model

import "fmt"

type Player struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Wins   int    `json:"wins"`
	Losses int    `json:"losses"`
	Draws  int    `json:"draws"`
	Elo    int    `json:"elo"`
}

// WinRate returns the share of won games, counting draws as games not won.
func (p *Player) WinRate() string {
	total := p.Wins + p.Losses + p.Draws
	if total == 0 {
		return "–"
	}
	rate := float64(p.Wins) / float64(total) * 100
	return fmt.Sprintf("%.0f%%", rate)
}
