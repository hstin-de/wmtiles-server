package radar

import (
	"os"
	"runtime"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/hstin-de/wmtiles/reader"
)

func TestReplay(t *testing.T) {
	dir := os.Getenv("RADAR_REPLAY")
	if dir == "" {
		t.Skip("set RADAR_REPLAY to a region directory")
	}
	defer tuneMemory()()
	files := list(dir, observed)
	r, _ := testRegion(t, &Region{Name: "Replay", Source: &band{}})
	cpu := func() float64 {
		var u syscall.Rusage
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &u); err != nil {
			t.Fatal(err)
		}
		return float64(u.Utime.Nano()+u.Stime.Nano()) * 1e-9
	}
	const required = keep + 2
	if len(files) < required {
		t.Fatalf("need %d observations in %s", required, dir)
	}
	files = files[len(files)-required:]
	for i, f := range files {
		if i > 0 && f.time.Sub(files[i-1].time) != Step {
			t.Fatalf("gap before %s", f.time)
		}
		rd, e := reader.Open(f.path)
		if e != nil {
			t.Fatal(e)
		}
		keys := rd.TimeKeys()
		if len(keys) != 1 {
			rd.Close()
			t.Fatalf("expected one observation in %s", f.path)
		}
		ls, e := rd.Layers("reflectivity", keys[0])
		if e != nil || len(ls) != 1 {
			rd.Close()
			t.Fatalf("expected one reflectivity layer in %s, got %d (%v)", f.path, len(ls), e)
		}
		g := ls[0].Geometry()
		grid := &Grid{Nx: int(g.Nx), Ny: int(g.Ny), X0: g.Lon0, Y0: g.Lat0, DX: g.DX, DY: -g.DY}
		if r.out == nil {
			r.grid = grid
			t.Logf("%d x %d", grid.Nx, grid.Ny)
			r.out = outputFor(r.grid, box{})
		} else if !grid.Same(r.grid) {
			rd.Close()
			t.Fatalf("grid changed at %s", f.time)
		}
		a, e := ls[0].ReadCellBand(0, 0, int(g.Ny))
		rd.Close()
		if e != nil {
			t.Fatal(e)
		}
		c := &composite{time: f.time, dbz: a}
		r.recent = append(r.recent, c)
		if len(r.recent) > keep {
			r.recent = slices.Delete(r.recent, 0, 1)
		}
		if i < keep-1 {
			continue
		}
		start, used := time.Now(), cpu()
		if e := r.forecast(t.Context(), c, &progress{r: r, time: f.time, start: start}); e != nil {
			t.Fatal(e)
		}
		var u syscall.Rusage
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &u); err != nil {
			t.Fatal(err)
		}
		t.Logf("wall %.3f s, CPU %.3f s, peak RSS %.0f MiB", time.Since(start).Seconds(), cpu()-used, float64(u.Maxrss)/1024)
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		t.Log("live MiB", m.HeapAlloc>>20)
	}
}
