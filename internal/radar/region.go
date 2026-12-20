package radar

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/radar/nowcast"
	"github.com/hstin-de/wmtiles/encoder"
)

type Region struct {
	Name   string
	Source Source
	Fill   []Source
	Rim    float64
}

func (r *Region) ID() string {
	return strings.ToLower(strings.Join(strings.Fields(r.Name), "-"))
}

const (
	history       = 2 * time.Hour
	horizon       = 2 * time.Hour
	lookBack      = 30 * time.Minute
	fillBehind    = 3
	retryAfter    = 30 * time.Second
	framesPerFile = 8
)

const (
	stepLoad     = "1/6 load"
	stepCompose  = "2/6 compose"
	stepWrite    = "3/6 write"
	stepNowcast  = "4/6 nowcast"
	stepForecast = "5/6 forecast"
	stepArchive  = "6/6 archive"
	stepDone     = "done"
	stepHistory  = "history"
)

func logRun(run, step, msg string) {
	log.Print(strings.TrimRight(fmt.Sprintf("%s %-12s %s", run, step, msg), " "))
}

type progress struct {
	r     *region
	time  time.Time
	start time.Time
	step  string
}

func (p *progress) to(step, msg string) {
	p.step = step
	p.r.say(p.time, step, "%s", msg)
}

type composite struct {
	time         time.Time
	dbz          []float32
	packed       []byte
	source       []float32
	packedSource []byte
}

type region struct {
	*Region
	dir     string
	label   string
	files   *sync.RWMutex
	changed func(done *progress)

	grid      *Grid
	out       *output
	fills     []*nowcast.Mapping
	fillGrids []*Grid
	mapping   sync.Mutex
	owed      *composite
	retryAt   time.Time
	recent    []*composite
	motion    *nowcast.Motion
}

var (
	forecastSlots = make(chan struct{}, 2)
	partSlots     = make(chan struct{}, 3)
	historySlots  = make(chan struct{}, 8)
	historyWrites = make(chan struct{}, 1)
)

const keep = nowcast.HistoryFrames

func (r *region) at(t time.Time) string { return r.label + " " + t.Format("15:04") }

func (r *region) say(t time.Time, step, format string, args ...any) {
	logRun(r.at(t), step, fmt.Sprintf(format, args...))
}

func (r *region) newest() time.Time {
	if len(r.recent) == 0 {
		return time.Time{}
	}
	return r.recent[len(r.recent)-1].time
}

func (r *region) poll(ctx context.Context, now time.Time) (bool, error) {
	newest := r.newest()
	for t := now.Truncate(Step); t.After(newest) && now.Sub(t) < lookBack; t = t.Add(-Step) {
		start := time.Now()
		f, err := r.Source.Frame(ctx, t)
		if errors.Is(err, ErrNotPublished) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("%s %s: %w", r.Source.Name(), t.Format("15:04"), err)
		}
		p := &progress{r: r, time: f.Time, start: start}
		p.to(stepLoad, "")
		return true, r.work(ctx, f, p)
	}
	if c := r.owed; c != nil && time.Now().After(r.retryAt) {
		p := &progress{r: r, time: c.time, start: time.Now()}
		if err := r.forecast(ctx, c, p); err != nil {
			r.retryAt = time.Now().Add(retryAfter)
			r.say(c.time, p.step, "failed again, next try in %s: %v", retryAfter, err)
			return false, nil
		}
		r.owed = nil
		r.changed(p)
	}
	return false, nil
}

