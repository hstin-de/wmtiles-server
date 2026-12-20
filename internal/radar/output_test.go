package radar

import (
	"math"
	"testing"

	"github.com/hstin-de/wmtiles-server/internal/radar/nowcast"
	"github.com/hstin-de/wmtiles-server/internal/radar/proj"
)

func operaGrid(t *testing.T) *Grid {
	p, err := proj.Parse("+proj=laea +lat_0=55.0 +lon_0=10.0 +x_0=1950000.0 +y_0=-2100000.0 +units=m +ellps=WGS84")
	if err != nil {
		t.Fatal(err)
	}
	return &Grid{Proj: p, Nx: 3800, Ny: 4400, X0: 500, Y0: -500, DX: 1000, DY: 1000}
}

func TestProjectedMapping(t *testing.T) {
	g := operaGrid(t)
	frame := make([]float32, g.Cells())
	for i := range frame {
		frame[i] = nan
	}
	for _, at := range [][2]float64{{-9.1, 38.7}, {24.9, 60.2}, {10, 51}} {
		c, r := g.Position(at[0], at[1])
		for y := int(r) - 200; y < int(r)+200; y++ {
			for x := int(c) - 200; x < int(c)+200; x++ {
				frame[y*g.Nx+x] = 0
			}
		}
	}
	cover, any := coverage(frame, g)
	if !any || cover.west > -11 || cover.west < -12 || cover.north < 62 || cover.north > 62.5 {
		t.Fatalf("coverage %+v", cover)
	}
	o := outputFor(g, cover)
	out := &o.grid
	if out.DY != 0.0089 || out.DX != 0.0109 || out.X0 != -13 || out.Y0 != 63 {
		t.Fatalf("cells of %g x %g degrees from %g, %g", out.DX, out.DY, out.X0, out.Y0)
	}
	if !o.fits(cover) || o.fits(cover.union(box{-20, 40, -20, 40})) {
		t.Error("what fits the output is not what it holds")
	}
	for i := range frame {
		frame[i] = float32(i % g.Nx)
	}
	warped := make([]float32, out.Cells())
	nowcast.Warp(frame, g.Nx, g.Ny, o.Mapping, warped)
	var worst float64
	var inside int
	for y := 0; y < out.Ny; y += 37 {
		lat := out.Y0 - float64(y)*out.DY
		for x := 0; x < out.Nx; x += 41 {
			c, r := g.Position(out.X0+float64(x)*out.DX, lat)
			v := warped[y*out.Nx+x]
			if c < 0 || r < 0 || c > float64(g.Nx-1) || r > float64(g.Ny-1) {
				continue
			}
			inside++
			worst = max(worst, math.Abs(float64(v)-c))
		}
	}
	if worst > 0.01 || inside < 5000 {
		t.Errorf("%d places looked at, off by up to %.4f cells", inside, worst)
	}
}

func TestOutputInDegreesIsTheGrid(t *testing.T) {
	g := &Grid{Nx: 7000, Ny: 3500, X0: -129.995, Y0: 54.995, DX: 0.01, DY: 0.01}
	o := outputFor(g, box{})
	if !o.grid.Same(g) || !o.fits(box{-200, -90, 200, 90}) {
		t.Fatalf("output %+v", o.grid)
	}
}
