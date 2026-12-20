package main

import (
	"slices"
	"testing"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/model"
)

func TestConfig(t *testing.T) {
	day := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	ids := map[string]bool{}
	byName := map[string]model.Series{}
	for _, m := range models {
		if ids[m.ID()] {
			t.Errorf("model %s twice", m.ID())
		}
		ids[m.ID()] = true
		for _, v := range m.Variables() {
			if v.Name == "" {
				t.Errorf("%s: a series without a name", m.ID())
			}
			if s, ok := byName[v.Name]; ok && s != v.Series {
				t.Errorf("%s %s: two different series under one name", m.ID(), v.Name)
			}
			byName[v.Name] = v.Series
			if v.FromSum && v.Stat != model.Mean {
				t.Errorf("%s %s: FromSum makes a mean rate, the series is none", m.ID(), v.Name)
			}
			if len(v.Fields) > 1 && v.Convert == nil {
				t.Errorf("%s %s: %d fields need a Convert that combines them", m.ID(), v.Name, len(v.Fields))
			}
			if v.FromMean && v.Stat != model.Sum {
				t.Errorf("%s %s: FromMean makes the sum of each hour, the series is none", m.ID(), v.Name)
			}
		}
		if err := m.Validate(); err != nil {
			t.Fatal(err)
		}
		runs := 0
		for run := day; run.Before(day.Add(24 * time.Hour)); run = m.Next(run) {
			runs++
			s := m.Steps(run)
			if len(s) == 0 || s[0] != 0 || !slices.IsSorted(s) {
				t.Fatalf("%s %s: steps %v", m.ID(), run, s)
			}
			if got := m.LatestRun(run.Add(m.Delay)); !got.Equal(run) {
				t.Errorf("%s: at %s the latest run is %s", m.ID(), run.Add(m.Delay), got)
			}
			before := m.LatestRun(run.Add(m.Delay - time.Second))
			if !before.Before(run) || !m.Next(before).Equal(run) {
				t.Errorf("%s: a second before %s is due the latest run is %s", m.ID(), run, before)
			}
		}
		starts := 0
		for _, r := range m.Runs {
			starts += len(r.At)
		}
		if runs != starts {
			t.Errorf("%s: %d runs in a day, its Runs list %d", m.ID(), runs, starts)
		}
	}
	steps := func(id string, run time.Time) int {
		for _, m := range models {
			if m.ID() == id {
				return len(m.Steps(run))
			}
		}
		t.Fatalf("no model %s", id)
		return 0
	}
	if n := steps("ifs025", day); n != 85 {
		t.Errorf("IFS 00Z has %d steps, want 85", n)
	}
	if n := steps("icon", day.Add(6*time.Hour)); n != 93 {
		t.Errorf("ICON 06Z has %d steps, want 93", n)
	}
	if n := steps("icon-eu", day.Add(3*time.Hour)); n != 52 {
		t.Errorf("ICON-EU 03Z has %d steps, want 52", n)
	}
	if n := steps("gfs025", day); n != 209 {
		t.Errorf("GFS has %d steps, want 209", n)
	}
}