func (r *region) work(ctx context.Context, f *Frame, p *progress) error {
	if r.grid == nil || !r.grid.Same(f.Grid) {
		if r.grid != nil {
			r.say(f.Time, stepLoad, "the grid of %s has changed, the region starts over", r.Source.Name())
		}
		r.grid, r.out = f.Grid, nil
		r.fills, r.fillGrids = make([]*nowcast.Mapping, len(r.Fill)), make([]*Grid, len(r.Fill))
	}
	c := &composite{time: f.Time, source: f.DBZ}
	p.to(stepCompose, "")
	late := r.compose(ctx, c)
	cover, any := coverage(c.dbz, r.grid)
	if !any {
		return fmt.Errorf("%s %s: the composite has no coverage at all", r.Source.Name(), c.time.Format("15:04"))
	}
	starting := r.out == nil || !r.out.fits(cover)
	if starting {
		if r.out != nil {
			r.say(c.time, stepCompose, "the coverage has grown beyond the output grid, the region starts over")
			cover = cover.union(r.out.box)
		}
		if err := r.startOver(ctx, cover, c, p, strings.Join(late, ", ")); err != nil {
			return err
		}
	} else {
		p.to(stepWrite, strings.Join(late, ", "))
		if err := r.writeObserved(r.dir, c); err != nil {
			return err
		}
		r.changed(nil)
	}
	backfilled := starting
	if n := r.newest(); !n.IsZero() {
		t := n.Add(Step)
		if first := c.time.Add(-history); t.Before(first) {
			t = first
		}
		if t.Before(c.time) {
			backfilled = true
			p.to(stepHistory, "since "+t.Format("15:04"))
		}
		for ; t.Before(c.time); t = t.Add(Step) {
			if old := r.past(ctx, t, r.dir); old != nil {
				old.pack()
				r.recent = append(r.recent, old)
				r.recent = slices.Delete(r.recent, 0, max(len(r.recent)-keep, 0))
			}
		}
	}
	for _, old := range r.recent {
		if old.packedSource != nil {
			var err error
			old.source, err = decompress(make([]float32, r.grid.Cells()), old.packedSource)
			if err != nil {
				return err
			}
		}
		if old.source == nil {
			continue
		}
		if late := r.compose(ctx, old); len(late) == 0 {
			if err := r.writeObserved(r.dir, old); err != nil {
				return err
			}
		}
		old.pack()
	}
	r.recent = append(r.recent, c)
	for i := len(r.recent) - 1; i > 0; i-- {
		if !r.recent[i-1].time.Add(Step).Equal(r.recent[i].time) {
			r.recent = slices.Delete(r.recent, 0, i)
			break
		}
	}
	if len(r.recent) > keep {
		r.recent = slices.Delete(r.recent, 0, len(r.recent)-keep)
	}
	r.files.RLock()
	prune(r.dir, c.time)
	r.files.RUnlock()
	if backfilled {
		r.changed(nil)
	}

	if err := r.forecast(ctx, c, p); err != nil {
		r.owed, r.retryAt = c, time.Now().Add(retryAfter)
		r.say(c.time, p.step, "failed, next try in %s: %v", retryAfter, err)
		return nil
	}
	r.owed = nil
	r.changed(p)
	return nil
}

func ms(d time.Duration) time.Duration { return d.Round(10 * time.Millisecond) }

func (r *region) compose(ctx context.Context, c *composite) (late []string) {
	dbz := c.source
	if len(r.Fill) > 0 {
		dbz = make([]float32, len(c.source))
		copy(dbz, c.source)
	}
	for i, s := range r.Fill {
		f, behind := r.fill(ctx, s, c.time)
		if f == nil {
			late = append(late, s.Name()+" has no frame yet")
			continue
		}
		on := make([]float32, len(dbz))
		nowcast.Warp(f.DBZ, f.Grid.Nx, f.Grid.Ny, r.fillMapping(i, f.Grid), on)
		if behind > 0 {
			late = append(late, fmt.Sprintf("%s is %s behind", s.Name(), time.Duration(behind)*Step))
			if r.motion != nil {
				moved := make([]float32, len(dbz))
				r.motion.Move(on, r.grid.Nx, r.grid.Ny, behind, moved)
				on = moved
			}
		}
		merge(dbz, on)
	}
	Despeckle(dbz, r.grid.Nx, r.grid.Ny)
	c.dbz, c.packed = dbz, nil
	if len(late) == 0 {
		c.source, c.packedSource = nil, nil
	}
	return late
}

func (r *region) fill(ctx context.Context, s Source, t time.Time) (*Frame, int) {
	for behind := range fillBehind {
		f, err := s.Frame(ctx, t.Add(-time.Duration(behind)*Step))
		if err == nil {
			return f, behind
		}
		if !errors.Is(err, ErrNotPublished) {
			r.say(t, stepCompose, "%s: %v", s.Name(), err)
			return nil, 0
		}
	}
	return nil, 0
}

func (r *region) writeObserved(dir string, c *composite) error {
	w, err := create(dir, observed, c.time, 0, r.Source.Name(), r.Name, &r.out.grid, r.series(reflectivity)...)
	if err != nil {
		return err
	}
	values := c.dbz
	if !r.out.whole || r.Rim > 0 {
		values = make([]float32, r.out.grid.Cells())
		if r.out.whole {
			copy(values, c.dbz)
		} else {
			nowcast.Warp(c.dbz, r.grid.Nx, r.grid.Ny, r.out.Mapping, values)
		}
	}
	err = w.add(reflectivity, c.time, values)
	if err == nil {
		err = r.writeWeight(w, c.time, values)
	}
	if err != nil {
		w.abort()
		return err
	}
	if err := w.finish(); err != nil {
		return err
	}
	r.files.RLock()
	defer r.files.RUnlock()
	return w.place()
}

func (r *region) series(of ...encoder.SeriesSpec) []encoder.SeriesSpec {
	if r.Rim > 0 {
		of = append(of, weight)
	}
	return of
}

