package places

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/hstin-de/wmtiles/encoder"
)

var demRows = []int{-90, -85, -80, -70, -60, -50, -40, -30, -20, -10, 0, 10, 20, 30, 40, 50, 60, 70, 80, 85, 90}

func heights(dir string, south, north, west int) (encoder.RawGridSpec, []float32, error) {
	per := columns(max(abs(south), abs(north)))
	nx, ny := 10*per+1, (north-south)*1200+1
	if south == -90 {
		ny--
	}
	vals := make([]float32, nx*ny)
	land := false
	for j0 := 0; j0 < ny; j0 += 1200 {
		lat := north - j0/1200 - 1
		var ts [11]*tile
		for k := range ts {
			t, err := load(dir, lat, wrap(west+k))
			if err != nil {
				return encoder.RawGridSpec{}, nil, err
			}
			ts[k] = t
		}
		for k, t := range ts {
			if t == nil {
				continue
			}
			n := per
			if k == 10 {
				n = 1
			}
			var east *tile
			if k < 10 {
				east = ts[k+1]
			}
			for r := range min(1200, ny-j0) {
				t.row(r, per, east, vals[(j0+r)*nx+k*per:][:n])
			}
		}
	}
	for _, v := range vals {
		if v != 0 {
			land = true
			break
		}
	}
	if !land {
		return encoder.RawGridSpec{}, nil, nil
	}
	return encoder.RawGridSpec{
		Series: "elevation", Nx: nx, Ny: ny, Lat0: float64(north), Lon0: float64(west),
		Provider: "Copernicus", Model: "GLO-90",
		DY: -1.0 / 1200, DX: 1 / float64(per), Precision: 5,
	}, vals, nil
}

type tile struct {
	w int
	v []float32
}

func load(dir string, lat, lon int) (*tile, error) {
	ns, ew := "N", "E"
	if lat < 0 {
		ns = "S"
	}
	if lon < 0 {
		ew = "W"
	}
	path := filepath.Join(dir, fmt.Sprintf("Copernicus_DSM_COG_30_%s%02d_00_%s%03d_00_DEM.tif", ns, abs(lat), ew, abs(lon)))
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	w, h, v, err := readTile(path)
	if err != nil {
		return nil, err
	}
	if want := columns(max(abs(lat), abs(lat+1))); w != want || h != 1200 {
		return nil, fmt.Errorf("%s: %dx%d cells, want %dx1200", path, w, h, want)
	}
	return &tile{w, v}, nil
}

func (t *tile) row(r, per int, east *tile, dst []float32) {
	src := t.v[r*t.w : (r+1)*t.w]
	if t.w == per {
		copy(dst, src)
		return
	}
	for i := range dst {
		x := float64(i) * float64(t.w) / float64(per)
		x0 := int(x)
		a, b := src[x0], float32(0)
		switch {
		case x0+1 < t.w:
			b = src[x0+1]
		case east != nil:
			b = east.v[r*east.w]
		}
		dst[i] = a + (b-a)*float32(x-float64(x0))
	}
}

func columns(far int) int {
	switch {
	case far <= 50:
		return 1200
	case far <= 60:
		return 800
	case far <= 70:
		return 600
	case far <= 80:
		return 400
	case far <= 85:
		return 240
	}
	return 120
}

func wrap(lon int) int {
	if lon >= 180 {
		return lon - 360
	}
	return lon
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
