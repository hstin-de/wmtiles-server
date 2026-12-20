package places

import "testing"

func TestRowAcrossSpacings(t *testing.T) {
	coarse := &tile{w: 2, v: []float32{10, 20}}
	east := &tile{w: 2, v: []float32{40, 0}}
	got := make([]float32, 4)
	coarse.row(0, 4, east, got)
	for i, want := range []float32{10, 15, 20, 30} {
		if got[i] != want {
			t.Fatalf("got %v", got)
		}
	}
	coarse.row(0, 4, nil, got)
	if got[3] != 10 {
		t.Fatalf("open sea east: got %v", got)
	}
	same := &tile{w: 4, v: []float32{1, 2, 3, 4}}
	same.row(0, 4, nil, got[:1])
	if got[0] != 1 {
		t.Fatalf("got %v", got)
	}
}
