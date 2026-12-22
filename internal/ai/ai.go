// Package ai chooses moves with an iteratively deepened alpha-beta search.
package ai

import (
	"math/bits"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/pmoscode/Nine-Men-s-Morris/internal/game"
)

const (
	winScore = 100_000 // minus the number of moves until the win
	maxPly   = 64
	provenAt = winScore - maxPly - 1 // scores beyond this are certain wins or losses

	tableBits = 18 // 2^18 entries, 4 MB per concurrent search
)

// Level limits the strength of the AI.
type Level struct {
	Depth   int           // moves to look ahead; removing a stone does not count
	Time    time.Duration // stop deepening after this time; 0 = no limit
	Blunder float64       // probability of playing a random move
}

// Move represents a single action chosen by the AI.
type Move struct {
	Type string // "place" | "move" | "remove"
	Pos  int    // target position (place / remove)
	From int    // source position (move)
	To   int    // destination position (move)
}

func (m move) public() Move {
	switch {
	case m.to() == noField:
		return Move{Type: "remove", Pos: m.from()}
	case m.from() == noField:
		return Move{Type: "place", Pos: m.to()}
	default:
		return Move{Type: "move", From: m.from(), To: m.to()}
	}
}

// BestMove returns a move for the player to move, or the zero Move if there is none.
func BestMove(gs *game.GameState, level Level) Move {
	if gs.Phase == game.PhaseOver {
		return Move{}
	}
	root := newPosition(gs)
	moves := root.moves(nil)
	if len(moves) == 0 {
		return Move{}
	}
	if len(moves) == 1 || rand.Float64() < level.Blunder {
		return moves[rand.IntN(len(moves))].public()
	}
	// Equally good moves are tried in random order, so games differ.
	rand.Shuffle(len(moves), func(i, j int) { moves[i], moves[j] = moves[j], moves[i] })

	s := searchers.Get().(*searcher)
	defer searchers.Put(s)
	return s.run(root, moves, gs, level).public()
}

// ── Search ────────────────────────────────────────────────────────────────────

const (
	boundExact = iota + 1
	boundLower // the score is at least the stored one
	boundUpper // the score is at most the stored one
)

type entry struct {
	key   uint64
	score int32
	best  move
	depth int8
	bound uint8
}

type searcher struct {
	table   []entry
	history [2][32][32]int32 // how often a move caused a cutoff
	path    []uint64         // move phase positions of the game and the current line
	since   int              // index in path of the first position after the last capture

	deadline time.Time // zero = no limit
	nodes    int
	stopped  bool
}

// searchers recycles the tables; their number is bounded by the concurrent searches.
var searchers = sync.Pool{New: func() any {
	return &searcher{table: make([]entry, 1<<tableBits)}
}}

func (s *searcher) run(root position, moves []move, gs *game.GameState, level Level) move {
	clear(s.table)
	s.history = [2][32][32]int32{}
	s.path = append(s.path[:0], gs.RecentPositions()...)
	s.since = 0
	s.nodes, s.stopped, s.deadline = 0, false, time.Time{}
	if level.Time > 0 {
		s.deadline = time.Now().Add(level.Time)
	}

	order(&root, moves, noMove, &s.history)
	best := moves[0]
	for depth := 1; depth <= max(1, level.Depth); depth++ {
		alpha := -winScore
		bestIndex := -1
		for i, m := range moves {
			score := s.child(&root, m, depth, 0, alpha, winScore, i == 0)
			if s.stopped {
				break
			}
			if bestIndex < 0 || score > alpha {
				alpha, bestIndex = score, i
			}
		}
		// The best move so far comes first, so even an aborted pass that got past
		// it can only have found something better.
		if bestIndex >= 0 {
			best = moves[bestIndex]
			copy(moves[1:bestIndex+1], moves[:bestIndex])
			moves[0] = best
		}
		if s.stopped || alpha > provenAt || alpha < -provenAt {
			break
		}
	}
	return best
}

// child scores m from the perspective of the player to move in p. All but the
// first move are only checked for being better than alpha, which is cheaper.
func (s *searcher) child(p *position, m move, depth, ply, alpha, beta int, first bool) int {
	next := p.play(m)
	if next.turn == p.turn { // mill closed, the same player removes a stone
		return s.search(&next, depth, ply, alpha, beta)
	}

	length, since := len(s.path), s.since
	if m.to() == noField {
		s.since = length // positions before a capture cannot recur
	}
	reply := func(alpha, beta int) int {
		score := -s.search(&next, depth-1, ply+1, -beta, -alpha)
		s.path = s.path[:length]
		return score
	}

	var score int
	if first {
		score = reply(alpha, beta)
	} else if score = reply(alpha, alpha+1); score > alpha && score < beta {
		score = reply(alpha, beta)
	}
	s.since = since
	return score
}

