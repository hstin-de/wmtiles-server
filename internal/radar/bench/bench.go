package bench

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/DataDog/zstd"

	"github.com/hstin-de/wmtiles-server/internal/radar"
	"github.com/hstin-de/wmtiles-server/internal/radar/nowcast"
	"github.com/hstin-de/wmtiles-server/internal/radar/source"
)

const (
	leads    = 24
	lookBack = nowcast.HistoryFrames
	unpacked = 3
	giveUp   = 20 * time.Minute
	catchUp  = 47 * time.Hour
)

const (
	ours        = "ours"
	dwd         = "dwd"
	persistence = "persistence"
	live        = "live"
	liveStill   = "liveStill"
)

var variants = []string{ours, dwd, persistence, live, liveStill}

const hxObserved = "hx"

type bench struct {
	dir     string
	wn      *source.WN
	hxSrc   radar.Source
	hx, wns *series
	results *results
	grid    atomic.Pointer[radar.Grid]
}

func Run(ctx context.Context, dir, addr string) error {
	for _, d := range []string{"wn", "forecast", "results", "map"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			return err
		}
	}
	b := &bench{dir: dir, wn: source.DWDNowcast(), hxSrc: source.DWD()}
	b.hx = &series{frames: map[time.Time]*radar.Frame{}, packed: map[time.Time][]byte{}, load: b.hxSrc.Frame}
	b.wns = &series{frames: map[time.Time]*radar.Frame{}, packed: map[time.Time][]byte{}, load: func(ctx context.Context, t time.Time) (*radar.Frame, error) {
		file, err := b.wnFile(ctx, t)
		if err != nil {
			return nil, err
		}
		return source.ReadWN(file, t, 0)
	}}
	var err error
	if b.results, err = loadResults(filepath.Join(dir, "results")); err != nil {
		return err
	}
	served := make(chan error, 1)
	go func() { served <- b.serve(ctx, addr) }()

	next := time.Now().UTC().Add(-catchUp).Truncate(radar.Step)
	if last, err := os.ReadFile(filepath.Join(dir, "last")); err == nil {
		if t, err := time.Parse(time.RFC3339, string(last)); err == nil && t.Add(radar.Step).After(next) {
			next = t.Add(radar.Step)
		}
	}
	log.Printf("bench: from %s, on http://%s", next.Format("2006-01-02 15:04"), addr)
	sleep := func(d time.Duration) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-served:
			return err
		case <-time.After(d):
			return nil
		}
	}
	for {
		if err := sleep(max(time.Until(next.Add(2*time.Minute)), 0)); err != nil {
			return ignoreStop(ctx, err)
		}
		err := b.step(ctx, next)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil && time.Since(next) <= giveUp {
			if !errors.Is(err, radar.ErrNotPublished) {
				log.Printf("bench: %s: %v", next.Format("15:04"), err)
			}
			if err := sleep(10 * time.Second); err != nil {
				return ignoreStop(ctx, err)
			}
			continue
		}
		if err != nil {
			log.Printf("bench: %s left out: %v", next.Format("15:04"), err)
		}
		if err := os.WriteFile(filepath.Join(dir, "last"), []byte(next.Format(time.RFC3339)), 0o644); err != nil {
			return err
		}
		next = next.Add(radar.Step)
	}
}

