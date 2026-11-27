package selection

import "testing"

func TestScoreBetterWithMarginRejectsNoise(t *testing.T) {
	base := Score{Solved: 1, PenalizedCPUNS: 614_292_000}
	jitter := Score{Solved: 1, PenalizedCPUNS: 613_790_000}
	if jitter.BetterWithMargin(base, 5) {
		t.Fatal("accepted 0.08% CPU jitter under 5% margin")
	}
	realGain := Score{Solved: 1, PenalizedCPUNS: 580_000_000}
	if !realGain.BetterWithMargin(base, 5) {
		t.Fatal("rejected 5.58% CPU improvement under 5% margin")
	}
	moreSolved := Score{Solved: 2, PenalizedCPUNS: 900_000_000}
	if !moreSolved.BetterWithMargin(base, 5) {
		t.Fatal("rejected strictly higher solved count")
	}
	zeroSolvedA := Score{Solved: 0, PenalizedCPUNS: 800_000_000}
	zeroSolvedB := Score{Solved: 0, PenalizedCPUNS: 700_000_000}
	if zeroSolvedB.BetterWithMargin(zeroSolvedA, 5) {
		t.Fatal("accepted CPU difference when solved == 0")
	}
}
