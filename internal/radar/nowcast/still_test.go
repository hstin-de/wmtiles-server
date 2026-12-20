package nowcast

import (
	"math"
	"testing"
)

func brightBand(s *storms, nx, ny int, step float64) []float32 {
	out := s.frame(nx, ny, step)
	for y := range ny {
		for x := range nx {
			if d := math.Hypot(float64(x-nx/2), float64(y-ny/2)); d >= 60 && d < 72 && out[y*nx+x] > 0 {
				out[y*nx+x] += 8
			}
		}
	}
	return out
}

func TestStandingPartStays(t *testing.T) {
	const nx, ny, steps = 400, 320, 12
	s := newStorms(150, nx, ny, 1.2, -0.6)
	var frames [][]float32
	for back := HistoryFrames - 1; back >= 0; back-- {
		frames = append(frames, brightBand(s, nx, ny, float64(-back)))
	}
	n := fromFrames(frames, nx, ny, 1, steps, nil)
	defer n.Close()
	var found, cells float64
	for y := range ny {
		for x := range nx {
			if d := math.Hypot(float64(x-nx/2), float64(y-ny/2)); d >= 64 && d < 68 && frames[HistoryFrames-1][y*nx+x] > 0 {
				found += float64(n.standingAt(float32(x), float32(y)))
				cells++
			}
		}
	}
	if found /= cells; found < 4 || found > 9 {
		t.Errorf("the ring stands %.1f dBZ above the rain, not 8", found)
	}

	truth := brightBand(s, nx, ny, steps)
	out := make([]float32, nx*ny)
	n.Lead(steps, Identity(nx, ny), out)
	plain := fromFrames(frames[HistoryFrames-stillTimes+1:], nx, ny, 1, steps, nil)
	defer plain.Close()
	moved := make([]float32, nx*ny)
	plain.Lead(steps, Identity(nx, ny), moved)
	var off, offMoved float64
	for i, v := range truth {
		off += math.Abs(float64(out[i] - v))
		offMoved += math.Abs(float64(moved[i] - v))
	}
	if off > 0.8*offMoved {
		t.Errorf("error %.0f with the ring standing, %.0f with it moved along", off, offMoved)
	}
}

func TestNothingStandsInMovingRain(t *testing.T) {
	const nx, ny = 400, 320
	s := newStorms(150, nx, ny, 3.2, -1.6)
	var frames [][]float32
	for back := HistoryFrames - 1; back >= 0; back-- {
		frames = append(frames, s.frame(nx, ny, float64(-back)))
	}
	n := fromFrames(frames, nx, ny, 1, 1, nil)
	defer n.Close()
	var sum float64
	for _, v := range n.still.v {
		sum += float64(v * v)
	}
	if rms := math.Sqrt(sum / float64(len(n.still.v))); rms > 1.5 {
		t.Errorf("rain that only moves has a standing part of %.2f dBZ", rms)
	}
}

func TestRecentPeaks(t *testing.T) {
	for _, cell := range []int{1, 4} {
		n := &Nowcast{nx: 4 * cell, ny: 2 * cell}
		buf := make([]float32, n.nx*n.ny)
		read := func(back int) ([]float32, error) {
			for i := range buf {
				x := (i % n.nx) / cell
				buf[i] = 0
				switch {
				case x == 0 && back == recentFrames:
					buf[i] = 60
				case x == 0 && back == 4:
					buf[i] = 37
				case x == 1 && back == 0:
					buf[i] = 43
				case x == 1 && back == 6:
					buf[i] = 38
				case x == 1 && back == 5:
					buf[i] = 42
				case x == 2:
					buf[i] = nan
				}
			}
			return buf, nil
		}
		n.motion = estimateFrames(nil, n.nx, n.ny, 1/float64(cell))
		n.du, n.dv = displacements(n.motion, HistoryFrames-1)
		if err := n.standing(read, HistoryFrames, 1/float64(cell)); err != nil {
			t.Fatal(err)
		}
		clear(buf)
		if v := n.repeated.v; v[0] != 0 || v[1] != 38 || v[2] != 0 || v[3] != 0 {
			t.Fatalf("cell %d: unexpected repeated peaks %v", cell, v)
		}
		r := n.recent.v
		if r[0] != 36 || r[1] != 43 || !math.IsNaN(float64(r[2])) || r[3] != 0 {
			t.Fatalf("cell %d: unexpected recent maxima %v", cell, r)
		}
	}
}

func TestSiteIntensity(t *testing.T) {
	n := &Nowcast{recentCell: 1, recent: newRaster(1, 1), repeated: newRaster(1, 1)}
	for _, tc := range []struct{ peak, arriving, want float32 }{
		{60, 0, 0},
		{60, 20, 20},
		{60, 26, 32},
		{32, 28, 30},
		{0, 30, 28.5},
		{0, 43, 43},
		{nan, 33, 33},
	} {
		n.recent.v[0] = tc.peak
		if got := n.siteIntensity(0, 0, tc.arriving, 0.5, 1); got != tc.want {
			t.Errorf("peak %g, arriving %g: got %g want %g", tc.peak, tc.arriving, got, tc.want)
		}
	}
}

func TestRepeatedIntensity(t *testing.T) {
	n := &Nowcast{recentCell: 1, recent: newRaster(1, 1), repeated: newRaster(1, 1)}
	n.recent.v[0] = 50
	for _, tc := range []struct{ repeated, arriving, weight, want float32 }{
		{0, 30, 1, 30},
		{30, 28, 1, 28},
		{42, 0, 1, 0},
		{42, 20, 1, 20},
		{42, 30, 0.5, 36},
		{42, 30, 1, 42},
		{42, 45, 1, 45},
		{50, 30, 1, 44},
	} {
		n.repeated.v[0] = tc.repeated
		if got := n.siteIntensity(0, 0, tc.arriving, 0, tc.weight); got != tc.want {
			t.Errorf("repeated %g, arriving %g, weight %g: got %g want %g", tc.repeated, tc.arriving, tc.weight, got, tc.want)
		}
	}
}
