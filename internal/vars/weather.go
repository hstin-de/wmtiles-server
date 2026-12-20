package vars

import (
	"math"

	"github.com/hstin-de/wmtiles-server/internal/model"
)

type Weather struct {
	Clouds, Precipitation      model.Series
	Snow, Temperature, Showers model.Series
	Gusts, Cape, Inhibition    model.Series
}

func WeatherCode(w Weather) model.Input {
	optional, at := []model.Series{}, map[*model.Series]int{}
	for _, s := range []*model.Series{&w.Snow, &w.Temperature, &w.Showers, &w.Gusts, &w.Cape, &w.Inhibition} {
		at[s] = -1
		if s.Name != "" {
			at[s] = 2 + len(optional)
			optional = append(optional, *s)
		}
	}
	return model.Input{From: []model.Series{w.Clouds, w.Precipitation}, Optional: optional,
		Derive: func(place model.Place, in [][]float32, out []float32) {
			stored := func(s *model.Series, v float32) float64 {
				if s.Precision > 0 {
					return math.Round(float64(v)/s.Precision) * s.Precision
				}
				return float64(v)
			}
			get := func(s *model.Series, i int) (float64, bool) {
				if k := at[s]; k >= 0 && in[k] != nil && in[k][i] == in[k][i] {
					return stored(s, in[k][i]), true
				}
				return 0, false
			}
			for i := range out {
				clouds, precipitation := stored(&w.Clouds, in[0][i]), stored(&w.Precipitation, in[1][i])
				if clouds != clouds || precipitation != precipitation {
					out[i] = float32(math.NaN())
					continue
				}
				snow := 0.0
				if water, ok := get(&w.Snow, i); ok {
					snow = 0.7 * water
				} else if t, ok := get(&w.Temperature, i); ok && t < 0 {
					snow = 0.7 * precipitation
				}
				c := conditions{clouds: clouds, precipitation: precipitation, snow: snow,
					latitude: place.Lat0 + float64(i/place.Nx)*place.DY}
				c.showers, c.hasShowers = get(&w.Showers, i)
				c.gusts, c.hasGusts = get(&w.Gusts, i)
				c.cape, c.hasCape = get(&w.Cape, i)
				c.inhibition, c.hasInhibition = get(&w.Inhibition, i)
				out[i] = float32(c.code())
			}
		}}
}

type conditions struct {
	clouds, precipitation, snow float64
	latitude                    float64
	showers, gusts              float64
	cape, inhibition            float64
	hasShowers, hasGusts        bool
	hasCape, hasInhibition      bool
}

func (c conditions) code() int {
	if c.hasCape {
		switch p := c.thunderstorm(); {
		case p > 85:
			return 96
		case p > 60:
			return 95
		}
	}
	if c.showers > 0 || c.cape >= 800 {
		switch {
		case c.snow >= 0.8:
			return 86
		case c.snow >= 0.01:
			return 85
		}
		switch {
		case c.precipitation >= 7.6:
			return 82
		case c.precipitation >= 2.5:
			return 81
		case c.precipitation >= 1.3:
			return 80
		}
	}
	switch {
	case c.snow >= 0.8:
		return 75
	case c.snow >= 0.2:
		return 73
	case c.snow >= 0.01:
		return 71
	}
	switch {
	case c.precipitation >= 7.6:
		return 65
	case c.precipitation >= 2.5:
		return 63
	case c.precipitation >= 1.3:
		return 61
	case c.precipitation >= 1.0:
		return 55
	case c.precipitation >= 0.5:
		return 53
	case c.precipitation >= 0.01:
		return 51
	}
	switch {
	case c.clouds >= 80:
		return 3
	case c.clouds >= 50:
		return 2
	case c.clouds >= 20:
		return 1
	}
	return 0
}

func unit(x float64) float64 { return min(max(x, 0), 1) }

func (c conditions) thunderstorm() float64 {
	if c.cape <= 10 || c.clouds < 30 || (c.hasInhibition && c.inhibition > 250) {
		return 0
	}
	tropics := 1 - min(math.Abs(c.latitude), 30)/30
	score, weight := 0.0, 0.0
	add := func(s, w float64) { score, weight = score+s*w, weight+w }

	add(unit((c.cape-300)/(2500+1500*tropics-300)), 0.25)
	if c.hasInhibition {
		s := 1.0
		if c.inhibition > 15 {
			s = unit(1 - (c.inhibition-15)/135)
		}
		add(s, 0.15)
	}
	enough := 2 + 3*tropics
	if c.hasShowers && c.showers > 0 {
		add(unit(c.showers/enough), 0.25)
	} else {
		add(unit(c.precipitation/(enough*1.6)), 0.25*0.6)
	}
	if c.hasGusts {
		add(unit((c.gusts-5)/13), 0.075)
	}
	p := score / weight * 100

	if c.hasShowers && c.hasInhibition && c.showers > 0.1 && c.cape > 300 && c.inhibition < 50 {
		p = min(p*1.3, 100)
	}
	if trigger := c.precipitation; (c.hasShowers && c.showers <= 0) || (!c.hasShowers && trigger <= 0) {
		p *= 0.7
	}
	if c.hasInhibition && c.inhibition > 100 {
		p *= 0.3
	}
	if c.clouds < 60 {
		p *= 0.6 + 0.4*(c.clouds-30)/30
	}
	p *= 1 - 0.2*tropics
	return min(max(p, 0), 100)
}
