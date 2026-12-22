package ai

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/pmoscode/Nine-Men-s-Morris/internal/game"
)

var hard = Level{Depth: 8}

func fields(positions ...int) (mask uint32) {
	for _, p := range positions {
		mask |= 1 << p
	}
	return mask
}

// moveState returns a move phase state with the given stones, player 1 to move.
func moveState(p1, p2 []int) *game.GameState {
	gs := game.NewGameState()
	gs.Phase = game.PhaseMove
	gs.ToPlace = [2]int{}
	for _, p := range p1 {
		gs.Board[p] = 1
	}
	for _, p := range p2 {
		gs.Board[p] = 2
	}
	return gs
}

func apply(t *testing.T, gs *game.GameState, m Move) {
	t.Helper()
	var err string
	switch m.Type {
	case "place":
		err = game.ApplyPlace(gs, m.Pos, gs.Turn)
	case "move":
		err = game.ApplyMove(gs, m.From, m.To, gs.Turn)
	case "remove":
		err = game.ApplyRemove(gs, m.Pos, gs.Turn)
	default:
		t.Fatalf("no move for %+v", gs)
	}
	if err != "" {
		t.Fatalf("illegal move %+v: %s", m, err)
	}
}

// legalMoves asks package game for all legal moves by trying every input.
func legalMoves(gs *game.GameState) (legal []move) {
	for from := range 24 {
		for to := range 24 {
			if c := *gs; game.ApplyMove(&c, from, to, gs.Turn) == "" {
				legal = append(legal, newMove(from, to))
			}
		}
		if c := *gs; game.ApplyPlace(&c, from, gs.Turn) == "" {
			legal = append(legal, newMove(noField, from))
		}
		if c := *gs; game.ApplyRemove(&c, from, gs.Turn) == "" {
			legal = append(legal, newMove(from, noField))
		}
	}
	return legal
}

// The search has its own implementation of the rules; it must agree with
// package game on every position of random games.
func TestMatchesGameRules(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	wins, draws := 0, 0
	for range 150 {
		gs := game.NewGameState()
		for gs.Phase != game.PhaseOver {
			p := newPosition(gs)
			if p.result() != 0 {
				t.Fatalf("search sees a finished game: %+v", gs)
			}
			got, want := p.moves(nil), legalMoves(gs)
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Fatalf("moves differ for %+v:\ngot  %v\nwant %v", gs, got, want)
			}

			m := got[r.IntN(len(got))]
			mill := p.closesMill(m)
			apply(t, gs, m.public())
			next := p.play(m)
			if mill != next.remove {
				t.Fatalf("closesMill and play disagree on %v for %+v", m, p)
			}
			if want := newPosition(gs); next != want {
				t.Fatalf("after %v: got %+v, want %+v", m, next, want)
			}
			if gs.Winner != 0 {
				wins++
				want := 1
				if gs.Winner != gs.Turn {
					want = -1
				}
				if got := next.result(); got != want {
					t.Fatalf("result: got %d, want %d for %+v", got, want, gs)
				}
			}
		}
		if gs.Draw != "" {
			draws++
		}
	}
	if wins == 0 || draws == 0 {
		t.Errorf("random games should cover both outcomes, got %d wins and %d draws", wins, draws)
	}
}

// plain is a search without any pruning or caching.
func plain(p position, depth, ply int) int {
	if r := p.result(); r != 0 {
		return r * (winScore - ply)
	}
	if !p.remove && depth == 0 {
		return p.evaluate()
	}
	best := -winScore
	for _, m := range p.moves(nil) {
		next := p.play(m)
		var score int
		if next.turn == p.turn {
			score = plain(next, depth, ply)
		} else {
			score = -plain(next, depth-1, ply+1)
		}
		best = max(best, score)
	}
	return best
}

// Pruning and caching must not change the result.
func TestSearchMatchesPlainSearch(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for range 60 {
		gs := game.NewGameState()
		for range 6 + r.IntN(40) {
			moves := legalMoves(gs)
			if len(moves) == 0 {
				break
			}
			apply(t, gs, moves[r.IntN(len(moves))].public())
		}
		if gs.Phase == game.PhaseOver {
			continue
		}
		// The plain search does not know draws, so forget the earlier positions.
		gs = &game.GameState{Board: gs.Board, Phase: gs.Phase, Turn: gs.Turn, ToPlace: gs.ToPlace, MustRemove: gs.MustRemove}
		p := newPosition(gs)
		m := BestMove(gs, Level{Depth: 2})
		var chosen int
		found := false
		for _, candidate := range p.moves(nil) {
			if candidate.public() != m {
				continue
			}
			found = true
			next := p.play(candidate)
			if next.turn == p.turn {
				chosen = plain(next, 2, 0)
			} else {
				chosen = -plain(next, 1, 1)
			}
		}
		if want := plain(p, 2, 0); !found || chosen != want {
			t.Errorf("%+v: move %+v scores %d, best is %d", p, m, chosen, want)
		}
	}
}

