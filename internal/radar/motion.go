package radar

import (
	"math"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/radar/nowcast"
)

const driftKM = 16.0

type drift struct {
	grid        Grid
	col, row    []float32
	east, north [][2]float32
}

func driftFor(g, out *Grid) *drift {
	n := max(int(math.Round(driftKM*1000/(out.DY*degree))), 1)
	d := &drift{grid: Grid{
		Nx: (out.Nx + n - 1) / n, Ny: (out.Ny + n - 1) / n,
		X0: out.X0 + float64(n-1)/2*out.DX, Y0: out.Y0 - float64(n-1)/2*out.DY,
		DX: float64(n) * out.DX, DY: float64(n) * out.DY,
	}}
	cells := d.grid.Cells()
	d.col, d.row = make([]float32, cells), make([]float32, cells)
	d.east, d.north = make([][2]float32, cells), make([][2]float32, cells)
	perHour := float64(time.Hour / Step)
	for y := range d.grid.Ny {
		for x := range d.grid.Nx {
			i := y*d.grid.Nx + x
			lon, lat := d.grid.Degrees(float64(x), float64(y))
			col, row := g.Position(lon, lat)
			d.col[i], d.row[i] = float32(col), float32(row)
			for axis, to := range [2][2]float64{{col + 1, row}, {col, row + 1}} {
				lon1, lat1 := g.Degrees(to[0], to[1])
				d.east[i][axis] = float32((lon1 - lon) * math.Cos(lat*math.Pi/180) * degree / 1000 * perHour)
				d.north[i][axis] = float32((lat1 - lat) * degree / 1000 * perHour)
			}
		}
	}
	return d
}

func (d *drift) read(f *nowcast.Flow, dbz []float32, g *Grid, u, v []float32) {
	for i := range u {
		x, y := int(math.Round(float64(d.col[i]))), int(math.Round(float64(d.row[i])))
		if x < 0 || y < 0 || x >= g.Nx || y >= g.Ny || dbz[y*g.Nx+x] != dbz[y*g.Nx+x] {
			u[i], v[i] = nan, nan
			continue
		}
		mu, mv := f.At(d.col[i], d.row[i])
		u[i] = mu*d.east[i][0] + mv*d.east[i][1]
		v[i] = mu*d.north[i][0] + mv*d.north[i][1]
	}
}
