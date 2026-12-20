package radar

import (
	"math"

	"github.com/hstin-de/wmtiles-server/internal/radar/nowcast"
)

type output struct {
	grid Grid
	*nowcast.Mapping
	box    box
	whole  bool
	motion *drift
}

type box struct{ west, south, east, north float64 }

func (b box) union(o box) box {
	return box{min(b.west, o.west), min(b.south, o.south), max(b.east, o.east), max(b.north, o.north)}
}

func (b box) holds(o box) bool {
	return o.west >= b.west && o.south >= b.south && o.east <= b.east && o.north <= b.north
}

func coverage(dbz []float32, g *Grid) (b box, any bool) {
	b = box{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
	const stride = 8
	for y := 0; y < g.Ny; y += stride {
		for x := 0; x < g.Nx; x += stride {
			if v := dbz[y*g.Nx+x]; v != v {
				continue
			}
			lon, lat := g.Degrees(float64(x), float64(y))
			b = b.union(box{lon, lat, lon, lat})
			any = true
		}
	}
	return b, any
}

const degree = 111200.0

func outputFor(g *Grid, cover box) *output {
	if g.Proj == nil {
		o := &output{grid: *g, Mapping: nowcast.Identity(g.Nx, g.Ny), whole: true}
		o.motion = driftFor(g, &o.grid)
		return o
	}
	const spare = 0.5
	b := box{
		math.Floor(cover.west - spare), math.Floor(cover.south - spare),
		math.Ceil(cover.east + spare), math.Ceil(cover.north + spare),
	}
	const neat = 1e-4
	dy := math.Floor(g.DY/degree/neat) * neat
	dx := math.Floor(g.DX/degree/math.Cos(b.south*math.Pi/180)/neat) * neat
	o := &output{box: b, grid: Grid{
		Nx: int(math.Ceil((b.east-b.west)/dx)) + 1, Ny: int(math.Ceil((b.north-b.south)/dy)) + 1,
		X0: b.west, Y0: b.north, DX: dx, DY: dy,
	}}
	o.Mapping = place(g, &o.grid)
	o.motion = driftFor(g, &o.grid)
	return o
}

func (o *output) fits(cover box) bool { return o.whole || o.box.holds(cover) }

func place(g, out *Grid) *nowcast.Mapping {
	return nowcast.NewMapping(out.Nx, out.Ny, func(x, y int) (col, row float64) {
		return g.Position(out.Degrees(float64(x), float64(y)))
	})
}
