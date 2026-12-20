package archive

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/fetch"
	"github.com/hstin-de/wmtiles-server/internal/model"
	"github.com/hstin-de/wmtiles-server/internal/store"
	"github.com/hstin-de/wmtiles/encoder"
	"github.com/hstin-de/wmtiles/format"
	"github.com/hstin-de/wmtiles/reader"
)

type source string

func (s source) ID() string     { return string(s) }
func (source) Provider() string { return "test" }
func (source) Fetch(context.Context, *fetch.Client, time.Time, int, []model.Field) (map[string][]byte, error) {
	return nil, nil
}

var day = time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

func addRun(t *testing.T, st *store.Store, m string, run time.Time, hours int) {
	t.Helper()
	addRunOn(t, st, m, run, hours, 8, 4, 1, func(h, x, y int) float32 { return float32(h) })
}

func addRunOn(t *testing.T, st *store.Store, m string, run time.Time, hours, nx, ny int, cell float64, val func(h, x, y int) float32) {
	t.Helper()
	base, err := st.TempPath(m, run)
	if err != nil {
		t.Fatal(err)
	}
	pe, err := encoder.NewPartEncoder(encoder.Options{
		ReferenceForecastTime: run, Provider: "test", Model: m,
		Series: []encoder.SeriesSpec{{ShortName: "temperature_2m", Unit: "°C", Precision: 0.1}},
	}, base, encoder.PartOptions{HeadEnd: run.Add(6 * time.Hour), Step: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	for h := range hours + 1 {
		tk, err := format.TimeKeyFromUnixMs(run.Add(time.Duration(h) * time.Hour).UnixMilli())
		if err != nil {
			t.Fatal(err)
		}
		vals := make([]float32, nx*ny)
		for i := range vals {
			vals[i] = val(h, i%nx, i/nx)
		}
		err = pe.EncodeRawGridBlock(encoder.RawGridSpec{
			Series: "temperature_2m", TimeKey: tk, Nx: nx, Ny: ny, Lat0: 50, Lon0: 5, DX: cell, DY: -cell, Precision: 0.1,
		}, vals)
		if err != nil {
			t.Fatal(err)
		}
	}
	parts, err := pe.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddRun(m, run, parts); err != nil {
		t.Fatal(err)
	}
}

func TestBuild(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir, store.Keep{Runs: 2, Archives: 2})
	if err != nil {
		t.Fatal(err)
	}
	a := Archive{Name: "a", Models: []*model.Model{{Source: source("m")}, {Source: source("absent")}}}
	latest := func() (l store.Archive, ok bool) {
		b, err := os.ReadFile(filepath.Join(dir, "a", "latest.json"))
		return l, err == nil && json.Unmarshal(b, &l) == nil
	}
	build := func() {
		t.Helper()
		if err := a.Build(st); err != nil {
			t.Fatal(err)
		}
	}

	build()
	if _, ok := latest(); ok {
		t.Fatal("an archive without a single run")
	}

	addRun(t, st, "m", day, 30)
	addRun(t, st, "m", day.Add(6*time.Hour), 30)
	files, err := runFiles(st, "m")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range files {
		names = append(names, filepath.Base(f))
	}
	if !slices.Equal(names[:2], []string{"2026-12-10T0000Z.head.wmt", "2026-12-10T0600Z.head.wmt"}) || len(names) < 3 {
		t.Fatalf("link order %v", names)
	}

	build()
	l, ok := latest()
	if !ok || !l.First.Equal(day) || !l.Last.Equal(day.Add(36*time.Hour)) {
		t.Fatalf("latest.json %+v", l)
	}

	time.Sleep(1100 * time.Millisecond)
	build()
	if again, _ := latest(); again.File != l.File {
		t.Fatalf("built %s again from the same runs as %s", again.File, l.File)
	}

	addRun(t, st, "m", day.Add(12*time.Hour), 30)
	build()
	if l, _ := latest(); !l.First.Equal(day.Add(6*time.Hour)) || !l.Last.Equal(day.Add(42*time.Hour)) {
		t.Fatalf("latest.json after a new run %+v", l)
	}
}

func TestBuildModelsAnswerInOrder(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir, store.Keep{Runs: 2, Archives: 2})
	if err != nil {
		t.Fatal(err)
	}
	nan := float32(math.NaN())
	addRunOn(t, st, "national", day, 3, 8, 4, 1, func(h, x, y int) float32 {
		if x > 3 {
			return nan
		}
		return 100
	})
	addRunOn(t, st, "fine", day, 3, 32, 16, 0.25, func(h, x, y int) float32 { return 200 })
	a := Archive{Name: "a", Models: []*model.Model{{Source: source("national")}, {Source: source("fine")}}}
	if err := a.Build(st); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "a", "latest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var l store.Archive
	if err := json.Unmarshal(b, &l); err != nil {
		t.Fatal(err)
	}
	r, err := reader.Open(filepath.Join(dir, "a", l.File))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	tk, err := format.TimeKeyFromUnixMs(day.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name     string
		lat, lon float64
		want     float32
	}{
		{"inside the area", 49, 6, 100},
		{"outside the area", 49, 10, 200},
	} {
		got, err := r.ReadSample("temperature_2m", tk, c.lat, c.lon)
		if err != nil || got != c.want {
			t.Errorf("%s: got %v, %v, want %v", c.name, got, err, c.want)
		}
	}
}
