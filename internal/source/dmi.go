package source

import (
	"context"
	"fmt"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/fetch"
	"github.com/hstin-de/wmtiles-server/internal/model"
	"github.com/hstin-de/wmtiles/parser"
)

func DMI() model.Source { return dmi{} }

type dmi struct{}

func (dmi) ID() string       { return "harmonie-dini" }
func (dmi) Provider() string { return "DMI" }

func (dmi) url(run time.Time, step int) string {
	const stamp = "2006-01-02T150405Z"
	run = run.UTC()
	return fmt.Sprintf("https://dmi-opendata.s3-eu-north-1.amazonaws.com/forecastdata/HARMONIE_DINI_SF/HARMONIE_DINI_SF_%s_%s.grib",
		run.Format(stamp), run.Add(time.Duration(step)*time.Hour).Format(stamp))
}

func (d dmi) Fetch(ctx context.Context, c *fetch.Client, run time.Time, step int, want []model.Field) (map[string][]byte, error) {
	base := d.url(run, step)
	idx, err := c.Get(ctx, base+".index")
	if err != nil {
		return nil, err
	}
	names, ranges, err := gfsPick(string(idx), want)
	if err != nil {
		return nil, fmt.Errorf("%s.index: %w", base, err)
	}
	return getRanges(ctx, c, base, names, ranges)
}

func (d dmi) Cells(ctx context.Context, c *fetch.Client, run time.Time) (lat, lon []float32, err error) {
	const field = "TMP:2 m above ground"
	msgs, err := d.Fetch(ctx, c, run, 0, []model.Field{{Name: field}})
	if err != nil {
		return nil, nil, err
	}
	return cellsOf(msgs[field])
}

func cellsOf(msg []byte) (lat, lon []float32, err error) {
	if msg == nil {
		return nil, nil, fmt.Errorf("no field to take the grid from")
	}
	lat64, lon64, err := parser.Coordinates(msg)
	if err != nil {
		return nil, nil, err
	}
	lat, lon = make([]float32, len(lat64)), make([]float32, len(lon64))
	for i := range lat64 {
		lat[i] = float32(lat64[i])
		if lon64[i] > 180 {
			lon64[i] -= 360
		}
		lon[i] = float32(lon64[i])
	}
	return lat, lon, nil
}