func ignoreStop(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func (b *bench) step(ctx context.Context, t time.Time) error {
	start := time.Now()
	file, err := b.wnFile(ctx, t)
	if err != nil {
		return err
	}
	wnTruth, err := source.ReadWN(file, t, 0)
	if err != nil {
		return err
	}
	b.grid.Store(wnTruth.Grid)
	hxTruth, err := b.hxObserved(ctx, t, wnTruth.Grid)
	if err != nil {
		return err
	}
	took := fmt.Sprintf("fetch %.1f", time.Since(start).Seconds())
	type measuring struct {
		count int
		took  time.Duration
		err   error
	}
	measured := make(chan measuring, 1)
	go func() {
		began := time.Now()
		count, err := b.measure(t, wnTruth.DBZ, hxTruth, wnTruth.Grid)
		measured <- measuring{count, time.Since(began), err}
	}()
	note := ""
	for _, v := range []struct {
		name string
		s    *series
	}{{live, b.hx}, {ours, b.wns}} {
		began := time.Now()
		newest, count, err := v.s.history(ctx, t)
		if err == nil && count == lookBack {
			err = b.forecast(v.name, t, newest, v.s.past(t), wnTruth.Grid)
		}
		if err != nil {
			<-measured
			return err
		}
		if count < lookBack {
			note += fmt.Sprintf(", %s from %d composites only: left out", v.name, count)
			continue
		}
		took += fmt.Sprintf(", %s %.1f", v.name, time.Since(began).Seconds())
	}
	m := <-measured
	if m.err != nil {
		return m.err
	}
	took += fmt.Sprintf(", measure %.1f alongside", m.took.Seconds())
	b.prune(t)
	log.Printf("bench: %s in %.1f s (%s), %d forecasts measured%s", t.Format("15:04"), time.Since(start).Seconds(), took, m.count, note)
	return nil
}

func (b *bench) wnFile(ctx context.Context, t time.Time) ([]byte, error) {
	path := filepath.Join(b.dir, "wn", stamp(t)+".tar")
	if file, err := os.ReadFile(path); err == nil {
		return file, nil
	}
	file, err := b.wn.Get(ctx, t)
	if err != nil {
		return nil, err
	}
	return file, writeFile(path, file)
}

func (b *bench) hxObserved(ctx context.Context, t time.Time, wn *radar.Grid) ([]float32, error) {
	path := b.forecastPath(hxObserved, t, 0)
	if v, err := readField(path, wn.Cells()); err == nil {
		return v, nil
	}
	f, err := b.hxSrc.Frame(ctx, t)
	if err != nil {
		return nil, err
	}
	km := make([]float32, wn.Cells())
	if err := coarsen(f.DBZ, f.Grid, wn, km); err != nil {
		return nil, err
	}
	b.hx.put(f)
	return km, writeField(path, km)
}

type series struct {
	frames map[time.Time]*radar.Frame
	packed map[time.Time][]byte
	load   func(context.Context, time.Time) (*radar.Frame, error)
}

func (s *series) put(f *radar.Frame) {
	radar.Despeckle(f.DBZ, f.Grid.Nx, f.Grid.Ny)
	s.frames[f.Time] = f
}

func (s *series) get(ctx context.Context, t time.Time) (*radar.Frame, error) {
	if f := s.frames[t]; f != nil {
		return f, nil
	}
	f, err := s.load(ctx, t)
	if err != nil {
		return nil, err
	}
	s.put(f)
	return f, nil
}

func (s *series) history(ctx context.Context, t time.Time) (*radar.Frame, int, error) {
	newest, err := s.get(ctx, t)
	if err != nil {
		return nil, 0, err
	}
	count := 1
	for ; count < lookBack; count++ {
		at := t.Add(-time.Duration(count) * radar.Step)
		f, err := s.get(ctx, at)
		if errors.Is(err, radar.ErrNotPublished) || err == nil && !f.Grid.Same(newest.Grid) {
			break
		}
		if err != nil {
			return nil, 0, err
		}
		if count >= unpacked && f.DBZ != nil {
			if s.packed[at], err = zstd.CompressLevel(nil, bytesOf(f.DBZ), 1); err != nil {
				return nil, 0, err
			}
			f.DBZ = nil
		}
	}
	return newest, count, nil
}

func (s *series) past(t time.Time) func(back int) ([]float32, error) {
	var buf []float32
	return func(back int) ([]float32, error) {
		at := t.Add(-time.Duration(back) * radar.Step)
		f := s.frames[at]
		if f.DBZ != nil {
			return f.DBZ, nil
		}
		if buf == nil {
			buf = make([]float32, f.Grid.Cells())
		}
		_, err := zstd.DecompressInto(bytesOf(buf), s.packed[at])
		return buf, err
	}
}

func (b *bench) forecast(name string, t time.Time, newest *radar.Frame, past func(int) ([]float32, error), wn *radar.Grid) error {
	g := newest.Grid
	n, err := nowcast.New(newest.DBZ, lookBack-1, past, g.Nx, g.Ny, g.DY/1000, leads, nil)
	if err != nil {
		return err
	}
	defer n.Close()
	same := nowcast.Identity(g.Nx, g.Ny)
	out := make([]float32, g.Cells())
	var wg sync.WaitGroup
	errs := make([]error, leads)
	for k := 1; k <= leads; k++ {
		n.Lead(k, same, out)
		km := make([]float32, wn.Cells())
		if err := coarsen(out, g, wn, km); err != nil {
			wg.Wait()
			return err
		}
		wg.Go(func() { errs[k-1] = writeField(b.forecastPath(name, t, 5*k), km) })
	}
	wg.Wait()
	return errors.Join(errs...)
}

func coarsen(src []float32, g, wn *radar.Grid, dst []float32) error {
	factor := g.Nx / wn.Nx
	if factor < 1 || factor*wn.Nx != g.Nx || factor*wn.Ny != g.Ny {
		return fmt.Errorf("%d x %d cells do not fall into the %d x %d of WN", g.Nx, g.Ny, wn.Nx, wn.Ny)
	}
	if factor == 1 {
		copy(dst, src)
		return nil
	}
	area := float64(factor * factor)
	bands := runtime.NumCPU()
	var wg sync.WaitGroup
	for band := range bands {
		wg.Go(func() {
			for y := band * wn.Ny / bands; y < (band+1)*wn.Ny/bands; y++ {
				for x := range wn.Nx {
					var z float64
					for dy := range factor {
						for _, v := range src[(y*factor+dy)*g.Nx+x*factor:][:factor] {
							z += math.Exp(float64(v) * (math.Ln10 / 10))
						}
					}
					dst[y*wn.Nx+x] = float32(10 * math.Log10(z/area))
				}
			}
		})
	}
	wg.Wait()
	return nil
}

func (b *bench) forecastPath(name string, t time.Time, minutes int) string {
	return filepath.Join(b.dir, "forecast", stamp(t), fmt.Sprintf("%s-%03d.zst", name, minutes))
}

func (b *bench) measure(t time.Time, wnTruth, hxTruth []float32, g *radar.Grid) (int, error) {
	found := make([]*result, leads)
	errs := make([]error, leads)
	slots := make(chan struct{}, measureAtOnce)
	var wg sync.WaitGroup
	for k := 1; k <= leads; k++ {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			found[k-1], errs[k-1] = b.measureLead(t, k, wnTruth, hxTruth, g)
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return 0, err
	}
	if err := b.saveMap("observed", t, 0, wnTruth, g); err != nil {
		return 0, err
	}
	var lines []result
	for _, r := range found {
		if r != nil {
			lines = append(lines, *r)
		}
	}
	return len(lines), b.results.add(t, lines)
}

const measureAtOnce = 8

func (b *bench) measureLead(t time.Time, k int, wnTruth, hxTruth []float32, g *radar.Grid) (*result, error) {
	cells := g.Cells()
	s := t.Add(-time.Duration(k) * radar.Step)
	f := map[string][]float32{}
	for _, file := range []struct {
		name, as string
		minutes  int
	}{{live, live, 5 * k}, {ours, ours, 5 * k}, {hxObserved, liveStill, 0}} {
		v, err := readField(b.forecastPath(file.name, s, file.minutes), cells)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		f[file.as] = v
	}
	tar, err := os.ReadFile(filepath.Join(b.dir, "wn", stamp(s)+".tar"))
	if err != nil {
		return nil, nil
	}
	theirs, err := source.ReadWN(tar, s, time.Duration(5*k)*time.Minute)
	if err != nil {
		return nil, err
	}
	before, err := source.ReadWN(tar, s, 0)
	if err != nil {
		return nil, err
	}
	if !theirs.Grid.Same(g) || !before.Grid.Same(g) {
		return nil, nil
	}
	r := compareProducts(wnTruth, before.DBZ, f[ours], theirs.DBZ, hxTruth, f[liveStill], f[live])
	r.Start, r.Lead = s, 5*k
	f[dwd] = theirs.DBZ
	if slices.Contains(mapLeads, 5*k) {
		for _, name := range []string{ours, dwd} {
			if err := b.saveMap(name, s, 5*k, f[name], g); err != nil {
				return nil, err
			}
		}
	}
	return r, nil
}

func (b *bench) prune(t time.Time) {
	for kind, done := range map[string]time.Time{"wn": t.Add(-leads * radar.Step), "forecast": t.Add(-leads * radar.Step), "map": t.Add(-mapsKept)} {
		entries, _ := os.ReadDir(filepath.Join(b.dir, kind))
		for _, e := range entries {
			name := e.Name()
			if len(name) < 13 {
				continue
			}
			if at, err := time.Parse("20060102_1504", name[:13]); err == nil && !at.After(done) {
				os.RemoveAll(filepath.Join(b.dir, kind, name))
			}
		}
	}
	oldest := t.Add(-(lookBack - 1) * radar.Step)
	for _, s := range []*series{b.hx, b.wns} {
		for at := range s.frames {
			if at.Before(oldest) {
				delete(s.frames, at)
				delete(s.packed, at)
			}
		}
	}
}

func stamp(t time.Time) string { return t.UTC().Format("20060102_1504") }

func bytesOf(v []float32) []byte { return unsafe.Slice((*byte)(unsafe.Pointer(&v[0])), 4*len(v)) }

func writeField(path string, v []float32) error {
	packed, err := zstd.Compress(nil, bytesOf(v))
	if err != nil {
		return err
	}
	return writeFile(path, packed)
}

func readField(path string, cells int) ([]float32, error) {
	file, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	raw, err := zstd.Decompress(nil, file)
	if err != nil {
		return nil, err
	}
	if len(raw) != 4*cells {
		return nil, fmt.Errorf("%s: %d bytes, not %d cells", path, len(raw), cells)
	}
	out := make([]float32, cells)
	copy(bytesOf(out), raw)
	return out, nil
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path+".part", data, 0o644); err != nil {
		return err
	}
	return os.Rename(path+".part", path)
}
