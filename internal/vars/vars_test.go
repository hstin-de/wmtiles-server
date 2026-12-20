package vars

import (
	"math"
	"slices"
	"testing"

	"github.com/hstin-de/wmtiles-server/internal/model"
)

func TestInputs(t *testing.T) {
	cases := []struct {
		name   string
		in     model.Input
		fields []string
		args   []float32
		want   float32
	}{
		{"kelvin", Kelvin("t"), []string{"t"}, []float32{293.15}, 20},
		{"scale", Scaled("p", 0.01), []string{"p"}, []float32{101325}, 1013.25},
		{"sum", Sum("a", "b"), []string{"a", "b"}, []float32{120, 30}, 150},
		{"percent overshoot", Percent("c"), []string{"c"}, []float32{100.4}, 100},
		{"fraction", Fraction("c"), []string{"c"}, []float32{0.25}, 25},
		{"humidity at the dew point", Humidity("t", "d"), []string{"t", "d"}, []float32{283.15, 283.15}, 100},
		{"humidity, 20 °C over a dew point of 10 °C", Humidity("t", "d"), []string{"t", "d"}, []float32{293.15, 283.15}, 52.5},
		{"snow depth", WaterEquivalent("sd", "rsn"), []string{"sd", "rsn"}, []float32{0.02, 100}, 0.2},
		{"snow without density", WaterEquivalent("sd", "rsn"), []string{"sd", "rsn"}, []float32{0.02, 0}, 0},
	}
	for _, c := range cases {
		if !slices.Equal(c.in.Fields, c.fields) {
			t.Errorf("%s: fields %v, want %v", c.name, c.in.Fields, c.fields)
			continue
		}
		in := make([][]float32, len(c.args))
		for i, a := range c.args {
			in[i] = []float32{a}
		}
		out := make([]float32, 1)
		c.in.Convert(in, out)
		if math.Abs(float64(out[0]-c.want)) > 0.05 {
			t.Errorf("%s: got %v, want %v", c.name, out[0], c.want)
		}
	}
	if in := Field("x"); in.Convert != nil || in.FromSum || !slices.Equal(in.Fields, []string{"x"}) {
		t.Errorf("Field: %+v", in)
	}
	if in := Accumulated("x"); in.Convert != nil || !in.FromSum {
		t.Errorf("Accumulated: %+v", in)
	}
}

func TestMoreInputs(t *testing.T) {
	one := func(in model.Input, args ...float32) float32 {
		fields := make([][]float32, len(args))
		for i, a := range args {
			fields[i] = []float32{a}
		}
		out := make([]float32, 1)
		in.Convert(fields, out)
		return out[0]
	}
	near := func(name string, got, want, tol float32) {
		t.Helper()
		if d := got - want; d > tol || d < -tol || got != got {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}
	near("radiation below zero", one(NonNegative("x"), -0.4), 0, 0)
	near("sum of three", one(Sum("a", "b", "c"), 1, 2, 3.5), 6.5, 1e-5)
	near("gust of two components", one(Magnitude("u", "v"), 3, -4), 5, 1e-5)
	near("west wind, to the east", one(East("s", "d"), 10, 270), 10, 1e-4)
	near("west wind, to the north", one(North("s", "d"), 10, 270), 0, 1e-4)
	near("north wind, to the north", one(North("s", "d"), 10, 0), -10, 1e-4)
	near("south east wind, to the east", one(East("s", "d"), 10, 135), -7.071, 1e-3)
	near("no inhibition", one(Inhibition("x"), -999.9), 0, 0)
	near("inhibition", one(Inhibition("x"), -35), -35, 0)
	near("evaporation", one(Evaporation("x"), -100), 0.144, 0.001)
	near("condensation is none", one(Evaporation("x"), 50), 0, 0)
	if in := Evaporation("x"); !in.FromMean {
		t.Errorf("Evaporation: %+v", in)
	}

	temperature, humidity := model.Series{Name: "t"}, model.Series{Name: "rh"}
	derive := func(in model.Input, args ...float32) float32 {
		if len(in.From) != len(args) {
			t.Fatalf("made from %d series, want %d", len(in.From), len(args))
		}
		fields := make([][]float32, len(args))
		for i, a := range args {
			fields[i] = []float32{a}
		}
		out := make([]float32, 1)
		in.Derive(model.Place{Nx: 1, Ny: 1}, fields, out)
		return out[0]
	}
	near("dew point at saturation", derive(DewPoint(temperature, humidity), 12, 100), 12, 0.01)
	near("dew point of 20 °C at 52.5 %", derive(DewPoint(temperature, humidity), 20, 52.5), 10, 0.05)
	near("vapour pressure deficit at saturation", derive(VapourPressureDeficit(temperature, humidity), 20, 100), 0, 0.001)
	near("vapour pressure deficit", derive(VapourPressureDeficit(temperature, humidity), 20, 50), 1.17, 0.02)
	near("apparent temperature", derive(Apparent(temperature, humidity, temperature, temperature, temperature), 20, 50, 0, 0, 0), 19.81, 0.05)
	near("apparent temperature in wind", derive(Apparent(temperature, humidity, temperature, temperature, temperature), 20, 50, 6, 8, 0), 14.56, 0.05)
	near("snowfall", derive(Snowfall(temperature), 10), 7, 1e-5)
	nan := float32(math.NaN())
	if got := derive(DewPoint(temperature, humidity), nan, 50); got == got {
		t.Errorf("dew point without a temperature: %v", got)
	}
}

func TestProbability(t *testing.T) {
	in := Probability("tp", 1, 4, 1000)
	if len(in.Fields) != 4 || in.Fields[0] != "tp#1" || in.Fields[3] != "tp#4" || !in.FromSum {
		t.Fatalf("fields %v, from sum %v", in.Fields, in.FromSum)
	}
	least := float32(0.1 / 3600 / 1000)
	nan := float32(math.NaN())
	members := [][]float32{{least, 0, nan}, {least / 2, 0, nan}, {2 * least, 0, nan}, {0, least, nan}}
	out := make([]float32, 3)
	in.Convert(members, out)
	if out[0] != 50 || out[1] != 25 || !math.IsNaN(float64(out[2])) {
		t.Fatalf("got %v, want [50 25 NaN]", out)
	}
}