// search returns the score of p from the perspective of the player to move.
func (s *searcher) search(p *position, depth, ply, alpha, beta int) int {
	s.nodes++
	if s.nodes&1023 == 0 && !s.deadline.IsZero() && time.Now().After(s.deadline) {
		s.stopped = true
	}
	if s.stopped {
		return 0
	}
	if r := p.result(); r != 0 {
		return r * (winScore - ply)
	}

	key := p.key()
	if !p.remove && !p.placing() {
		// Repeating a position once is treated like the draw it leads to.
		for _, k := range s.path[s.since:] {
			if k == key {
				return 0
			}
		}
		if len(s.path)-s.since >= game.MaxQuietMoves {
			return 0
		}
		s.path = append(s.path, key)
	}
	if !p.remove && depth <= 0 || ply >= maxPly {
		return p.evaluate()
	}

	slot := &s.table[(key*0x9E3779B97F4A7C15)>>(64-tableBits)]
	hint := noMove
	if slot.key == key && slot.bound != 0 {
		hint = slot.best
		if int(slot.depth) >= depth {
			score := fromTable(int(slot.score), ply)
			if slot.bound == boundExact ||
				slot.bound == boundLower && score >= beta ||
				slot.bound == boundUpper && score <= alpha {
				return score
			}
		}
	}

	var buf [64]move
	moves := p.moves(buf[:0])
	if len(moves) == 0 {
		return p.evaluate()
	}
	order(p, moves, hint, &s.history)

	best, bestMove, bound := -winScore, moves[0], uint8(boundUpper)
	for i, m := range moves {
		score := s.child(p, m, depth, ply, alpha, beta, i == 0)
		if s.stopped {
			return 0
		}
		if score > best {
			best, bestMove = score, m
		}
		if score > alpha {
			alpha, bound = score, boundExact
		}
		if alpha >= beta {
			bound = boundLower
			if h := &s.history[p.turn][m.from()][m.to()]; *h < 1<<20 {
				*h += int32(depth*depth + 1)
			}
			break
		}
	}
	*slot = entry{key: key, score: int32(toTable(best, ply)), best: bestMove, depth: int8(depth), bound: bound}
	return best
}

// The table stores wins relative to the position instead of the root.
func toTable(score, ply int) int {
	switch {
	case score > provenAt:
		return score + ply
	case score < -provenAt:
		return score - ply
	}
	return score
}

func fromTable(score, ply int) int {
	switch {
	case score > provenAt:
		return score - ply
	case score < -provenAt:
		return score + ply
	}
	return score
}

// order sorts moves so that the most promising ones come first: the more
// cutoffs happen early, the less has to be searched.
func order(p *position, moves []move, hint move, history *[2][32][32]int32) {
	opp := p.stones[1-p.turn]
	var buf [64]int32
	rank := buf[:0]
	for _, m := range moves {
		r := history[p.turn][m.from()][m.to()]
		switch {
		case m == hint:
			r = 1 << 30
		case p.remove:
			if inMill(opp|p.empty(), m.from()) { // may become part of a mill
				r += 1 << 21
			}
		case p.closesMill(m):
			r += 1 << 22
		case inMill(opp, m.to()): // blocks an opponent's mill
			r += 1 << 21
		}
		rank = append(rank, r)
	}
	for i := 1; i < len(moves); i++ {
		m, r := moves[i], rank[i]
		j := i
		for ; j > 0 && rank[j-1] < r; j-- {
			moves[j], rank[j] = moves[j-1], rank[j-1]
		}
		moves[j], rank[j] = m, r
	}
}

// ── Evaluation ────────────────────────────────────────────────────────────────

// evaluate estimates p from the perspective of the player to move.
func (p *position) evaluate() int {
	return p.value(p.turn) - p.value(1-p.turn)
}

func (p *position) value(player uint8) int {
	own := p.stones[player]
	score := 20 * (bits.OnesCount32(own) + int(p.hand[player]))
	mills, open := countMills(own, p.empty())
	score += 30*mills + 10*open
	if !p.placing() {
		// Flying stones reach every field; without the limit the AI would avoid
		// taking the opponent's fourth stone.
		score += 2 * min(p.mobility(player), 15)
	}
	return score
}

// countMills returns the number of closed mills and of mills lacking one stone
// whose last field is empty.
func countMills(own, empty uint32) (closed, open int) {
	for _, m := range millMasks {
		switch bits.OnesCount32(own & m) {
		case 3:
			closed++
		case 2:
			if empty&m != 0 {
				open++
			}
		}
	}
	return closed, open
}