func (r *region) writeWeight(w *writer, t time.Time, values []float32) error {
	if r.Rim <= 0 {
		return nil
	}
	g := w.grid
	cells := max(int(r.Rim*1000/(g.DY*degree)), 1)
	return w.add(weight, t, rim(values, g.Nx, g.Ny, cells))
}

func (r *region) writeMotion(c *composite) error {
	if len(r.recent) < 2 {
		return nil
	}
	d := r.out.motion
	u, v := make([]float32, d.grid.Cells()), make([]float32, d.grid.Cells())
	write := func(kind string, leads ...int) (*writer, error) {
		first := time.Duration(leads[0]) * Step
		w, err := create(r.dir, kind, c.time, first, r.Source.Name(), r.Name, &d.grid, r.series(motionU, motionV)...)
		if err != nil {
			return nil, err
		}
		for _, lead := range leads {
			t := c.time.Add(time.Duration(lead) * Step)
			d.read(r.motion.Flow(lead), c.dbz, r.grid, u, v)
			err = cmp.Or(w.add(motionU, t, u), w.add(motionV, t, v), r.writeWeight(w, t, u))
			if err != nil {
				w.abort()
				return nil, err
			}
		}
		return w, w.finish()
	}
	leads := make([]int, horizon/Step)
	for i := range leads {
		leads[i] = i + 1
	}
	now, err := write(observedMotion, 0)
	if err != nil {
		return err
	}
	ahead, err := write(forecastMotion, leads...)
	if err != nil {
		now.abort()
		return err
	}
	r.files.RLock()
	defer r.files.RUnlock()
	return cmp.Or(now.place(), ahead.place())
}

