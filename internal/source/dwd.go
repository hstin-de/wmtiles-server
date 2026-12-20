package source

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/fetch"
	"github.com/hstin-de/wmtiles-server/internal/model"
	"github.com/hstin-de/wmtiles/parser"
)

func DWD(name string) model.Source { return dwd{name: name} }

func DWDEnsemble(name string) model.Source { return dwd{name: name, members: true} }

type dwd struct {
	name    string
	members bool
}

func (d dwd) ID() string     { return d.name }
func (dwd) Provider() string { return "DWD" }

func (d dwd) url(param string, run time.Time, step int) string {
	run = run.UTC()
	member := ""
	if name, n, ok := strings.Cut(param, "#"); ok {
		k, _ := strconv.Atoi(n)
		param, member = name, fmt.Sprintf("/e/%02d", k)
	}
	if name, level, ok := strings.Cut(param, "/"); ok {
		kind, value, _ := strings.Cut(level, "/")
		param = name + "/lvt1/" + kind + "/lv1/" + value
	}
	return fmt.Sprintf("https://opendata.dwd.de/weather/nwp/v1/m/%s/p/%s/r/%s%%3A%s%s/s/PT%03dH00M.grib2",
		d.name, param, run.Format("2006-01-02T15"), run.Format("04"), member, step)
}

func (d dwd) Fetch(ctx context.Context, c *fetch.Client, run time.Time, step int, want []model.Field) (map[string][]byte, error) {
	out := map[string][]byte{}
	var mu sync.Mutex
	var first error
	var wg sync.WaitGroup
	for _, w := range want {
		wg.Go(func() {
			b, err := c.Get(ctx, d.url(w.Name, run, step))
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				first = cmp.Or(first, err)
				return
			}
			out[w.Name] = b
		})
	}
	wg.Wait()
	return out, first
}

func (d dwd) Cells(ctx context.Context, c *fetch.Client, run time.Time) (lat, lon []float32, err error) {
	read := func(param string) ([]float32, error) {
		b, err := c.Get(ctx, d.url(param, run, 0))
		if err != nil {
			return nil, err
		}
		g, _, err := parser.ParseMessage(b, nil)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", param, err)
		}
		if !g.Header.Unstructured {
			return nil, fmt.Errorf("%s: expected the native grid", param)
		}
		return g.DataValues, nil
	}
	clat, clon := "CLAT", "CLON"
	if d.members {
		clat, clon = "CLAT#1", "CLON#1"
	}
	if lat, err = read(clat); err != nil {
		return nil, nil, err
	}
	if lon, err = read(clon); err != nil {
		return nil, nil, err
	}
	peak := float32(0)
	for _, v := range lat {
		peak = max(peak, float32(math.Abs(float64(v))))
	}
	if peak < 3.2 {
		for i := range lat {
			lat[i] *= 180 / math.Pi
			lon[i] *= 180 / math.Pi
		}
	}
	return lat, lon, nil
}
