package model

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/area"
	"github.com/hstin-de/wmtiles-server/internal/fetch"
	"github.com/hstin-de/wmtiles/format"
)

const Horizon = 16 * 24 * time.Hour

const RampHours = 12

type Stat int

const (
	Instant Stat = iota
	Sum
	Mean
	Max
)

func (s Stat) Format() format.Statistic {
	switch s {
	case Sum:
		return format.StatAccumulation
	case Mean:
		return format.StatAverage
	case Max:
		return format.StatMaximum
	}
	return format.StatInstant
}

type Series struct {
	Name      string
	Unit      string
	Precision float64
	Stat      Stat
	Code      bool
	Map       bool
	Curve     Curve
	Range     [2]float64
	Static    bool
}

type Curve int

const (
	Straight Curve = iota
	Smooth
	Solar
)

type Input struct {
	Fields   []string
	FromSum  bool
	FromMean bool
	Convert  func(in [][]float32, out []float32)

	From     []Series
	Optional []Series
	Derive   func(at Place, in [][]float32, out []float32)
}

type Place struct {
	Time       time.Time
	Nx, Ny     int
	Lat0, Lon0 float64
	DX, DY     float64
}

type Field struct {
	Name string
	Stat Stat
	Rate bool
}

type Variable struct {
	Series
	Input
}

func (v *Variable) ProviderFields() []Field {
	stat := v.Stat
	switch {
	case v.FromSum:
		stat = Sum
	case v.FromMean:
		stat = Mean
	}
	out := make([]Field, len(v.Fields))
	for i, name := range v.Fields {
		out[i] = Field{Name: name, Stat: stat, Rate: v.FromSum}
	}
	return out
}

type Model struct {
	Name   string
	Source Source
	Delay  time.Duration
	Runs   []Run
	Vars   map[Series]Input
	Area   *area.Area
}

func (m *Model) ID() string { return m.Source.ID() }

type Run struct {
	At    []int
	Hours []int
}

func At(hours ...int) Run { return Run{At: hours} }

func (r Run) Hourly(to int) Run { return r.Every(1, to) }

func (r Run) Every(step, to int) Run {
	r.Hours = nil
	return r.Then(step, to)
}

func (r Run) Then(step, to int) Run {
	if len(r.Hours) == 0 {
		r.Hours = []int{0}
	}
	for h := r.Hours[len(r.Hours)-1] + step; h <= to; h += step {
		r.Hours = append(r.Hours, h)
	}
	return r
}

func (m *Model) Validate() error {
	seen := map[int]bool{}
	for _, r := range m.Runs {
		if len(r.At) == 0 || len(r.Hours) == 0 {
			return fmt.Errorf("%s: a run needs start hours and forecast hours", m.ID())
		}
		for _, h := range r.At {
			if h < 0 || h > 23 {
				return fmt.Errorf("%s: %d is no hour of the day", m.ID(), h)
			}
			if seen[h] {
				return fmt.Errorf("%s: the run at %02d UTC is there twice", m.ID(), h)
			}
			seen[h] = true
		}
	}
	if len(seen) == 0 {
		return fmt.Errorf("%s: no runs", m.ID())
	}
	for s, in := range m.Vars {
		switch {
		case in.Derive == nil && len(in.Fields) == 0:
			return fmt.Errorf("%s %s: made from nothing", m.ID(), s.Name)
		case in.Derive != nil && len(in.Fields) > 0:
			return fmt.Errorf("%s %s: made from fields and from series at once", m.ID(), s.Name)
		}
		for _, from := range slices.Concat(in.From, in.Optional) {
			if of, ok := m.Vars[from]; !ok || of.Derive != nil {
				return fmt.Errorf("%s %s: made from %s, which the model does not make from provider fields", m.ID(), s.Name, from.Name)
			}
		}
	}
	return nil
}

func (m *Model) Steps(run time.Time) []int {
	run = run.UTC()
	if !run.Truncate(time.Hour).Equal(run) {
		return nil
	}
	for _, r := range m.Runs {
		if slices.Contains(r.At, run.Hour()) {
			return slices.DeleteFunc(slices.Clone(r.Hours), func(h int) bool { return time.Duration(h)*time.Hour > Horizon })
		}
	}
	return nil
}

func (m *Model) LatestRun(now time.Time) time.Time {
	t := now.Add(-m.Delay).UTC().Truncate(time.Hour)
	for range 24 {
		if m.Steps(t) != nil {
			break
		}
		t = t.Add(-time.Hour)
	}
	return t
}

func (m *Model) Next(run time.Time) time.Time {
	t := run.UTC().Truncate(time.Hour)
	for range 24 {
		t = t.Add(time.Hour)
		if m.Steps(t) != nil {
			break
		}
	}
	return t
}

func (m *Model) Variables() []Variable {
	out := make([]Variable, 0, len(m.Vars))
	for s, in := range m.Vars {
		out = append(out, Variable{s, in})
	}
	slices.SortFunc(out, func(a, b Variable) int { return strings.Compare(a.Name, b.Name) })
	return out
}

type Source interface {
	ID() string
	Provider() string
	Fetch(ctx context.Context, c *fetch.Client, run time.Time, step int, want []Field) (map[string][]byte, error)
}

type NativeSource interface {
	Cells(ctx context.Context, c *fetch.Client, run time.Time) (lat, lon []float32, err error)
}
