package game

type Phase int

const (
	PhasePlace Phase = iota // players are still placing stones
	PhaseMove               // stones are moved to adjacent fields
	PhaseOver               // game finished
)

// MaxQuietMoves is the number of consecutive moves (of both players together)
// without a capture after which the game is drawn.
const MaxQuietMoves = 50

// Values of GameState.Draw.
const (
	DrawRepetition = "repetition" // same position with the same player to move for the third time
	DrawQuiet      = "quiet"      // MaxQuietMoves reached
)

// GameState contains only value types, so a struct copy is a deep copy.
type GameState struct {
	Board      [24]int8 // 0 = empty, 1 = player 1, 2 = player 2
	Phase      Phase
	Turn       int8   // 1 or 2
	ToPlace    [2]int // stones still in hand (index 0 = player 1)
	Removed    [2]int // stones removed from board (index 0 = player 1)
	MustRemove bool   // true after forming a mill: current player must remove an opponent stone
	Winner     int8   // 0 = no winner yet or draw, 1 or 2
	Draw       string // reason if the game ended in a draw, otherwise empty
	Quiet      int    // moves since the placement phase or the last capture

	// Positions since then, the current one last. Earlier ones cannot recur.
	positions [MaxQuietMoves + 1]uint64
}

func NewGameState() *GameState {
	return &GameState{
		Turn:    1,
		Phase:   PhasePlace,
		ToPlace: [2]int{9, 9},
	}
}

// OnBoard returns the number of stones player p has on the board.
func (gs *GameState) OnBoard(p int8) int {
	count := 0
	for _, v := range gs.Board {
		if v == p {
			count++
		}
	}
	return count
}

// TotalStones returns placed + in-hand stones for player p.
func (gs *GameState) TotalStones(p int8) int {
	return gs.OnBoard(p) + gs.ToPlace[p-1]
}

// PositionKey identifies a position of the move phase. Bit i of p1 and p2 is set
// if the player has a stone on position i.
func PositionKey(p1, p2 uint32, turn int8) uint64 {
	return uint64(p1) | uint64(p2)<<24 | uint64(turn)<<48
}

func (gs *GameState) positionKey() uint64 {
	var stones [3]uint32
	for i, v := range gs.Board {
		stones[v] |= 1 << i
	}
	return PositionKey(stones[1], stones[2], gs.Turn)
}

// RecentPositions returns the keys of all positions that can still recur, the
// current one last. It is empty while stones are placed or removed.
func (gs *GameState) RecentPositions() []uint64 {
	if gs.Phase != PhaseMove || gs.MustRemove {
		return nil
	}
	return gs.positions[:gs.Quiet+1]
}

// recordPosition stores the current position and ends the game if it is drawn.
func (gs *GameState) recordPosition() {
	key := gs.positionKey()
	gs.positions[gs.Quiet] = key

	seen := 0
	for _, k := range gs.positions[:gs.Quiet+1] {
		if k == key {
			seen++
		}
	}
	switch {
	case seen >= 3:
		gs.Draw = DrawRepetition
	case gs.Quiet >= MaxQuietMoves:
		gs.Draw = DrawQuiet
	default:
		return
	}
	gs.Phase = PhaseOver
}
