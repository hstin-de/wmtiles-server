package ingest

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/hstin-de/wmtiles/accum"
	"github.com/hstin-de/wmtiles/parser"
	"github.com/hstin-de/wmtiles/regrid"
)

type grid struct {
	nx, ny     int
	lat0, lon0 float64
	dx, dy     float64
}

func (g grid) same(o grid) bool {
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-6 }
	return g.nx == o.nx && g.ny == o.ny && near(g.lat0, o.lat0) && near(g.lon0, o.lon0) && near(g.dx, o.dx) && near(g.dy, o.dy)
}

type nativeGrid struct {
	cells  int
	target regrid.Target
	table  *regrid.Table
}

type decodeError struct{ error }

func (e decodeError) Unwrap() error { return e.error }

func (j *job) decodeStep(msgs map[string][]byte) decoded {
	d := decoded{fields: map[string]accum.Field{}}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for name, msg := range msgs {
		j.cpu <- struct{}{}
		wg.Go(func() {
			defer func() { <-j.cpu }()
			t0 := time.Now()
			f, g, err := decodeField(msg, j.native)
			j.clock.decode.Add(int64(time.Since(t0)))
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err != nil:
				d.err = cmp.Or(d.err, fmt.Errorf("%s: %w", name, err))
			case len(d.fields) > 0 && !d.grid.same(g):
				d.err = fmt.Errorf("%s: fields of one step are on different grids", name)
			default:
				d.grid = g
				d.fields[name] = f
			}
		})
	}
	wg.Wait()
	return d
}

func decodeField(msg []byte, native *nativeGrid) (accum.Field, grid, error) {
	m, _, err := parser.ParseMessage(msg, nil)
	if err != nil {
		return accum.Field{}, grid{}, decodeError{err}
	}
	h := &m.Header
	vals := m.DataValues
	if h.HasBitmap {
		miss, nan := float32(h.MissingValue), float32(math.NaN())
		for i, v := range vals {
			if v == miss {
				vals[i] = nan
			}
		}
	}
	f := accum.Field{From: h.StepStart, To: h.StepEnd}
	if native == nil {
		if h.Unstructured {
			return f, grid{}, errors.New("unstructured grid without a regrid target")
		}
		lat0, dy, lon0, dx := h.Axes()
		f.Values = vals
		return f, grid{h.Nx, h.Ny, lat0, lon0, dx, dy}, nil
	}
	if !h.Unstructured || len(vals) != native.cells {
		return f, grid{}, errors.New("expected the native grid")
	}
	t := native.target
	f.Values = make([]float32, t.Nx*t.Ny)
	native.table.Apply(vals, f.Values)
	return f, grid{t.Nx, t.Ny, t.Lat0, t.Lon0, t.DX, t.DY}, nil
}
