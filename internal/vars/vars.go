package vars

import (
	"math"
	"strconv"

	"github.com/hstin-de/wmtiles-server/internal/model"
	"github.com/hstin-de/wmtiles-server/internal/solar"
)

func input(convert func(in [][]float32, out []float32), fields ...string) model.Input {
	return model.Input{Fields: fields, Convert: convert}
}

func Field(field string) model.Input { return input(nil, field) }

func Accumulated(field string) model.Input {
	return model.Input{Fields: []string{field}, FromSum: true}
}

func Kelvin(field string) model.Input {
	return input(func(in [][]float32, out []float32) {
		for i, x := range in[0] {
			out[i] = x - 273.15
		}
	}, field)
}

func Scaled(field string, f float32) model.Input {
	return input(func(in [][]float32, out []float32) {
		for i, x := range in[0] {
			out[i] = x * f
		}
	}, field)
}

func Sum(fields ...string) model.Input {
	return input(func(in [][]float32, out []float32) {
		for i := range out {
			out[i] = 0
			for _, f := range in {
				out[i] += f[i]
			}
		}
	}, fields...)
}

func Magnitude(u, v string) model.Input {
	return input(func(in [][]float32, out []float32) {
		for i := range out {
			out[i] = float32(math.Hypot(float64(in[0][i]), float64(in[1][i])))
		}
	}, u, v)
}

func Percent(field string) model.Input {
	return input(func(in [][]float32, out []float32) {
		for i, x := range in[0] {
			out[i] = min(max(x, 0), 100)
		}
	}, field)
}

func Fraction(field string) model.Input {
	return input(func(in [][]float32, out []float32) {
		for i, x := range in[0] {
			out[i] = min(max(x*100, 0), 100)
		}
	}, field)
}

func Humidity(temperature, dewPoint string) model.Input {
	const b, c = 17.625, 243.04
	return input(func(in [][]float32, out []float32) {
		for i := range out {
			t, d := float64(in[0][i])-273.15, float64(in[1][i])-273.15
			rh := 100 * math.Exp(b*d/(c+d)-b*t/(c+t))
			out[i] = float32(math.Min(rh, 100))
		}
	}, temperature, dewPoint)
}

func WaterEquivalent(waterEquivalent, density string) model.Input {
	return input(func(in [][]float32, out []float32) {
		for i := range out {
			if in[1][i] > 0 {
				out[i] = in[0][i] * 1000 / in[1][i]
			} else {
				out[i] = 0
			}
		}
	}, waterEquivalent, density)
}

func NonNegative(field string) model.Input {
	return input(func(in [][]float32, out []float32) {
		for i, x := range in[0] {
			out[i] = max(x, 0)
		}
	}, field)
}

func Inhibition(field string) model.Input {
	return input(func(in [][]float32, out []float32) {
		for i, x := range in[0] {
			out[i] = x
			if x <= -999 {
				out[i] = 0
			}
		}
	}, field)
}

func Evaporation(latentHeatFlux string) model.Input {
	return model.Input{Fields: []string{latentHeatFlux}, FromMean: true, Convert: func(in [][]float32, out []float32) {
		for i, x := range in[0] {
			out[i] = max(0, x*-3600/2.5e6)
		}
	}}
}

func East(speed, direction string) model.Input {
	return input(func(in [][]float32, out []float32) {
		for i := range out {
			out[i] = -in[0][i] * float32(math.Sin(float64(in[1][i])*math.Pi/180))
		}
	}, speed, direction)
}

func North(speed, direction string) model.Input {
	return input(func(in [][]float32, out []float32) {
		for i := range out {
			out[i] = -in[0][i] * float32(math.Cos(float64(in[1][i])*math.Pi/180))
		}
	}, speed, direction)
}

func derived(derive func(at model.Place, in [][]float32, out []float32), from ...model.Series) model.Input {
	return model.Input{From: from, Derive: derive}
}

