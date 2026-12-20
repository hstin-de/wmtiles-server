package archive

import (
	"math"
	"testing"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/model"
	"github.com/hstin-de/wmtiles-server/internal/store"
)

func TestCovered(t *testing.T) {
	st, err := store.Open(t.TempDir(), store.Keep{Runs: 2, Archives: 1})
	if err != nil {
		t.Fatal(err)
	}
	vars := map[model.Series]model.Input{{Name: "temperature_2m"}: {Fields: []string{"t"}}}
	before := &model.Model{Source: source("before"), Delay: time.Hour, Runs: []model.Run{model.At(0, 6, 12, 18).Hourly(30)}, Vars: vars}
	gappy := &model.Model{Source: source("gappy"), Delay: time.Hour, Runs: []model.Run{model.At(0, 6, 12, 18).Hourly(30)}, Vars: vars}
	after := &model.Model{Source: source("after"), Delay: time.Hour, Runs: []model.Run{model.At(0, 6, 12, 18).Hourly(48)}, Vars: vars}
	wide := &model.Model{Source: source("wide"), Delay: time.Hour, Runs: []model.Run{model.At(0, 6, 12, 18).Hourly(48)}, Vars: vars}
	covered := func(a *Archive, m *model.Model, now time.Time) map[string]int {
		t.Helper()
		c, err := a.Covered(st, m, day, now)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	a := &Archive{Name: "a", Models: []*model.Model{before, after}}
	if c := covered(a, after, day.Add(time.Hour)); c != nil {
		t.Errorf("without a run of its own: %v", c)
	}
	addRun(t, st, "after", day, 48)
	if c := covered(a, after, day.Add(time.Hour)); len(c) != 0 {
		t.Errorf("nothing before it: %v", c)
	}
	addRun(t, st, "before", day, 30)
	if c := covered(a, after, day.Add(time.Hour)); c["temperature_2m"] != 18 {
		t.Errorf("covered %v, want 18", c)
	}

	uneven := &model.Model{Source: source("before"), Delay: time.Hour, Vars: vars,
		Runs: []model.Run{model.At(0, 12).Hourly(30), model.At(6, 18).Hourly(20)}}
	a = &Archive{Name: "a", Models: []*model.Model{uneven, after}}
	if c := covered(a, after, day.Add(time.Hour)); c["temperature_2m"] != 14 {
		t.Errorf("a shorter run due: %v, want 14", c)
	}

	addRunOn(t, st, "gappy", day, 30, 8, 4, 1, func(h, x, y int) float32 {
		if h == 10 && x == 0 {
			return float32(math.NaN())
		}
		return 1
	})
	a = &Archive{Name: "a", Models: []*model.Model{gappy, after}}
	if c := covered(a, after, day.Add(time.Hour)); c["temperature_2m"] != 9 {
		t.Errorf("with a gap at 10: %v, want 9", c)
	}

	addRunOn(t, st, "wide", day, 48, 16, 4, 1, func(h, x, y int) float32 { return 1 })
	a = &Archive{Name: "a", Models: []*model.Model{before, wide}}
	if c := covered(a, wide, day.Add(time.Hour)); len(c) != 0 {
		t.Errorf("a wider grid: %v", c)
	}
}