func (r *region) forecast(ctx context.Context, c *composite, p *progress) (err error) {
	if len(forecastSlots) == cap(forecastSlots) {
		p.to("waiting", "forecast slot")
		c.pack()
	}
	select {
	case forecastSlots <- struct{}{}:
		defer func() { <-forecastSlots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	p.to(stepNowcast, "")
	if err := c.restore(r.grid.Cells()); err != nil {
		return err
	}

	n, err := r.nowcast()
	if err != nil {
		return err
	}
	defer n.Close()
	count := int(horizon / Step)
	p.to(stepForecast, "")
	if err := r.writeMotion(c); err != nil {
		return err
	}
	c.pack()

	files := make([]*writer, (count+framesPerFile-1)/framesPerFile)
	errs := make([]error, len(files))
	var wg sync.WaitGroup
	for k := range files {
		wg.Go(func() {
			select {
			case partSlots <- struct{}{}:
				defer func() { <-partSlots }()
			case <-ctx.Done():
				errs[k] = ctx.Err()
				return
			}
			first := k*framesPerFile + 1
			files[k], errs[k] = r.writePart(ctx, n, c.time, first, min(first+framesPerFile-1, count))
		})
	}
	wg.Wait()
	for _, e := range errs {
		if e != nil {
			for _, w := range files {
				if w != nil {
					os.Remove(w.tmp)
				}
			}
			return e
		}
	}
	r.files.RLock()
	defer r.files.RUnlock()
	for _, w := range files {
		if err = w.place(); err != nil {
			break
		}
	}
	if err != nil {
		for _, w := range files {
			os.Remove(w.path)
			os.Remove(w.tmp)
		}
		return err
	}
	prune(r.dir, c.time)
	p.to(stepArchive, "")
	return nil
}

func (r *region) writePart(ctx context.Context, n *nowcast.Nowcast, at time.Time, first, last int) (*writer, error) {
	w, err := create(r.dir, forecast, at, time.Duration(first)*Step, r.Source.Name(), r.Name, &r.out.grid, r.series(reflectivity)...)
	if err != nil {
		return nil, err
	}
	values := make([]float32, r.out.grid.Cells())
	for lead := first; lead <= last; lead++ {
		if err := ctx.Err(); err != nil {
			w.abort()
			return nil, err
		}
		t := at.Add(time.Duration(lead) * Step)
		n.Lead(lead, r.out.Mapping, values)
		if err = w.add(reflectivity, t, values); err == nil {
			err = r.writeWeight(w, t, values)
		}
		if err != nil {
			w.abort()
			return nil, err
		}
	}
	if err := w.finish(); err != nil {
		return nil, err
	}
	return w, nil
}

func (r *region) nowcast() (*nowcast.Nowcast, error) {
	last := len(r.recent) - 1
	for _, f := range r.recent[:last] {
		f.pack()
	}
	var buf []float32
	past := func(back int) ([]float32, error) {
		c := r.recent[last-back]
		if c.dbz != nil {
			return c.dbz, nil
		}
		if buf == nil {
			buf = make([]float32, r.grid.Cells())
		}
		return decompress(buf, c.packed)
	}
	cellKM := r.grid.DY / 1000
	if r.grid.Proj == nil {
		cellKM = r.grid.DY * degree / 1000
	}
	n, err := nowcast.New(r.recent[last].dbz, last, past, r.grid.Nx, r.grid.Ny, cellKM, int(horizon/Step), r.motion)
	if err != nil {
		return nil, err
	}
	r.motion = n.Motion()
	return n, nil
}

func (r *region) startOver(ctx context.Context, cover box, current *composite, p *progress, late string) (err error) {
	newest := current.time
	r.out = outputFor(r.grid, cover)
	g := &r.out.grid

	r.recent, r.motion, r.owed = nil, nil, nil

	defer func() {
		if err != nil {
			r.out = nil
		}
	}()
	have := map[time.Time]bool{}
	obs := list(r.dir, observed)
	dir := r.dir
	if len(obs) > 0 {
		if same, err := onGrid(obs[len(obs)-1].path, &r.out.grid); err != nil || !same {
			dir = r.dir + ".new"
			if err := os.RemoveAll(dir); err != nil {
				return err
			}
			defer os.RemoveAll(dir)
		} else {
			for _, f := range obs {
				have[f.time] = true
			}
		}
	}

	p.to(stepWrite, late)
	if err := r.writeObserved(dir, current); err != nil {
		return err
	}
	if r.dir == dir {
		r.changed(nil)
	}
	current.pack()
	p.to(stepHistory, fmt.Sprintf("last %s on %d x %d cells", history, g.Nx, g.Ny))
	var mu sync.Mutex
	var loaded []*composite
	var times []time.Time
	for t := newest.Add(-history); t.Before(newest); t = t.Add(Step) {
		if !have[t] || newest.Sub(t) < keep*Step {
			times = append(times, t)
		}
	}
	var wg sync.WaitGroup
	for _, t := range times {
		wg.Go(func() {
			select {
			case historySlots <- struct{}{}:
				defer func() { <-historySlots }()
			case <-ctx.Done():
				return
			}
			target := dir
			if have[t] && len(r.Fill) == 0 {
				target = ""
			}
			c := r.past(ctx, t, target)
			if c != nil && newest.Sub(t) < keep*Step {
				c.pack()
				mu.Lock()
				loaded = append(loaded, c)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	if dir != r.dir {
		r.files.RLock()
		defer r.files.RUnlock()
		for _, k := range kinds {
			for _, kind := range [...]string{k.observed, k.forecast} {
				for _, f := range list(r.dir, kind) {
					if err := os.Remove(f.path); err != nil {
						return err
					}
				}
			}
		}
		for _, f := range list(dir, observed) {
			if err := os.Rename(f.path, filepath.Join(r.dir, filepath.Base(f.path))); err != nil {
				return err
			}
		}
	}
	for t := newest.Add(-Step); ; t = t.Add(-Step) {
		i := slices.IndexFunc(loaded, func(c *composite) bool { return c.time.Equal(t) })
		if i < 0 {
			break
		}
		r.recent = append([]*composite{loaded[i]}, r.recent...)
	}
	return nil
}

func (r *region) past(ctx context.Context, t time.Time, dir string) *composite {
	f, err := r.Source.Frame(ctx, t)
	if err != nil {
		if !errors.Is(err, ErrNotPublished) && ctx.Err() == nil {
			r.say(t, stepHistory, "%s: %v", r.Source.Name(), err)
		}
		return nil
	}
	if !f.Grid.Same(r.grid) {
		return nil
	}
	dbz := f.DBZ
	for i, s := range r.Fill {
		f, err := s.Frame(ctx, t)
		if err != nil {
			continue
		}
		on := make([]float32, len(dbz))
		nowcast.Warp(f.DBZ, f.Grid.Nx, f.Grid.Ny, r.fillMapping(i, f.Grid), on)
		merge(dbz, on)
	}
	Despeckle(dbz, r.grid.Nx, r.grid.Ny)
	c := &composite{time: t, dbz: dbz}
	if dir == "" {
		return c
	}
	select {
	case historyWrites <- struct{}{}:
		defer func() { <-historyWrites }()
	case <-ctx.Done():
		return nil
	}
	if err := r.writeObserved(dir, c); err != nil {
		r.say(t, stepHistory, "%v", err)
		return nil
	}
	return c
}

func (r *region) fillMapping(i int, g *Grid) *nowcast.Mapping {
	r.mapping.Lock()
	defer r.mapping.Unlock()
	if r.fills[i] == nil || !r.fillGrids[i].Same(g) {
		r.fills[i], r.fillGrids[i] = place(g, r.grid), g
	}
	return r.fills[i]
}
