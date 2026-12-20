package area

import "testing"

func TestCountriesWeights(t *testing.T) {
	nl := Countries("NLD")
	places := []struct {
		name     string
		lat, lon float64
		lo, hi   float32
	}{
		{"Amsterdam", 52.37, 4.90, 1, 1},
		{"Maastricht, the far south", 50.85, 5.69, 1, 1},
		{"Aachen, 5 km past the border", 50.78, 6.08, 0.9, 0.999},
		{"Antwerp, 25 km past the border", 51.22, 4.40, 0.1, 0.6},
		{"North Sea, 30 km off the coast", 52.50, 4.15, 0.05, 0.5},
		{"Bonn, 70 km past the border", 50.73, 7.10, 0, 0},
		{"Frankfurt", 50.11, 8.68, 0, 0},
		{"Hamburg", 53.55, 9.99, 0, 0},
		{"Paris", 48.86, 2.35, 0, 0},
		{"North Sea, 150 km off the coast", 53.50, 2.00, 0, 0},
	}
	grids := []struct {
		name               string
		nx, ny             int
		lat0, lon0, dx, dy float64
	}{
		{"south to north", 300, 180, 47, -2, 0.05, 0.05},
		{"north to south", 300, 180, 56, -2, 0.05, -0.05},
		{"longitudes from 0 to 360", 7200, 180, 47, 0, 0.05, 0.05},
	}
	for _, g := range grids {
		weights := nl.Weights(g.nx, g.ny, g.lat0, g.lon0, g.dx, g.dy)
		for _, p := range places {
			lon := p.lon
			if lon < g.lon0 {
				lon += 360
			}
			x, y := int((lon-g.lon0)/g.dx+0.5), int((p.lat-g.lat0)/g.dy+0.5)
			if got := weights[y*g.nx+x]; got < p.lo || got > p.hi {
				t.Errorf("%s, %s: weight %v, want %v to %v", g.name, p.name, got, p.lo, p.hi)
			}
		}
		full, part := 0, 0
		for i, w := range weights {
			switch {
			case w == 1:
				full++
			case w > 0:
				part++
			}
			if i%g.nx > 0 {
				if d := w - weights[i-1]; d > 0.35 || d < -0.35 {
					t.Fatalf("%s: the weight jumps from %v to %v at cell %d", g.name, weights[i-1], w, i)
				}
			}
		}
		if full < 1700 || full > 2500 || part < 2000 || part > 4500 {
			t.Errorf("%s: %d cells with full weight, %d in the transition", g.name, full, part)
		}
	}
}

func TestSmooth(t *testing.T) {
	for _, c := range [][2]float64{{-1, 0}, {0, 0}, {0.25, 0.15625}, {0.5, 0.5}, {1, 1}, {2, 1}} {
		if got := Smooth(c[0]); got != c[1] {
			t.Errorf("Smooth(%v) = %v, want %v", c[0], got, c[1])
		}
	}
}

func TestCountriesOutsideTheGrid(t *testing.T) {
	for _, w := range Countries("NLD").Weights(100, 100, -40, 140, 0.1, 0.1) {
		if w != 0 {
			t.Fatal("the Netherlands reach Australia")
		}
	}
}