func TestCountMills(t *testing.T) {
	for name, c := range map[string]struct {
		own, opp     uint32
		closed, open int
	}{
		"empty board":        {0, 0, 0, 0},
		"one mill":           {fields(0, 1, 2), 0, 1, 0},
		"two mills":          {fields(0, 1, 2, 8, 9, 10), 0, 2, 1}, // 1-9-17 lacks one stone
		"open mill":          {fields(0, 1), 0, 0, 1},
		"blocked by a stone": {fields(0, 1), fields(2), 0, 0},
	} {
		closed, open := countMills(c.own, allFields&^(c.own|c.opp))
		if closed != c.closed || open != c.open {
			t.Errorf("%s: got %d closed, %d open, want %d, %d", name, closed, open, c.closed, c.open)
		}
	}
}

func TestEvaluateIsSymmetric(t *testing.T) {
	p := position{stones: [2]uint32{fields(0, 1, 2, 9, 11), fields(4, 5, 13, 21)}}
	mirrored := position{stones: [2]uint32{p.stones[1], p.stones[0]}, turn: 1}
	if a, b := p.evaluate(), mirrored.evaluate(); a != b || a <= 0 {
		t.Errorf("got %d and %d, want the same positive value", a, b)
	}
}

func TestClosesMill(t *testing.T) {
	gs := game.NewGameState()
	gs.Board[0], gs.Board[1], gs.Board[4], gs.Board[12] = 1, 1, 2, 2
	gs.ToPlace = [2]int{7, 7}
	if m := BestMove(gs, Level{Depth: 2}); m != (Move{Type: "place", Pos: 2}) {
		t.Errorf("got %+v, want place at 2", m)
	}
}

func TestBlocksMill(t *testing.T) {
	gs := game.NewGameState()
	gs.Board[0], gs.Board[1], gs.Board[12] = 2, 2, 1
	gs.ToPlace = [2]int{8, 7}
	if m := BestMove(gs, Level{Depth: 2}); m != (Move{Type: "place", Pos: 2}) {
		t.Errorf("got %+v, want place at 2", m)
	}
}

func TestPrefersFasterWin(t *testing.T) {
	// 3 → 2 closes 0-1-2 and leaves player 2 with two stones.
	gs := moveState([]int{0, 1, 3, 8, 20, 22}, []int{5, 14, 23})
	if m := BestMove(gs, hard); m != (Move{Type: "move", From: 3, To: 2}) {
		t.Fatalf("got %+v, want the immediate win 3 → 2", m)
	}
}

func TestAvoidsRepetitionWhenAhead(t *testing.T) {
	gs := moveState([]int{0, 1, 2, 9, 11, 13, 15}, []int{4, 20, 22, 18})
	for gs.Phase != game.PhaseOver {
		apply(t, gs, BestMove(gs, Level{Depth: 7}))
	}
	if gs.Winner != 1 {
		t.Errorf("player 1 should win with 7 against 4 stones, got winner %d, draw %q", gs.Winner, gs.Draw)
	}
}

func TestBestMoveIsLegal(t *testing.T) {
	for _, level := range []Level{{Depth: 1, Blunder: 1}, {Depth: 2, Blunder: 0.4}, {Depth: 4}} {
		gs := game.NewGameState()
		for gs.Phase != game.PhaseOver {
			apply(t, gs, BestMove(gs, level))
		}
		if m := BestMove(gs, level); m != (Move{}) {
			t.Errorf("finished game: got %+v, want no move", m)
		}
	}
}

func TestTimeLimit(t *testing.T) {
	gs := game.NewGameState()
	start := time.Now()
	m := BestMove(gs, Level{Depth: 40, Time: 50 * time.Millisecond})
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %v with a limit of 50ms", d)
	}
	if m.Type != "place" {
		t.Errorf("got %+v, want a place move", m)
	}
}
