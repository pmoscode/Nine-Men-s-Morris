package game

import (
	"math"
	"testing"
)

// Positions need enough space for touch targets; see .hit in templates/game.html.
func TestSVGPositionsAreFarEnoughApart(t *testing.T) {
	for i, a := range SVGPositions {
		for j, b := range SVGPositions[:i] {
			if d := math.Hypot(float64(a[0]-b[0]), float64(a[1]-b[1])); d < 82 {
				t.Errorf("positions %d and %d are only %.0f units apart", i, j, d)
			}
		}
	}
}

func TestLinesAreStraight(t *testing.T) {
	if len(Lines) != 32 {
		t.Errorf("expected 32 lines, got %d", len(Lines))
	}
	for _, l := range Lines {
		a, b := SVGPositions[l[0]], SVGPositions[l[1]]
		if a[0] != b[0] && a[1] != b[1] {
			t.Errorf("line %v is not horizontal or vertical", l)
		}
	}
}
