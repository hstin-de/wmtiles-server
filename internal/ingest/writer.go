package ingest

import (
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/model"
	"github.com/hstin-de/wmtiles/encoder"
	"github.com/hstin-de/wmtiles/format"
	"github.com/hstin-de/wmtiles/reader"
)

const coveredKey = "covered"

const finishers = 2

type writer struct {
	pe               *encoder.PartEncoder
	run              time.Time
	grid             grid
	hasGrid          bool
	written, dropped atomic.Int64
}

func newWriter(o Options, vars []model.Variable) (*writer, error) {
	base, err := o.Store.TempPath(o.Model.ID(), o.Run)
	if err != nil {
		return nil, err
	}
	specs := make([]encoder.SeriesSpec, len(vars), len(vars)+1)
	maps := false
	for i, v := range vars {
		specs[i] = encoder.SeriesSpec{ShortName: v.Name, Unit: v.Unit, Precision: v.Precision, Statistic: v.Stat.Format(), NoMap: !v.Map}
		if v.Code {
			specs[i].Role = format.RoleCode
		}
		if v.Static {
			specs[i].Role = format.RoleStatic
		}
		maps = maps || v.Map
	}
	specs = append(specs, encoder.SeriesSpec{ShortName: weight.Name, Precision: weight.Precision, Role: format.RoleWeight, NoMap: !maps})
	pe, err := encoder.NewPartEncoder(encoder.Options{
		ReferenceForecastTime: o.Run.UTC(), Provider: o.Model.Source.Provider(), Model: o.Model.Name, Series: specs,
		Metadata: map[string]any{coveredKey: o.Covered},
	}, base, encoder.PartOptions{HeadEnd: o.Model.Next(o.Run), Step: time.Hour, Finishers: finishers})
	if err != nil {
		return nil, err
	}
	return &writer{pe: pe, run: o.Run}, nil
}

func (w *writer) setGrid(g grid) error {
	if !w.hasGrid {
		w.grid, w.hasGrid = g, true
		return nil
	}
	if !w.grid.same(g) {
		return errors.New("grid changed within the run")
	}
	return nil
}

func (w *writer) write(v model.Variable, hour int, vals []float32) error {
	tk, err := format.TimeKeyFromUnixMs(w.run.Add(time.Duration(hour) * time.Hour).UnixMilli())
	if err != nil {
		return err
	}
	g := w.grid
	err = w.pe.EncodeRawGridBlock(encoder.RawGridSpec{
		Series: v.Name, TimeKey: tk,
		Nx: g.nx, Ny: g.ny, Lat0: g.lat0, Lon0: g.lon0, DY: g.dy, DX: g.dx,
		Precision: v.Precision,
	}, vals)
	if errors.Is(err, encoder.ErrPartClosed) {
		w.dropped.Add(1)
		return nil
	}
	if err == nil {
		w.written.Add(1)
	}
	return err
}

func (w *writer) flush(hour int) error {
	if err := w.pe.Flush(w.run.Add(time.Duration(hour) * time.Hour)); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}

func (w *writer) finish() ([]encoder.Part, error) {
	parts, err := w.pe.Finish()
	if err != nil {
		return nil, fmt.Errorf("write: %w", err)
	}
	return parts, nil
}

func (w *writer) abort() { w.pe.Close() }

func Covered(path string) (map[string]int, error) {
	r, err := reader.Open(path)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	out := map[string]int{}
	in, _ := r.Snapshot.Metadata[coveredKey].(map[string]any)
	for name, v := range in {
		hour, ok := v.(float64)
		if !ok {
			return nil, fmt.Errorf("%s: %s %v is no hour", path, coveredKey, v)
		}
		out[name] = int(hour)
	}
	return out, nil
}
