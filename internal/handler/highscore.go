package handler

import (
	"cmp"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/model"
	"github.com/pmoscode/Nine-Men-s-Morris/internal/repository"
)

type HighscoreHandler struct {
	repo *repository.PlayerRepository
}

func NewHighscore(repo *repository.PlayerRepository) *HighscoreHandler {
	return &HighscoreHandler{repo: repo}
}

func (h *HighscoreHandler) List(c *gin.Context) {
	players, err := h.repo.List()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Datenbankfehler"})
		return
	}
	c.JSON(http.StatusOK, players)
}

// ── Page ──────────────────────────────────────────────────────────────────────

// opponent is a group of games on the highscore page.
type opponent struct {
	ID, Label string
}

const againstPlayers = "players"

var opponents = []opponent{
	{againstPlayers, "Players"},
	{"easy", "Easy AI"},
	{"medium", "Medium AI"},
	{"hard", "Hard AI"},
}

func recordAgainst(p *model.Player, opponentID string) model.Record {
	if opponentID == againstPlayers {
		return p.Record
	}
	return p.AI[opponentID]
}

type standing struct {
	Rank    int // 0 = no games in the selected group
	Name    string
	You     bool
	Score   int // ELO or wins, see highscores.ByElo
	WinRate string
	Records []recordCell
}

type recordCell struct {
	model.Record
	Label    string
	Selected bool
}

type highscores struct {
	Opponents []opponent
	By        opponent
	ByElo     bool
	Podium    []*standing // places 2, 1, 3; nil if not taken
	Complete  bool        // all three places are taken
	Standings []*standing
}

// newHighscores ranks the players by their games against opponentID: by ELO
// against other players, by wins against the AI. Players who have only finished
// other games follow without a rank, those without any game are left out.
func newHighscores(players []model.Player, opponentID, me string) highscores {
	view := highscores{Opponents: opponents, By: opponents[0]}
	for _, o := range opponents {
		if o.ID == opponentID {
			view.By = o
		}
	}
	view.ByElo = view.By.ID == againstPlayers

	players = slices.Clone(players)
	slices.SortStableFunc(players, func(a, b model.Player) int {
		x, y := recordAgainst(&a, view.By.ID), recordAgainst(&b, view.By.ID)
		if byPlayed := cmp.Compare(min(y.Games(), 1), min(x.Games(), 1)); byPlayed != 0 {
			return byPlayed
		}
		if view.ByElo && x.Games() > 0 {
			if byElo := cmp.Compare(b.Elo, a.Elo); byElo != 0 {
				return byElo
			}
		}
		return cmp.Or(
			cmp.Compare(y.Wins, x.Wins),
			cmp.Compare(x.Losses, y.Losses),
			cmp.Compare(y.Draws, x.Draws),
			cmp.Compare(a.Name, b.Name),
		)
	})

	view.Podium = make([]*standing, 3)
	for i := range players {
		p := &players[i]
		selected := recordAgainst(p, view.By.ID)
		s := &standing{Name: p.Name, You: p.Name == me, Score: selected.Wins, WinRate: selected.WinRate()}
		if view.ByElo {
			s.Score = p.Elo
		}
		games := 0
		for _, o := range opponents {
			r := recordAgainst(p, o.ID)
			games += r.Games()
			s.Records = append(s.Records, recordCell{Record: r, Label: o.Label, Selected: o == view.By})
		}
		if games == 0 {
			continue
		}
		if selected.Games() > 0 {
			s.Rank = i + 1
			// Against the AI a place on the podium takes at least one win.
			if s.Rank <= 3 && s.Score > 0 {
				view.Podium[[]int{1, 0, 2}[i]] = s
				view.Complete = s.Rank == 3
			}
		}
		view.Standings = append(view.Standings, s)
	}
	return view
}

func (h *PageHandler) Highscores(c *gin.Context) {
	players, err := h.repo.List()
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	me, _ := currentPlayer(c, h.repo)
	h.render(c, "highscores", gin.H{"Board": newHighscores(players, c.Query("by"), me)})
}
