package handler

import (
	"slices"

	"github.com/pmoscode/Nine-Men-s-Morris/internal/game"
)

// diagram is a small board showing a position. What it highlights is computed
// from the rules of the game, so the pictures cannot contradict them.
type diagram struct {
	Label        string // description for screen readers
	White, Black []BoardPos
	Mills        []BoardLine
	Targets      []BoardPos // where a stone may go
	Marked       []BoardPos // the stone that moves
	Removable    []BoardPos // black stones white may take
	Animated     bool       // draw the mill when the page opens

	state *game.GameState
}

func newDiagram(label string, white, black []int) *diagram {
	d := &diagram{Label: label, state: &game.GameState{Phase: game.PhaseMove, Turn: 1}}
	all := boardPositions()
	for _, pos := range white {
		d.state.Board[pos] = 1
		d.White = append(d.White, all[pos])
	}
	for _, pos := range black {
		d.state.Board[pos] = 2
		d.Black = append(d.Black, all[pos])
	}
	for _, m := range game.Mills {
		if v := d.state.Board[m[0]]; v != 0 && v == d.state.Board[m[1]] && v == d.state.Board[m[2]] {
			from, to := all[m[0]], all[m[2]]
			d.Mills = append(d.Mills, BoardLine{X1: from.X, Y1: from.Y, X2: to.X, Y2: to.Y})
		}
	}
	return d
}

func (d *diagram) animate() *diagram {
	d.Animated = true
	return d
}

func (d *diagram) showFree() *diagram {
	for _, p := range boardPositions() {
		if d.state.Board[p.I] == 0 {
			d.Targets = append(d.Targets, p)
		}
	}
	return d
}

func (d *diagram) showMoves(from int) *diagram {
	all := boardPositions()
	d.Marked = []BoardPos{all[from]}
	for _, move := range game.ValidMoves(d.state, 1) {
		if move[0] == from {
			d.Targets = append(d.Targets, all[move[1]])
		}
	}
	return d
}

func (d *diagram) showRemovable() *diagram {
	d.Removable = slices.DeleteFunc(slices.Clone(d.Black), func(p BoardPos) bool {
		return !game.CanRemove(d.state.Board, p.I, 1)
	})
	return d
}

// Diagrams of the start page and the rules.
var (
	startDiagram = newDiagram("A Nine Men's Morris board on which white has closed a mill",
		[]int{8, 9, 10, 19, 6}, []int{1, 3, 13, 22, 15}).animate()

	placingDiagram = newDiagram("Four stones on the board, all free points are marked",
		[]int{9, 3}, []int{13, 23}).showFree()
	movingDiagram = newDiagram("A white stone with its free neighbouring points marked",
		[]int{9, 4, 22, 15}, []int{10, 13, 6, 19}).showMoves(9)
	flyingDiagram = newDiagram("White has three stones left, one of them may go to any free point",
		[]int{0, 11, 21}, []int{2, 9, 14, 18, 5}).showMoves(21)
	millDiagram = newDiagram("White has closed a mill. Two black stones may be taken, the three in a black mill may not",
		[]int{8, 9, 10, 23}, []int{4, 5, 6, 19, 1}).showRemovable()
	blockedDiagram = newDiagram("Four white stones in a corner, surrounded by black stones",
		[]int{0, 1, 7, 15}, []int{2, 9, 6, 8, 14, 23})
)
