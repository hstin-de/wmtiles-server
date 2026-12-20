package bench

import (
	"bytes"
	"compress/gzip"
	"io"
	"math"
	"os"
	"testing"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/radar"
)

func TestProductCoverage(t *testing.T) {
	gap := float32(math.NaN())
	r := compareProducts(
		[]float32{30, 0, gap, 40, 40, 40, 0},
		[]float32{0, 0, 40, gap, 40, 40, 0},
		[]float32{30, 30, 40, 40, gap, 40, 0},
		[]float32{0, 0, 40, 40, 40, gap, 0},
		[]float32{gap, 40, 40, 40, 40, 40, 0},
		[]float32{40, gap, 40, 40, 40, 40, 0},
		[]float32{40, 40, gap, 40, 40, 40, 0},
	)
	if r.Cells != 3 || r.HXCells != 4 {
		t.Fatalf("cells WN %d HX %d", r.Cells, r.HXCells)
	}
	for name, want := range map[string]Score{
		ours:        {Hit: [3]int64{1, 1}, Forecast: [3]int64{2, 2}, Observed: [3]int64{1, 1}, Wet: 2, Off: 30},
		dwd:         {Observed: [3]int64{1, 1}, Wet: 1, Off: 30},
		persistence: {Observed: [3]int64{1, 1}, Wet: 1, Off: 30},
		live:        {Hit: [3]int64{3, 3, 3}, Forecast: [3]int64{3, 3, 3}, Observed: [3]int64{3, 3, 3}, Wet: 3},
		liveStill:   {Hit: [3]int64{3, 3, 3}, Forecast: [3]int64{3, 3, 3}, Observed: [3]int64{3, 3, 3}, Wet: 3},
	} {
		if got := *r.Scores[name]; got != want {
			t.Errorf("%s got %+v, want %+v", name, got, want)
		}
	}
}

func TestCoarsenCoverage(t *testing.T) {
	src := make([]float32, 12*4)
	for i := range src {
		if i%12 >= 8 {
			src[i] = 30
		}
	}
	src[3*12+3] = float32(math.NaN())
	dst := make([]float32, 3)
	if err := coarsen(src, &radar.Grid{Nx: 12, Ny: 4}, &radar.Grid{Nx: 3, Ny: 1}, dst); err != nil {
		t.Fatal(err)
	}
	if !math.IsNaN(float64(dst[0])) || dst[1] != 0 || dst[2] != 30 {
		t.Fatalf("partial coverage, dry, wet: %v", dst)
	}
}

func TestMapThresholds(t *testing.T) {
	b := bench{dir: t.TempDir()}
	at := time.Time{}
	field := []float32{float32(math.NaN()), 0, 19.99, 20, 29.99, 30, 39.99, 40}
	if err := b.saveMap(ours, at, 15, field, &radar.Grid{Nx: len(field), Ny: 1}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(b.mapFile(ours, at, 15))
	if err != nil {
		t.Fatal(err)
	}
	z, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	raw, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw[4:], []byte{0, 1, 19, 20, 29, 30, 39, 40}) {
		t.Fatal(raw)
	}
}
