package radar

import (
	"math"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/radar/proj"
)

const NoEcho = 0

type Grid struct {
	Proj   proj.Proj
	Nx, Ny int
	X0, Y0 float64
	DX, DY float64
}

func (g *Grid) Cells() int { return g.Nx * g.Ny }

func (g *Grid) Same(o *Grid) bool {
	return g.Nx == o.Nx && g.Ny == o.Ny && g.X0 == o.X0 && g.Y0 == o.Y0 && g.DX == o.DX && g.DY == o.DY
}

func (g *Grid) Position(lon, lat float64) (col, row float64) {
	x, y := lon, lat
	if g.Proj != nil {
		x, y = g.Proj.Forward(lon, lat)
	}
	return (x - g.X0) / g.DX, (g.Y0 - y) / g.DY
}

func (g *Grid) Degrees(col, row float64) (lon, lat float64) {
	x, y := g.X0+col*g.DX, g.Y0-row*g.DY
	if g.Proj != nil {
		return g.Proj.Inverse(x, y)
	}
	return x, y
}

type Frame struct {
	Time time.Time
	Grid *Grid
	DBZ  []float32
}

var nan = float32(math.NaN())
