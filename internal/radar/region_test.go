package radar

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/radar/nowcast"
	"github.com/hstin-de/wmtiles/format"
	"github.com/hstin-de/wmtiles/reader"
)

type band struct {
	mu         sync.Mutex
	grid       Grid
	until      time.Time
	origin     time.Time
	col, width int
	dbz        float32
	blind      int
}

func (b *band) Name() string { return "band" }

func (b *band) publish(t time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.until = t
}

func (b *band) Frame(_ context.Context, t time.Time) (*Frame, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if t.After(b.until) {
		return nil, ErrNotPublished
	}
	g := b.grid
	at := b.col + 2*int(t.Sub(b.origin)/Step)
	dbz := make([]float32, g.Cells())
	for y := range g.Ny {
		for x := range g.Nx {
			switch {
			case x < b.blind:
				dbz[y*g.Nx+x] = nan
			case x >= at && x < at+b.width:
				dbz[y*g.Nx+x] = b.dbz + float32(y%16)
			}
		}
	}
	return &Frame{Time: t, Grid: &g, DBZ: dbz}, nil
}

var (
	testGrid = Grid{Nx: 160, Ny: 96, X0: 5.005, Y0: 50.995, DX: 0.01, DY: 0.01}
	noon     = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
)

func testRegion(t *testing.T, r *Region) (*region, *archive) {
	dir := t.TempDir()
	a := &archive{name: "radar", dir: dir, wake: make(chan struct{}, 1)}
	reg := &region{Region: r, dir: filepath.Join(dir, r.ID()), files: &a.files, changed: a.changed}
	a.regions = []*region{reg}
	return reg, a
}

func valueAt(t *testing.T, path string, at time.Time, lon, lat float64) float32 {
	return seriesAt(t, path, reflectivity.ShortName, at, lon, lat)
}

func seriesAt(t *testing.T, path, series string, at time.Time, lon, lat float64) float32 {
	r, err := reader.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	key, _ := format.TimeKeyFromUnixMs(at.UnixMilli())
	v, err := r.ReadSample(series, key, lat, lon)
	if err != nil {
		t.Fatalf("%s at %s: %v", filepath.Base(path), at.Format("15:04"), err)
	}
	return v
}

func cell(x, y int) (float64, float64) {
	return testGrid.X0 + float64(x)*testGrid.DX, testGrid.Y0 - float64(y)*testGrid.DY
}

