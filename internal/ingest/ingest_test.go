package ingest

import (
	"math"
	"testing"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/model"
	"github.com/hstin-de/wmtiles/accum"
)

func TestPerStep(t *testing.T) {
	h := time.Hour
	f := func(from, to int, v float32) *accum.Field {
		return &accum.Field{From: time.Duration(from) * h, To: time.Duration(to) * h, Values: []float32{v}}
	}
	sum, mean, energy := model.Field{Stat: model.Sum}, model.Field{Stat: model.Mean}, model.Field{Stat: model.Sum, Rate: true}
	cases := []struct {
		name      string
		in        model.Field
		cur, prev *accum.Field
		want      float32
	}{
		{"sum since start, first step", sum, f(0, 1, 1.5), nil, 1.5},
		{"sum since start", sum, f(0, 3, 4), f(0, 2, 1), 3},
		{"sum, flat with packing noise", sum, f(0, 3, 0.99), f(0, 2, 1), 0},
		{"sum, new interval", sum, f(6, 7, 0.8), f(0, 6, 5), 0.8},
		{"mean since start", mean, f(0, 2, 20), f(0, 1, 10), 30},
		{"energy to mean rate", energy, f(0, 6, 3*3600*5+100), f(0, 3, 100), 5},
		{"energy, first step", energy, f(0, 3, 3*3600*7), nil, 7},
	}
	for _, c := range cases {
		got, err := perStep(c.in, *c.cur, c.prev)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if d := got[0] - c.want; d > 1e-4 || d < -1e-4 {
			t.Errorf("%s: got %v, want %v", c.name, got[0], c.want)
		}
	}
}

func TestFill(t *testing.T) {
	step := func(hour int, v float32) *stepField { return &stepField{hour: hour, vals: []float32{v}} }
	run := func(s model.Series, before int, a, b, c, d *stepField) map[int]float32 {
		out := map[int]float32{}
		if err := fill(s, s.Stat, before, a, b, c, d, nil, func(hour int, vals []float32) error {
			out[hour] = vals[0]
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	instant, sum := model.Series{}, model.Series{Stat: model.Sum}
	mean, peak := model.Series{Stat: model.Mean}, model.Series{Stat: model.Max}
	smooth := model.Series{Curve: model.Smooth}
	bounded := model.Series{Curve: model.Smooth, Range: [2]float64{0, 100}}
	cases := []struct {
		name string
		got  map[int]float32
		want map[int]float32
	}{
		{"instant at the start of a run", run(instant, 0, nil, nil, step(0, 5), nil), map[int]float32{0: 5}},
		{"instant between two steps", run(instant, 3, nil, step(3, 6), step(6, 12), nil), map[int]float32{4: 8, 5: 10, 6: 12}},
		{"instant after a step the provider left out", run(instant, 6, nil, step(3, 3), step(9, 15), nil),
			map[int]float32{4: 5, 5: 7, 6: 9, 7: 11, 8: 13, 9: 15}},
		{"sum over three hours", run(sum, 0, nil, nil, step(3, 6), nil), map[int]float32{1: 2, 2: 2, 3: 2}},
		{"sum of an hourly step", run(sum, 3, nil, step(3, 1), step(4, 1.5), nil), map[int]float32{4: 1.5}},
		{"mean over six hours", run(mean, 6, nil, step(6, 10), step(12, 40), nil),
			map[int]float32{7: 40, 8: 40, 9: 40, 10: 40, 11: 40, 12: 40}},
		{"maximum of its own step only", run(peak, 6, nil, step(3, 20), step(9, 30), nil), map[int]float32{7: 30, 8: 30, 9: 30}},
		{"smooth on a line", run(smooth, 3, step(0, 0), step(3, 3), step(6, 6), step(9, 9)), map[int]float32{4: 4, 5: 5, 6: 6}},
		{"smooth over a peak", run(smooth, 3, step(0, 0), step(3, 10), step(6, 10), step(9, 0)),
			map[int]float32{4: 11.111111, 5: 11.111111, 6: 10}},
		{"smooth without neighbours", run(smooth, 3, nil, step(3, 0), step(6, 3), nil), map[int]float32{4: 0.8888889, 5: 2.1111112, 6: 3}},
		{"smooth within its range", run(bounded, 3, step(0, 50), step(3, 100), step(6, 100), step(9, 50)),
			map[int]float32{4: 100, 5: 100, 6: 100}},
	}
	for _, c := range cases {
		if len(c.got) != len(c.want) {
			t.Errorf("%s: got %v, want %v", c.name, c.got, c.want)
			continue
		}
		for k, v := range c.want {
			if d := c.got[k] - v; d > 1e-4 || d < -1e-4 {
				t.Errorf("%s: got %v, want %v", c.name, c.got, c.want)
				break
			}
		}
	}
}

func TestSolarFill(t *testing.T) {
	top := func(hour int) []float32 {
		x := float32(0)
		if h := hour % 24; h > 6 && h <= 18 {
			x = float32(1000 * math.Sin(math.Pi*(float64(h)-6.5)/12))
		}
		return []float32{x}
	}
	solar := model.Series{Stat: model.Mean, Curve: model.Solar}
	step := func(hour int, v float32) *stepField { return &stepField{hour: hour, vals: []float32{v}} }
	run := func(a, b, c, d *stepField) map[int]float32 {
		out := map[int]float32{}
		if err := fill(solar, solar.Stat, b.hour, a, b, c, d, top, func(hour int, vals []float32) error {
			out[hour] = vals[0]
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}

	got := run(step(6, 0), step(9, 200), step(12, 400), step(15, 350))
	var sum float32
	for h := 10; h <= 12; h++ {
		sum += got[h]
	}
	if d := sum/3 - 400; d > 0.01 || d < -0.01 {
		t.Errorf("mean of the step %v, want 400: %v", sum/3, got)
	}
	if !(got[10] < got[11] && got[11] < got[12]) {
		t.Errorf("morning hours should rise with the sun: %v", got)
	}

	for h, v := range run(step(18, 0), step(21, 0), step(24, 0), step(27, 0)) {
		if v != 0 {
			t.Errorf("hour %d of the night: %v", h, v)
		}
	}

	got = run(step(12, 500), step(15, 300), step(18, 40), step(21, 0))
	if got[16] == 0 || got[18] > got[16] {
		t.Errorf("evening should fade: %v", got)
	}
}

func TestKeep(t *testing.T) {
	vals := []float32{1, 2, 3}
	keep(vals, nil)
	keep(vals, []bool{true, false, true})
	if vals[0] != 1 || vals[1] == vals[1] || vals[2] != 3 {
		t.Errorf("kept %v, want the middle cell empty", vals)
	}
}

func TestRamp(t *testing.T) {
	for _, c := range []struct {
		h      int
		lo, hi float32
	}{{0, 1, 1}, {36, 1, 1}, {37, 0.97, 0.99}, {42, 0.55, 0.65}, {48, 0.01, 0.03}} {
		if got := ramp(c.h, 48); got < c.lo || got > c.hi {
			t.Errorf("hour %d of 48: %v, want %v to %v", c.h, got, c.lo, c.hi)
		}
	}
}
