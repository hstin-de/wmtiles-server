package vars

import (
	"testing"

	"github.com/hstin-de/wmtiles-server/internal/model"
)

func TestConditions(t *testing.T) {
	for _, c := range []struct {
		name string
		c    conditions
		want int
	}{
		{"clear", conditions{clouds: 10}, 0},
		{"mainly clear", conditions{clouds: 30}, 1},
		{"partly cloudy", conditions{clouds: 60}, 2},
		{"overcast", conditions{clouds: 95}, 3},
		{"drizzle", conditions{clouds: 100, precipitation: 0.2}, 51},
		{"dense drizzle", conditions{clouds: 100, precipitation: 1.1}, 55},
		{"rain", conditions{clouds: 100, precipitation: 2}, 61},
		{"heavy rain", conditions{clouds: 100, precipitation: 9}, 65},
		{"light snow", conditions{clouds: 100, precipitation: 0.2, snow: 0.14}, 71},
		{"heavy snow", conditions{clouds: 100, precipitation: 2, snow: 1.4}, 75},
		{"rain shower", conditions{clouds: 70, precipitation: 3, showers: 3, hasShowers: true}, 81},
		{"snow shower", conditions{clouds: 70, precipitation: 0.5, snow: 0.35, showers: 0.5, hasShowers: true}, 85},
		{"a little shower is drizzle", conditions{clouds: 70, precipitation: 0.3, showers: 0.3, hasShowers: true}, 51},
		{"thunderstorm", conditions{clouds: 90, precipitation: 6, showers: 6, hasShowers: true, cape: 2000, hasCape: true,
			inhibition: 5, hasInhibition: true, gusts: 18, hasGusts: true, latitude: 50}, 96},
		{"unstable but capped", conditions{clouds: 90, precipitation: 6, showers: 6, hasShowers: true, cape: 2000, hasCape: true,
			inhibition: 300, hasInhibition: true, latitude: 50}, 81},
		{"unstable under a clear sky", conditions{clouds: 10, cape: 2500, hasCape: true, latitude: 50}, 0},
	} {
		if got := c.c.code(); got != c.want {
			t.Errorf("%s: code %d, want %d (thunderstorm %.0f %%)", c.name, got, c.want, c.c.thunderstorm())
		}
	}
	mid := conditions{clouds: 90, precipitation: 3, showers: 3, hasShowers: true, cape: 1500, hasCape: true, latitude: 50}
	equator := mid
	equator.latitude = 0
	if a, b := mid.thunderstorm(), equator.thunderstorm(); !(a > b && b > 0) {
		t.Errorf("thunderstorm %.0f %% at 50 N and %.0f %% at the equator", a, b)
	}
}

func TestWeatherCode(t *testing.T) {
	s := func(name string) model.Series { return model.Series{Name: name} }
	in := WeatherCode(Weather{Clouds: s("c"), Precipitation: s("p"), Temperature: s("t"), Cape: s("cape")})
	if len(in.From) != 2 || len(in.Optional) != 2 {
		t.Fatalf("made from %d and optionally %d series", len(in.From), len(in.Optional))
	}
	nan := float32(0)
	nan /= nan
	out := make([]float32, 4)
	in.Derive(model.Place{Nx: 4, Ny: 1, Lat0: 50}, [][]float32{
		{100, 100, nan, 100}, {2, 2, 2, 2}, {5, -3, 5, nan}, nil,
	}, out)
	if out[0] != 61 || out[1] != 75 || out[2] == out[2] || out[3] != 61 {
		t.Errorf("codes %v, want rain, heavy snow, none and rain", out)
	}
	trace := WeatherCode(Weather{Clouds: s("c"), Precipitation: model.Series{Name: "p", Precision: 0.1}})
	trace.Derive(model.Place{Nx: 2, Ny: 1, Lat0: 50}, [][]float32{{100, 100}, {0.04, 0.06}}, out[:2])
	if out[0] != 3 || out[1] != 51 {
		t.Errorf("codes %v for 0.04 and 0.06 mm, want overcast and drizzle", out[:2])
	}
}
