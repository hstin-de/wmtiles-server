package bench

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DataDog/zstd"
	"github.com/hstin-de/wmtiles-server/internal/radar"
	"github.com/hstin-de/wmtiles-server/internal/radar/nowcast"
	"github.com/hstin-de/wmtiles-server/internal/radar/source"
)

var references = []string{"extrapolation", "sprog", "steps", "steps-median", "linda"}

func TestArchive(t *testing.T) {
	dir := os.Getenv("RADAR_WN")
	prefix, suffix := "composite_wn_", ".tar.zst"
	names := []string{ours, dwd}
	every := 6
	hx := os.Getenv("RADAR_HX") != ""
	if hx {
		if dir != "" {
			t.Fatal("choose one of RADAR_HX and RADAR_WN")
		}
		dir = os.Getenv("RADAR_HX")
		prefix, suffix = "composite_hx_", "-hd5.zst"
		names = []string{live, liveStill}
		every = 24
	}
	if dir == "" {
		t.Skip("set RADAR_WN or RADAR_HX to a directory of compressed DWD composites")
	}
	history := lookBack
	if arg := os.Getenv("RADAR_HISTORY"); arg != "" {
		v, err := strconv.Atoi(arg)
		if err != nil || v < 1 || v > lookBack {
			t.Fatalf("RADAR_HISTORY must be between 1 and %d", lookBack)
		}
		history = v
	}
	save, compare := os.Getenv("RADAR_SAVE"), os.Getenv("RADAR_COMPARE")
	if compare != "" {
		if save != "" {
			t.Fatal("choose one of RADAR_COMPARE and RADAR_SAVE")
		}
		names = append(names, "previous")
	}
	reference := os.Getenv("RADAR_REFERENCE")
	var methods []string
	if reference != "" {
		if hx {
			t.Fatal("pySTEPS forecasts from WN, not HX")
		}
		for _, name := range references {
			if found, _ := filepath.Glob(filepath.Join(reference, name+"-????????_????-005.zst")); len(found) > 0 {
				methods = append(methods, name)
			}
		}
		if len(methods) == 0 {
			t.Fatal("no forecasts of pySTEPS in", reference)
		}
		names = append(names, methods...)
	}
	referencePath := func(name string, at time.Time, k int) string {
		return filepath.Join(reference, fmt.Sprintf("%s-%s-%03d.zst", name, stamp(at), 5*k))
	}
	layout := prefix + "20060102_1504"
	files, err := filepath.Glob(filepath.Join(dir, prefix+"*"+suffix))
	if err != nil {
		t.Fatal(err)
	}
	read := func(at time.Time) []byte {
		path := filepath.Join(dir, at.Format(layout)+suffix)
		packed, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		data, err := zstd.Decompress(nil, packed)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return data
	}
	decode := func(data []byte, at time.Time, k int) *radar.Frame {
		var f *radar.Frame
		var err error
		if hx {
			f, err = source.ReadHX(data, at)
		} else {
			f, err = source.ReadWN(data, at, time.Duration(k)*radar.Step)
		}
		if err != nil {
			t.Fatalf("%s +%d min: %v", at, k*5, err)
		}
		return f
	}
	var elapsed time.Duration
	var starts int
	var compared [3]int
	won := make([][3]float64, len(names))
	beaten := make([][][3]float64, len(methods))
	met := make([][3]int, len(methods))
	for r := range beaten {
		beaten[r] = make([][3]float64, 2)
	}
	totals := make([][]Score, leads)
	for k := range totals {
		totals[k] = make([]Score, len(names))
	}
	first := 8
	for first < lookBack-1 {
		first += every
	}
window:
	for i := first; i+leads < len(files); i += every {
		at, err := time.Parse(layout, strings.TrimSuffix(filepath.Base(files[i]), suffix))
		if err != nil {
			t.Fatal(err)
		}
		for j := 1 - lookBack; j <= leads; j++ {
			path := files[i+j]
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			want := at.Add(time.Duration(j)*radar.Step).Format(layout) + suffix
			if info.Size() == 0 || filepath.Base(path) != want {
				t.Log("skipping window", at, "missing or empty", want)
				continue window
			}
		}
		for _, name := range methods {
			for k := 1; k <= leads; k++ {
				if _, err := os.Stat(referencePath(name, at, k)); err != nil {
					t.Log("skipping window", at, "without", name)
					continue window
				}
			}
		}
		data := read(at)
		newest := decode(data, at, 0)
		g := newest.Grid
		km := func(v []float32) []float32 {
			if !hx {
				return v
			}
			grid := radar.Grid{Nx: g.Nx / 4, Ny: g.Ny / 4}
			dst := make([]float32, grid.Cells())
			if err := coarsen(v, g, &grid, dst); err != nil {
				t.Fatal(err)
			}
			return dst
		}
		still := km(newest.DBZ)
		if !hx {
			still = slices.Clone(still)
		}
		frames := make([][]float32, history)
		for back := range history {
			f := newest
			if back > 0 {
				prev := at.Add(-time.Duration(back) * radar.Step)
				f = decode(read(prev), prev, 0)
			}
			if !g.Same(f.Grid) {
				t.Fatal("changed grid", f.Time)
			}
			radar.Despeckle(f.DBZ, g.Nx, g.Ny)
			frames[history-1-back] = f.DBZ
		}
		m := nowcast.Identity(g.Nx, g.Ny)
		out := make([]float32, g.Cells())
		start := time.Now()
		n := nowcastOf(frames, g.Nx, g.Ny, g.DY/1000, leads, nil)
		elapsed += time.Since(start)
		for k := 1; k <= leads; k++ {
			valid := at.Add(time.Duration(k) * radar.Step)
			truth := decode(read(valid), valid, 0)
			if !truth.Grid.Same(g) {
				t.Fatal("changed grid", valid)
			}
			other := still
			if !hx {
				theirs := decode(data, at, k)
				if !theirs.Grid.Same(g) {
					t.Fatal("changed grid", at)
				}
				other = theirs.DBZ
			}
			start = time.Now()
			n.Lead(k, m, out)
			elapsed += time.Since(start)
			fields := [][]float32{km(out), other}
			file := fmt.Sprintf("%s-%s-%03d.zst", names[0], stamp(at), 5*k)
			if save != "" {
				if err := writeField(filepath.Join(save, file), fields[0]); err != nil {
					t.Fatal(err)
				}
			}
			if compare != "" {
				old, err := readField(filepath.Join(compare, file), len(other))
				if err != nil {
					t.Fatal(err)
				}
				fields = append(fields, old)
			}
			if reference != "" {
				for _, name := range methods {
					v, err := readField(referencePath(name, at, k), len(other))
					if err != nil {
						t.Fatal(err)
					}
					fields = append(fields, v)
				}
			}
			if !hx {
				fields = append(fields, still)
			}
			_, scores := scoreFields(km(truth.DBZ), fields...)
			scores = scores[:len(names)]
			for v := range scores {
				totals[k-1][v].merge(&scores[v])
			}
			countWins(scores, won, &compared)
			if reference != "" {
				for r := range methods {
					countWins([]Score{scores[0], scores[len(names)-len(methods)+r]}, beaten[r], &met[r])
				}
			}
		}
		n.Close()
		starts++
	}
	if starts == 0 {
		t.Fatal("no complete starts")
	}
	t.Log(starts, "starts, mean forecast time", elapsed/time.Duration(starts))
	for v, name := range names {
		if v != 1 {
			t.Log(name, "wins against", names[1], won[v], "out of", compared)
		}
	}
	if reference != "" {
		for r, name := range methods {
			t.Log(names[0], "wins against", name, beaten[r][0], "out of", met[r])
		}
	}
	for k, row := range totals {
		for v, s := range row {
			line, err := json.Marshal(shown(&s, 1))
			if err != nil {
				t.Fatal(err)
			}
			t.Log(5*(k+1), names[v], string(line))
		}
	}
}

