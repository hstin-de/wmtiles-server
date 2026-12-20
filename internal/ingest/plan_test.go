package ingest

import (
	"context"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/fetch"
	"github.com/hstin-de/wmtiles-server/internal/model"
	"github.com/hstin-de/wmtiles-server/internal/store"
	"github.com/hstin-de/wmtiles/accum"
	"github.com/hstin-de/wmtiles/reader"
)

type nowhere struct{}

func (nowhere) ID() string       { return "m" }
func (nowhere) Provider() string { return "test" }
func (nowhere) Fetch(context.Context, *fetch.Client, time.Time, int, []model.Field) (map[string][]byte, error) {
	return nil, nil
}

var (
	temperature   = model.Series{Name: "temperature_2m", Precision: 0.01}
	precipitation = model.Series{Name: "precipitation", Precision: 0.01, Stat: model.Sum}
	warm          = model.Series{Name: "warm", Precision: 0.01}
	height        = model.Series{Name: "height", Precision: 1, Static: true}
)

func planModel() *model.Model {
	return &model.Model{
		Source: nowhere{},
		Runs:   []model.Run{model.At(0, 6, 12, 18).Every(3, 30)},
		Vars: map[model.Series]model.Input{
			temperature:   {Fields: []string{"t"}},
			precipitation: {Fields: []string{"tp"}},
			height:        {Fields: []string{"hsurf"}},
			warm: {From: []model.Series{temperature}, Derive: func(_ model.Place, in [][]float32, out []float32) {
				for i := range out {
					out[i] = in[0][i] + 100
				}
			}},
		},
	}
}

func TestPlan(t *testing.T) {
	run := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	steps := func(covered map[string]int) (all []int, firstStep []string) {
		j, err := newJob(Options{Model: planModel(), Run: run, Covered: covered})
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range j.hours {
			if want := j.wantAt(h); len(want) > 0 {
				all = append(all, h)
			}
		}
		for _, f := range j.wantAt(0) {
			firstStep = append(firstStep, f.Name)
		}
		return all, firstStep
	}

	all, first := steps(nil)
	slices.Sort(first)
	if !slices.Equal(all, []int{0, 3, 6, 9, 12, 15, 18, 21, 24, 27, 30}) || !slices.Equal(first, []string{"hsurf", "t"}) {
		t.Errorf("nothing covered: steps %v, step 0 %v", all, first)
	}
	all, _ = steps(map[string]int{temperature.Name: 18, precipitation.Name: 18, warm.Name: 24})
	if !slices.Equal(all, []int{0, 3, 6, 9, 15, 18, 21, 24, 27, 30}) {
		t.Errorf("covered up to 18: steps %v", all)
	}
	all, _ = steps(map[string]int{temperature.Name: 24, precipitation.Name: 24, warm.Name: 12})
	if !slices.Equal(all, []int{0, 3, 6, 9, 12, 15, 18, 21, 24, 27, 30}) {
		t.Errorf("warm covered up to 12: steps %v", all)
	}
	j, err := newJob(Options{Model: planModel(), Run: run, Covered: map[string]int{temperature.Name: 30, precipitation.Name: 30, warm.Name: 30}})
	if err != nil {
		t.Fatal(err)
	}
	if j.hours[j.lastFetch] != 9 {
		t.Errorf("covered to the end: waits for step %d", j.hours[j.lastFetch])
	}
}

func TestPlanWrite(t *testing.T) {
	run := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	st, err := store.Open(t.TempDir(), store.Keep{Runs: 2, Archives: 1})
	if err != nil {
		t.Fatal(err)
	}
	covered := map[string]int{temperature.Name: 18, precipitation.Name: 18, warm.Name: 24}
	o := Options{Model: planModel(), Run: run, Store: st, Covered: covered}
	j, err := newJob(o)
	if err != nil {
		t.Fatal(err)
	}
	g := grid{nx: 2, ny: 2, lat0: 50, lon0: 5, dx: 1, dy: -1}
	fill := func(v float32) []float32 { return []float32{v, v, v, v} }
	dl := &download{results: make([]chan decoded, len(j.hours)), slots: make(chan struct{}, len(j.hours))}
	for i, h := range j.hours {
		d := decoded{fields: map[string]accum.Field{}, grid: g}
		for _, f := range j.wantAt(h) {
			switch f.Name {
			case "t":
				d.fields["t"] = accum.Field{Values: fill(float32(h))}
			case "hsurf":
				d.fields["hsurf"] = accum.Field{Values: fill(123)}
			case "tp":
				d.fields["tp"] = accum.Field{From: 0, To: time.Duration(h) * time.Hour, Values: fill(float32(h))}
			}
		}
		dl.results[i] = make(chan decoded, 1)
		dl.results[i] <- d
		dl.slots <- struct{}{}
	}
	w, err := newWriter(o, j.vars)
	if err != nil {
		t.Fatal(err)
	}
	parts, err := j.write(context.Background(), dl, w)
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]map[int]float32{}
	for _, p := range parts {
		r, err := reader.Open(p.Path)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{temperature.Name, precipitation.Name, warm.Name} {
			keys, _ := r.SeriesTimeKeys(name)
			for _, k := range keys {
				v, err := r.ReadSample(name, k, 49.5, 5.5)
				if err != nil {
					t.Fatal(err)
				}
				if got[name] == nil {
					got[name] = map[int]float32{}
				}
				got[name][int(time.UnixMilli(k.UnixMs()).Sub(run)/time.Hour)] = v
			}
		}
		r.Close()
	}
	hours := func(from, to int) []int {
		var out []int
		for h := from; h <= to; h++ {
			out = append(out, h)
		}
		return out
	}
	want := map[string][]int{
		temperature.Name:   append(hours(0, 6), hours(19, 30)...),
		precipitation.Name: append(hours(1, 6), hours(19, 30)...),
		warm.Name:          append(hours(0, 6), hours(25, 30)...),
	}
	for name, hs := range want {
		var have []int
		for h := range got[name] {
			have = append(have, h)
		}
		slices.Sort(have)
		if !slices.Equal(have, hs) {
			t.Errorf("%s written at %v, want %v", name, have, hs)
			continue
		}
		for _, h := range hs {
			v := map[string]float32{temperature.Name: float32(h), precipitation.Name: 1, warm.Name: float32(h) + 100}[name]
			if d := got[name][h] - v; math.Abs(float64(d)) > 0.02 {
				t.Errorf("%s at hour %d is %v, want %v", name, h, got[name][h], v)
			}
		}
	}

	r, err := reader.Open(parts[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	res, err := r.ReadPoint(reader.PointQuery{Series: []string{temperature.Name}, Lat: 49.5, Lon: 5.5, Along: []string{height.Name}})
	if err != nil || len(res) != 7 {
		t.Fatalf("head: %v, %v", res, err)
	}
	for _, p := range res {
		if p.Along[0] != 123 {
			t.Errorf("height at %v is %v, want 123", p.TimeKey, p.Along[0])
		}
	}

	left, err := Covered(parts[0].Path)
	if err != nil || len(left) != len(covered) || left[warm.Name] != 24 {
		t.Errorf("the run keeps %v (%v), want %v", left, err, covered)
	}
}