func cells(at model.Place, f func(i int, row solar.Row, lon float64)) {
	hour := solar.HourBefore(at.Time)
	for y := range at.Ny {
		row := hour.Row(at.Lat0 + float64(y)*at.DY)
		for x := range at.Nx {
			f(y*at.Nx+x, row, at.Lon0+float64(x)*at.DX)
		}
	}
}

func dewPoint(t, rh float64) float64 {
	const b, c = 17.625, 243.04
	if rh == 0 {
		rh = 1
	}
	g := math.Log(rh/100) + b*t/(c+t)
	return c * g / (b - g)
}

func DewPoint(temperature, humidity model.Series) model.Input {
	return derived(func(_ model.Place, in [][]float32, out []float32) {
		for i := range out {
			out[i] = float32(dewPoint(float64(in[0][i]), float64(in[1][i])))
		}
	}, temperature, humidity)
}

func VapourPressureDeficit(temperature, humidity model.Series) model.Input {
	pressure := func(t float64) float64 { return 0.6108 * math.Exp(17.27*t/(t+237.3)) }
	return derived(func(_ model.Place, in [][]float32, out []float32) {
		for i := range out {
			t := float64(in[0][i])
			out[i] = float32(max(pressure(t)-pressure(dewPoint(t, float64(in[1][i]))), 0))
		}
	}, temperature, humidity)
}

func Apparent(temperature, humidity, windU, windV, radiation model.Series) model.Input {
	return derived(func(_ model.Place, in [][]float32, out []float32) {
		for i := range out {
			t, rh := float64(in[0][i]), float64(in[1][i])
			wind := 0.75 * math.Hypot(float64(in[2][i]), float64(in[3][i]))
			vapour := rh / 100 * 6.105 * math.Exp(17.27*t/(237.7+t))
			absorbed := max(0, 0.1*(float64(in[4][i])-550))
			out[i] = float32(t + 0.348*vapour - 0.70*wind + 0.70*absorbed/(wind+10) - 4.25)
		}
	}, temperature, humidity, windU, windV, radiation)
}

func Snowfall(waterEquivalent model.Series) model.Input {
	return derived(func(_ model.Place, in [][]float32, out []float32) {
		for i, x := range in[0] {
			out[i] = x * 0.7
		}
	}, waterEquivalent)
}

func IsDay() model.Input {
	return derived(func(at model.Place, _ [][]float32, out []float32) {
		cells(at, func(i int, row solar.Row, lon float64) {
			if row.IsDay(lon) {
				out[i] = 1
			}
		})
	})
}

func Terrestrial() model.Input {
	return derived(func(at model.Place, _ [][]float32, out []float32) {
		cells(at, func(i int, row solar.Row, lon float64) { out[i] = row.Terrestrial(lon) })
	})
}

func DirectNormal(direct model.Series) model.Input {
	return derived(func(at model.Place, in [][]float32, out []float32) {
		cells(at, func(i int, row solar.Row, lon float64) { out[i] = row.DirectNormal(lon, in[0][i]) })
	}, direct)
}

func Sunshine(direct model.Series) model.Input {
	return derived(func(at model.Place, in [][]float32, out []float32) {
		cells(at, func(i int, row solar.Row, lon float64) { out[i] = row.Sunshine(lon, in[0][i]) })
	}, direct)
}

func Probability(name string, first, last int, scale float32) model.Input {
	var fields []string
	for n := first; n <= last; n++ {
		fields = append(fields, name+"#"+strconv.Itoa(n))
	}
	least := 0.1 / 3600 / scale
	return model.Input{Fields: fields, FromSum: true, Convert: func(in [][]float32, out []float32) {
		for i := range out {
			wet, all := 0, 0
			for _, m := range in {
				if m[i] != m[i] {
					continue
				}
				all++
				if m[i] >= least {
					wet++
				}
			}
			out[i] = float32(math.NaN())
			if all > 0 {
				out[i] = float32(100 * float64(wet) / float64(all))
			}
		}
	}}
}