func countWins(scores []Score, won [][3]float64, compared *[3]int) {
	values := make([]scoreShown, len(scores))
	for i := range scores {
		values[i] = shown(&scores[i], minArea)
	}
level:
	for l := range levels {
		for _, v := range values {
			if v.CSI[l] == nil {
				continue level
			}
		}
		compared[l]++
		other := *values[1].CSI[l]
		for i, v := range values {
			if i == 1 {
				continue
			}
			switch c := *v.CSI[l]; {
			case c > other:
				won[i][l]++
			case c == other:
				won[i][l] += 0.5
			}
		}
	}
}

func TestCountWinsUsesCommonSample(t *testing.T) {
	scores := []Score{
		{Hit: [3]int64{500, 300, 50}, Observed: [3]int64{600, 500, 50}, Forecast: [3]int64{500, 300, 50}},
		{Hit: [3]int64{400, 300, 50}, Observed: [3]int64{600, 500, 50}, Forecast: [3]int64{400, 300, 550}},
		{Hit: [3]int64{300, 400, 50}, Observed: [3]int64{600, 500, 50}, Forecast: [3]int64{300, 400, 550}},
	}
	won := make([][3]float64, len(scores))
	var compared [3]int
	countWins(scores, won, &compared)
	if compared != [3]int{1, 1, 0} || won[0] != [3]float64{1, 0.5, 0} || won[2] != [3]float64{0, 1, 0} {
		t.Fatalf("compared %v, wins %v", compared, won)
	}
}

func nowcastOf(frames [][]float32, nx, ny int, cellKM float64, steps int, known *nowcast.Motion) *nowcast.Nowcast {
	last := len(frames) - 1
	n, _ := nowcast.New(frames[last], last, func(back int) ([]float32, error) {
		return frames[last-back], nil
	}, nx, ny, cellKM, steps, known)
	return n
}
