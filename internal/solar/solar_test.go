package solar

import (
	"math"
	"testing"
	"time"
)

func TestPosition(t *testing.T) {
	for _, c := range []struct {
		at                 time.Time
		declination, eqMin float64
	}{
		{time.Date(2026, 6, 21, 12, 0, 0, 0, time.UTC), 23.44, -1.8},
		{time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC), -23.44, 2.0},
		{time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC), -0.1, -7.5},
		{time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC), -15.0, 16.4},
	} {
		dec, eq, dist := position(c.at)
		if math.Abs(dec-c.declination) > 0.4 || math.Abs(eq*60-c.eqMin) > 0.6 || dist < 0.98 || dist > 1.02 {
			t.Errorf("%s: declination %.2f, equation of time %.1f min, distance %.3f; want %.2f and %.1f", c.at.Format("2006-01-02"), dec, eq*60, dist, c.declination, c.eqMin)
		}
	}
}

func TestHour(t *testing.T) {
	const lat, lon = 50.73, 7.10
	day := time.Date(2026, 6, 21, 0, 0, 0, 0, time.UTC)
	at := func(h int) Row { return HourBefore(day.Add(time.Duration(h) * time.Hour)).Row(lat) }
	for h, want := range map[int]bool{2: false, 3: false, 4: true, 12: true, 19: true, 20: false, 23: false} {
		if got := at(h).IsDay(lon); got != want {
			t.Errorf("hour %d: day %v, want %v", h, got, want)
		}
	}
	if got := at(12).Terrestrial(lon); got < 1150 || got > 1180 {
		t.Errorf("terrestrial radiation in the hour to noon: %v", got)
	}
	if got := at(1).Terrestrial(lon); got != 0 {
		t.Errorf("terrestrial radiation at night: %v", got)
	}
	sum := 0.0
	for h := 1; h <= 24; h++ {
		sum += float64(at(h).Terrestrial(lon)) * 3600
	}
	if sum < 41.2e6 || sum > 42.6e6 {
		t.Errorf("terrestrial radiation of the day: %.1f MJ/m²", sum/1e6)
	}
	if got := at(12).DirectNormal(lon, 500); got < 555 || got > 575 {
		t.Errorf("direct normal irradiance: %v", got)
	}
	if got := at(1).DirectNormal(lon, 0); got != 0 {
		t.Errorf("direct normal irradiance at night: %v", got)
	}
	for _, c := range []struct {
		h      int
		direct float32
		lo, hi float32
	}{
		{12, 500, 3600, 3600},
		{12, 100, 1300, 1700},
		{12, 20, 0, 0},
		{4, 30, 1000, 2500},
		{1, 0, 0, 0},
	} {
		if got := at(c.h).Sunshine(lon, c.direct); got < c.lo || got > c.hi {
			t.Errorf("sunshine at hour %d with %v W/m²: %v s, want %v to %v", c.h, c.direct, got, c.lo, c.hi)
		}
	}
	nan := float32(math.NaN())
	if got := at(12).Sunshine(lon, nan); got == got {
		t.Errorf("sunshine without a value: %v", got)
	}
	winter := HourBefore(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC))
	if r := winter.Row(80); r.IsDay(0) || r.Terrestrial(0) != 0 {
		t.Error("the sun is up at 80 N in December")
	}
	if r := winter.Row(-80); !r.IsDay(0) || r.Terrestrial(0) <= 0 || !HourBefore(time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)).Row(-80).IsDay(0) {
		t.Error("the sun is down at 80 S in December")
	}
}
