package mcc

import "testing"

func TestFoldedKinds(t *testing.T) {
	run := func(from, to int16) (out []int16) {
		for c := from; c <= to; c++ {
			out = append(out, c)
		}
		return out
	}
	long := run(5000, 5030)

	folded := foldedKinds(append(append(run(3000, 3302), run(3501, 3836)...), long...))
	if !folded["airline"] || !folded["hotel"] || folded["car_rental"] {
		t.Errorf("a long list with airlines and hotels: %v", folded)
	}
	if folded := foldedKinds(append(long, 3011, 3012)); folded["airline"] {
		t.Error("two airlines are read faster than a folded row")
	}
	if folded := foldedKinds(run(3351, 3360)); folded["car_rental"] {
		t.Error("a short list must stay whole")
	}
	// Ecosystem codes stand apart and do not make the list long.
	if folded := foldedKinds(append(run(3990, 3999), run(3000, 3012)...)); folded["airline"] || folded["hotel"] {
		t.Errorf("13 ordinary codes are a short list: %v", folded)
	}
}
