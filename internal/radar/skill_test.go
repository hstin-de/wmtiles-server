package radar_test

import (
	"context"
	"fmt"
	"math"
	"os"
	"testing"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/radar"
	"github.com/hstin-de/wmtiles-server/internal/radar/nowcast"
	"github.com/hstin-de/wmtiles-server/internal/radar/source"
)

type skill struct {
	hit, either, forecast, observed [3]float64
	n, a, b, aa, bb, ab             float64
	wet, off                        float64
	detail, detailObserved          float64
}

var levels = [3]float32{20, 30, 40}

func (s *skill) add(forecast, observed float32) {
	for i, th := range levels {
		f, o := forecast >= th, observed >= th
		if f {
			s.forecast[i]++
		}
		if o {
			s.observed[i]++
		}
		if f || o {
			s.either[i]++
		}
		if f && o {
			s.hit[i]++
		}
	}
	x, y := float64(forecast), float64(observed)
	s.n++
	s.a += x
	s.b += y
	s.aa += x * x
	s.bb += y * y
	s.ab += x * y
	if forecast >= nowcast.Threshold || observed >= nowcast.Threshold {
		s.wet++
		s.off += math.Abs(x - y)
	}
}

func (s *skill) texture(forecast, observed []float32, nx, ny int) {
	for y := 1; y < ny; y++ {
		for x := 1; x < nx; x++ {
			i := y*nx + x
			a, al, au := forecast[i], forecast[i-1], forecast[i-nx]
			b, bl, bu := observed[i], observed[i-1], observed[i-nx]
			if a != a || al != al || au != au || b != b || bl != bl || bu != bu {
				continue
			}
			s.detail += math.Abs(float64(a-al)) + math.Abs(float64(a-au))
			s.detailObserved += math.Abs(float64(b-bl)) + math.Abs(float64(b-bu))
		}
	}
}

func (s *skill) String() string {
	cov := s.ab/s.n - s.a/s.n*s.b/s.n
	corr := cov / math.Sqrt((s.aa/s.n-s.a*s.a/s.n/s.n)*(s.bb/s.n-s.b*s.b/s.n/s.n))
	out := fmt.Sprintf("error %5.2f dBZ  correlation %.3f  detail %.2f ", s.off/s.wet, corr, s.detail/s.detailObserved)
	for i, th := range levels {
		out += fmt.Sprintf("  %2.0f dBZ: CSI %.3f bias %.2f", th, s.hit[i]/s.either[i], s.forecast[i]/s.observed[i])
	}
	return out
}

func TestSkill(t *testing.T) {
	sources := map[string]radar.Source{"dwd": source.DWD(), "opera": source.OPERA(), "conus": source.MRMS("CONUS")}
	src := sources[os.Getenv("RADAR_SKILL")]
	if src == nil {
		t.Skip("RADAR_SKILL is not dwd, opera or conus")
	}
	ctx := context.Background()
	leads := []int{3, 6, 12, 18, 24}
	kinds := []string{"stays", "moved", "nowcast"}
	total := map[string]*skill{}
	for _, k := range leads {
		for _, kind := range kinds {
			total[fmt.Sprint(kind, k)] = &skill{}
		}
	}
	now := time.Now().UTC().Truncate(radar.Step)
	if at := os.Getenv("RADAR_SKILL_UNTIL"); at != "" {
		var err error
		if now, err = time.Parse("2006-01-02T15:04", at); err != nil {
			t.Fatal(err)
		}
	}
	starts := 0
	for s := range 24 {
		start := now.Add(-time.Duration(130+55*s) * time.Minute)
		var frames [][]float32
		var observed [][]float32
		var g *radar.Grid
		complete := true
		for back := 8; back >= 0 && complete; back-- {
			f, err := src.Frame(ctx, start.Add(-time.Duration(back)*radar.Step))
			if complete = err == nil; complete {
				frames, g = append(frames, f.DBZ), f.Grid
			}
		}
		for _, k := range leads {
			if !complete {
				break
			}
			f, err := src.Frame(ctx, start.Add(time.Duration(k)*radar.Step))
			if complete = err == nil && f.Grid.Same(g); complete {
				observed = append(observed, f.DBZ)
			}
		}
		if !complete {
			t.Logf("%s: not all composites are there", start.Format("02 15:04"))
			continue
		}
		starts++
		cellKM := g.DY / 1000
		if g.Proj == nil {
			cellKM = g.DY * 111.2
		}
		newest := frames[len(frames)-1]
		full := nowcastOf(frames, g.Nx, g.Ny, cellKM, leads[len(leads)-1], nil)
		plain := nowcastOf(frames[len(frames)-1:], g.Nx, g.Ny, cellKM, leads[len(leads)-1], full.Motion())
		same := nowcast.Identity(g.Nx, g.Ny)
		ours, moved := make([]float32, g.Cells()), make([]float32, g.Cells())
		for i, k := range leads {
			full.Lead(k, same, ours)
			plain.Lead(k, same, moved)
			a, b, c := total[fmt.Sprint("stays", k)], total[fmt.Sprint("moved", k)], total[fmt.Sprint("nowcast", k)]
			for cell, o := range observed[i] {
				if o != o || ours[cell] != ours[cell] || moved[cell] != moved[cell] || newest[cell] != newest[cell] {
					continue
				}
				a.add(newest[cell], o)
				b.add(moved[cell], o)
				c.add(ours[cell], o)
			}
			a.texture(newest, observed[i], g.Nx, g.Ny)
			b.texture(moved, observed[i], g.Nx, g.Ny)
			c.texture(ours, observed[i], g.Nx, g.Ny)
		}
		full.Close()
		plain.Close()
	}
	if starts == 0 {
		t.Fatal("no start time had all its composites")
	}
	fmt.Printf("%s, %d start times\n", src.Name(), starts)
	for _, k := range leads {
		for _, kind := range kinds {
			fmt.Printf("+%3d min  %-8s %s\n", k*5, kind, total[fmt.Sprint(kind, k)])
		}
	}
}

func nowcastOf(frames [][]float32, nx, ny int, cellKM float64, steps int, known *nowcast.Motion) *nowcast.Nowcast {
	last := len(frames) - 1
	n, _ := nowcast.New(frames[last], last, func(back int) ([]float32, error) {
		return frames[last-back], nil
	}, nx, ny, cellKM, steps, known)
	return n
}
