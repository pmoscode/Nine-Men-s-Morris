package ai

import (
	"math/bits"

	"github.com/pmoscode/Nine-Men-s-Morris/internal/game"
)

const (
	allFields = 1<<24 - 1
	noField   = 31
)

// position is a compact game state for the search: one bit per field and
// player. It follows the same rules as package game (see TestMatchesGameRules).
type position struct {
	stones [2]uint32 // fields occupied by each player
	hand   [2]uint8  // stones still to be placed
	turn   uint8     // 0 or 1
	remove bool      // the player to move must remove a stone
}

// move packs source and target field. Placing has no source, removing no target.
type move uint16

func newMove(from, to int) move { return move(from<<5 | to) }

func (m move) from() int { return int(m >> 5) }
func (m move) to() int   { return int(m & 31) }

const noMove = move(noField<<5 | noField)

var (
	neighbours [24]uint32    // adjacent fields
	partners   [24][2]uint32 // the other two fields of both mills through a field
	millMasks  [len(game.Mills)]uint32
)

func init() {
	for i, adjacent := range game.Adjacent {
		for _, n := range adjacent {
			neighbours[i] |= 1 << n
		}
	}
	var found [24]int
	for i, mill := range game.Mills {
		for _, f := range mill {
			millMasks[i] |= 1 << f
		}
		for _, f := range mill {
			partners[f][found[f]] = millMasks[i] &^ (1 << f)
			found[f]++
		}
	}
}

func newPosition(gs *game.GameState) position {
	p := position{
		hand:   [2]uint8{uint8(gs.ToPlace[0]), uint8(gs.ToPlace[1])},
		turn:   uint8(gs.Turn - 1),
		remove: gs.MustRemove,
	}
	for i, v := range gs.Board {
		if v != 0 {
			p.stones[v-1] |= 1 << i
		}
	}
	return p
}

// key identifies the position including stones in hand and a pending removal.
func (p *position) key() uint64 {
	k := game.PositionKey(p.stones[0], p.stones[1], int8(p.turn+1)) |
		uint64(p.hand[0])<<50 | uint64(p.hand[1])<<54
	if p.remove {
		k |= 1 << 58
	}
	return k
}

func (p *position) placing() bool { return p.hand[0]|p.hand[1] != 0 }

func (p *position) empty() uint32 { return allFields &^ (p.stones[0] | p.stones[1]) }

// inMill reports whether a stone on field f forms a mill with the given stones.
func inMill(stones uint32, f int) bool {
	a, b := partners[f][0], partners[f][1]
	return stones&a == a || stones&b == b
}

// millFields returns all fields that belong to a closed mill.
func millFields(stones uint32) (fields uint32) {
	for _, m := range millMasks {
		if stones&m == m {
			fields |= m
		}
	}
	return fields
}

// moves appends all legal moves to buf.
func (p *position) moves(buf []move) []move {
	own, opp := p.stones[p.turn], p.stones[1-p.turn]
	switch {
	case p.remove:
		removable := opp &^ millFields(opp)
		if removable == 0 {
			removable = opp
		}
		for ; removable != 0; removable &= removable - 1 {
			buf = append(buf, newMove(bits.TrailingZeros32(removable), noField))
		}
	case p.placing():
		if p.hand[p.turn] == 0 {
			return buf
		}
		for free := p.empty(); free != 0; free &= free - 1 {
			buf = append(buf, newMove(noField, bits.TrailingZeros32(free)))
		}
	default:
		free := p.empty()
		flying := bits.OnesCount32(own) == 3
		for ; own != 0; own &= own - 1 {
			from := bits.TrailingZeros32(own)
			targets := free
			if !flying {
				targets &= neighbours[from]
			}
			for ; targets != 0; targets &= targets - 1 {
				buf = append(buf, newMove(from, bits.TrailingZeros32(targets)))
			}
		}
	}
	return buf
}

// closesMill reports whether m, a move of the player to move, forms a mill.
func (p *position) closesMill(m move) bool {
	if m.to() == noField {
		return false
	}
	stones := p.stones[p.turn]
	if m.from() != noField {
		stones &^= 1 << m.from()
	}
	return inMill(stones, m.to())
}

// play returns the position after m, which must be legal.
func (p position) play(m move) position {
	from, to := m.from(), m.to()
	if to == noField {
		p.stones[1-p.turn] &^= 1 << from
		p.remove = false
		p.turn = 1 - p.turn
		return p
	}
	mill := p.closesMill(m)
	if from == noField {
		p.hand[p.turn]--
	} else {
		p.stones[p.turn] &^= 1 << from
	}
	p.stones[p.turn] |= 1 << to
	if mill {
		p.remove = true
	} else {
		p.turn = 1 - p.turn
	}
	return p
}

// mobility returns the number of moves player has in the move phase.
func (p *position) mobility(player uint8) int {
	own, free := p.stones[player], p.empty()
	if n := bits.OnesCount32(own); n <= 3 {
		return n * bits.OnesCount32(free)
	}
	n := 0
	for ; own != 0; own &= own - 1 {
		n += bits.OnesCount32(neighbours[bits.TrailingZeros32(own)] & free)
	}
	return n
}

// result returns +1 if the player to move has won, -1 if they have lost and
// 0 if the game goes on.
func (p *position) result() int {
	if p.remove || p.placing() {
		return 0
	}
	own := bits.OnesCount32(p.stones[p.turn])
	switch {
	case own < 3:
		return -1
	case bits.OnesCount32(p.stones[1-p.turn]) < 3:
		return 1
	case own > 3 && p.mobility(p.turn) == 0:
		return -1
	}
	return 0
}