func TestCurrentBeforeHistory(t *testing.T) {
	src := &band{grid: testGrid, origin: noon, until: noon, col: 40, width: 30, dbz: 30}
	r, a := testRegion(t, &Region{Name: "Current", Source: src})
	first := true
	r.changed = func(done *progress) {
		a.changed(done)
		if !first {
			return
		}
		first = false
		obs := list(r.dir, observed)
		if done != nil || len(obs) != 1 || !obs[0].time.Equal(noon) {
			t.Fatalf("first publication should contain only the latest observation, got %v", obs)
		}
		if err := a.build(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.poll(t.Context(), noon); err != nil || first {
		t.Fatalf("initial publication missing or failed: %v", err)
	}

	obs := list(r.dir, observed)
	path := obs[len(obs)-1].path
	if err := os.Chtimes(path, noon, noon); err != nil {
		t.Fatal(err)
	}
	next, _ := testRegion(t, r.Region)
	next.dir = r.dir
	src.publish(noon.Add(Step))
	if _, err := next.poll(t.Context(), noon.Add(Step)); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(noon) || len(next.recent) != nowcast.HistoryFrames {
		t.Fatalf("unexpected rewrite or incomplete history: mtime %v, frames %d", info.ModTime(), len(next.recent))
	}
}

func TestGridChangeCanceled(t *testing.T) {
	src := &band{grid: testGrid, origin: noon, until: noon, col: 40, width: 30, dbz: 30}
	r, _ := testRegion(t, &Region{Name: "Grid", Source: src})
	if _, err := r.poll(t.Context(), noon); err != nil {
		t.Fatal(err)
	}
	dir := r.dir
	src.grid.Nx++
	src.publish(noon.Add(Step))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r.changed = func(*progress) { t.Error("published an incomplete grid") }
	if _, err := r.poll(ctx, noon.Add(Step)); err != context.Canceled {
		t.Fatalf("expected cancellation, got %v", err)
	}
	obs := list(dir, observed)
	if len(obs) != int(history/Step)+1 || !obs[len(obs)-1].time.Equal(noon) {
		t.Fatalf("canceled replacement changed the active history: %v", obs)
	}
	if same, err := onGrid(obs[0].path, &testGrid); err != nil || !same {
		t.Fatalf("original grid missing: %v", err)
	}
}

func TestRegionIntoArchive(t *testing.T) {
	src := &band{grid: testGrid, origin: noon, until: noon, col: 40, width: 30, dbz: 30, blind: 8}
	r, a := testRegion(t, &Region{Name: "Test Land", Source: src})
	ctx := context.Background()

	worked, err := r.poll(ctx, noon.Add(2*time.Minute))
	if err != nil || !worked {
		t.Fatalf("poll: worked %v, %v", worked, err)
	}
	if got := len(list(r.dir, observed)); got != int(history/Step)+1 {
		t.Fatalf("%d composites after the first frame, want %d", got, history/Step+1)
	}
	if worked, _ := r.poll(ctx, noon.Add(3*time.Minute)); worked {
		t.Fatal("the same time is worked on twice")
	}
	if err := a.build(); err != nil {
		t.Fatal(err)
	}

	b, err := os.ReadFile(filepath.Join(a.dir, "latest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var l Latest
	if err := json.Unmarshal(b, &l); err != nil {
		t.Fatal(err)
	}
	if !l.First.Equal(noon.Add(-history)) || !l.Last.Equal(noon.Add(horizon)) {
		t.Errorf("the archive reaches from %s to %s", l.First, l.Last)
	}
	if len(l.Regions) != 1 || l.Regions[0].Name != "Test Land" || !l.Regions[0].Observed.Equal(noon) {
		t.Errorf("regions: %+v", l.Regions)
	}
	path := filepath.Join(a.dir, l.File)

	lon, lat := cell(40+15, 32)
	if v := valueAt(t, path, noon, lon, lat); v != 30 {
		t.Errorf("the band at noon is %g dBZ, want 30", v)
	}
	lon, lat = cell(40+15-2*12, 35)
	if v := valueAt(t, path, noon.Add(-time.Hour), lon, lat); v != 33 {
		t.Errorf("the band an hour before is %g dBZ, want 33", v)
	}
	lon, lat = cell(120, 32)
	if v := valueAt(t, path, noon, lon, lat); v != 0 {
		t.Errorf("beside the band there are %g dBZ", v)
	}
	lon, lat = cell(3, 32)
	if v := valueAt(t, path, noon, lon, lat); v == v {
		t.Errorf("outside the coverage there are %g dBZ", v)
	}

	lon, lat = cell(40+15+2*6, 32)
	if v := valueAt(t, path, noon.Add(30*time.Minute), lon, lat); v < 20 {
		t.Errorf("the band half an hour later is %g dBZ where it should be", v)
	}
	lon, lat = cell(40+5, 32)
	if v := valueAt(t, path, noon.Add(30*time.Minute), lon, lat); v > 5 {
		t.Errorf("half an hour later there are still %g dBZ where the band has left", v)
	}
	lon, lat = cell(8+2*12-4, 32)
	if v := valueAt(t, path, noon.Add(time.Hour), lon, lat); v == v {
		t.Errorf("an hour later a cell fed from outside the coverage has %g dBZ", v)
	}

	want := 2 * 0.01 * math.Cos(50.7*math.Pi/180) * degree / 1000 * float64(time.Hour/Step)
	for _, at := range []time.Time{noon, noon.Add(30 * time.Minute), noon.Add(horizon)} {
		lon, lat = cell(40+15+2*int(at.Sub(noon)/Step), 32)
		u := float64(seriesAt(t, path, motionU.ShortName, at, lon, lat))
		v := float64(seriesAt(t, path, motionV.ShortName, at, lon, lat))
		if math.Abs(u-want) > 1.5 || (at.Equal(noon) && math.Abs(v) > 1.5) {
			t.Errorf("at %s the band moves %.1f km/h east and %.1f north, want %.1f and 0", at.Format("15:04"), u, v, want)
		}
	}
	lon, lat = cell(3, 32)
	if u := seriesAt(t, path, motionU.ShortName, noon, lon, lat); u == u {
		t.Errorf("outside the coverage the motion is %g km/h", u)
	}

	src.publish(noon.Add(Step))
	if worked, err := r.poll(ctx, noon.Add(7*time.Minute)); err != nil || !worked {
		t.Fatalf("poll: worked %v, %v", worked, err)
	}
	if err := a.build(); err != nil {
		t.Fatal(err)
	}
	if obs := list(r.dir, observed); len(obs) != int(history/Step)+1 || !obs[0].time.Equal(noon.Add(Step-history)) {
		t.Errorf("%d composites on disk, the oldest of %s", len(obs), obs[0].time.Format("15:04"))
	}
	now := list(r.dir, forecast)
	if len(now) != int(horizon/Step)/framesPerFile || !now[0].time.Equal(noon.Add(Step)) || now[1].lead != 5*(framesPerFile+1) {
		t.Errorf("forecasts on disk: %v", now)
	}
}

func TestLateFill(t *testing.T) {
	g := testGrid
	g.Ny = 420
	src := &band{grid: g, origin: noon, until: noon, col: 20, width: 10, dbz: 20}
	fillGrid := Grid{Nx: 80, Ny: 96, X0: 5.805, Y0: 50.995, DX: 0.01, DY: 0.01}
	fill := &band{grid: fillGrid, origin: noon, until: noon.Add(-Step), col: 20, width: 10, dbz: 40}
	r, _ := testRegion(t, &Region{Name: "Two", Source: src, Fill: []Source{fill}})
	ctx := context.Background()
	if _, err := r.poll(ctx, noon); err != nil {
		t.Fatal(err)
	}
	obs := list(r.dir, observed)
	newest := obs[len(obs)-1]
	if !newest.time.Equal(noon) {
		t.Fatalf("newest composite of %s", newest.time)
	}
	lon, lat := cell(80+20+5, 32)
	before := valueAt(t, newest.path, noon, lon, lat)
	if before != 40 {
		t.Errorf("the late fill is in with %g dBZ, moved to where it would be it has 40", before)
	}
	if c := r.recent[len(r.recent)-1]; c.packedSource == nil || c.packed == nil || c.dbz != nil || c.source != nil {
		t.Fatal("the late fill did not keep both frames compressed")
	}

	fill.publish(noon.Add(Step))
	src.publish(noon.Add(Step))
	if _, err := r.poll(ctx, noon.Add(Step)); err != nil {
		t.Fatal(err)
	}
	for _, c := range r.recent {
		if c.source != nil || c.packedSource != nil {
			t.Errorf("the composite of %s still waits for its fill", c.time.Format("15:04"))
		}
	}
	lon, lat = cell(20+5, 32)
	if v := valueAt(t, newest.path, noon, lon, lat); v != 20 {
		t.Errorf("the band of the source is %g dBZ", v)
	}
	lon, lat = cell(80+20+5, 32)
	if v := valueAt(t, newest.path, noon, lon, lat); v != 40 {
		t.Errorf("the band of the fill is %g dBZ after it has caught up", v)
	}
}

func TestSkippedTime(t *testing.T) {
	src := &band{grid: testGrid, origin: noon, until: noon, col: 40, width: 30, dbz: 30}
	r, _ := testRegion(t, &Region{Name: "Busy", Source: src})
	ctx := context.Background()
	if _, err := r.poll(ctx, noon); err != nil {
		t.Fatal(err)
	}
	src.publish(noon.Add(2 * Step))
	if _, err := r.poll(ctx, noon.Add(2*Step)); err != nil {
		t.Fatal(err)
	}
	obs := list(r.dir, observed)
	if n := len(obs); !obs[n-1].time.Equal(noon.Add(2*Step)) || !obs[n-2].time.Equal(noon.Add(Step)) {
		t.Errorf("the newest composites are of %s and %s", obs[n-2].time.Format("15:04"), obs[n-1].time.Format("15:04"))
	}
	if len(r.recent) != keep {
		t.Errorf("%d composites are there for the nowcast, want %d", len(r.recent), keep)
	}
}

func TestRim(t *testing.T) {
	const nx, ny = 40, 30
	f := make([]float32, nx*ny)
	for y := range ny {
		for x := range 10 {
			f[y*nx+x] = nan
		}
	}
	w := rim(f, nx, ny, 5)
	if w[15*nx+5] != 0 || w[15*nx+10] > 0.1 || w[15*nx+16] != 1 || w[15*nx+13] <= w[15*nx+11] {
		t.Errorf("weights across the edge: %v", w[15*nx+5:15*nx+18])
	}

	src := &band{grid: testGrid, origin: noon, until: noon, col: 40, width: 30, dbz: 30, blind: 20}
	r, a := testRegion(t, &Region{Name: "Rimmed", Source: src, Rim: 10})
	if _, err := r.poll(context.Background(), noon); err != nil {
		t.Fatal(err)
	}
	if err := a.build(); err != nil {
		t.Fatal(err)
	}
	lon, lat := cell(40+15, 40)
	path := filepath.Join(a.dir, a.builtAt().Format(archiveStamp)+".wmt")
	if v := valueAt(t, path, noon, lon, lat); v != 38 {
		t.Errorf("the band is %g dBZ in a region with a rim", v)
	}
}

func TestMergeAndDespeckle(t *testing.T) {
	dst := []float32{nan, 10, 30, nan, 0}
	merge(dst, []float32{20, nan, 25, nan, 15})
	want := []float32{20, 10, 30, nan, 15}
	for i := range want {
		if dst[i] != want[i] && (dst[i] == dst[i] || want[i] == want[i]) {
			t.Errorf("merge: cell %d is %g, want %g", i, dst[i], want[i])
		}
	}

	const nx, ny = 12, 8
	f := make([]float32, nx*ny)
	f[2*nx+2] = 40
	f[2*nx+6], f[2*nx+7] = 40, 40
	f[5*nx+3], f[5*nx+4], f[6*nx+3] = 30, 30, 30
	f[5*nx+9] = 3
	Despeckle(f, nx, ny)
	if f[2*nx+2] != 0 || f[2*nx+6] != 0 || f[2*nx+7] != 0 {
		t.Error("single cells and pairs stay")
	}
	if f[5*nx+3] != 30 || f[5*nx+4] != 30 || f[6*nx+3] != 30 || f[5*nx+9] != 3 {
		t.Error("more than speckle is removed")
	}
}

func TestPackedHistory(t *testing.T) {
	frame := make([]float32, 512*512+1)
	for i := range frame {
		if i%7 == 0 {
			frame[i] = nan
		} else if i%13 == 0 {
			frame[i] = float32(i) / 1000
		}
	}
	c := composite{dbz: frame}
	c.pack()
	if c.dbz != nil || len(c.packed) == 0 {
		t.Fatal("history is still uncompressed")
	}
	for range 2 {
		got, err := decompress(make([]float32, len(frame)), c.packed)
		if err != nil {
			t.Fatal(err)
		}
		for i, v := range frame {
			if math.Float32bits(got[i]) != math.Float32bits(v) {
				t.Fatalf("history changed at cell %d", i)
			}
		}
	}
	if _, err := decompress(make([]float32, len(frame)+1), c.packed); err == nil {
		t.Fatal("accepted a different grid size")
	}
}

func TestRimWindow(t *testing.T) {
	const nx, ny = 23, 14
	src := make([]float32, nx*ny)
	for i := range src {
		if i%7 == 0 || i%11 == 0 {
			src[i] = nan
		}
	}
	for _, radius := range []int{1, 4, 9, 25} {
		got := rim(append([]float32(nil), src...), nx, ny, radius)
		for i, w := range got {
			x, y := i%nx, i/nx
			var covered float32
			for j := max(0, y-radius); j <= min(ny-1, y+radius); j++ {
				for k := max(0, x-radius); k <= min(nx-1, x+radius); k++ {
					if v := src[j*nx+k]; v == v {
						covered++
					}
				}
			}
			side := float32(2*radius + 1)
			if want := max(2*covered/(side*side)-1, 0); w != want {
				t.Fatalf("cell %d radius %d: got %g, want %g", i, radius, w, want)
			}
		}
	}
}
