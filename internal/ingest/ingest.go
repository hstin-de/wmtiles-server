package ingest

import (
	"context"
	"fmt"
	"log"
	"math"
	"os"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/area"
	"github.com/hstin-de/wmtiles-server/internal/fetch"
	"github.com/hstin-de/wmtiles-server/internal/model"
	"github.com/hstin-de/wmtiles-server/internal/solar"
	"github.com/hstin-de/wmtiles-server/internal/store"
	"github.com/hstin-de/wmtiles/accum"
	"github.com/hstin-de/wmtiles/encoder"
	"github.com/hstin-de/wmtiles/regrid"
)

var weight = model.Variable{Series: model.Series{Name: "weight", Precision: 1.0 / 256}}

type Options struct {
	Model   *model.Model
	Run     time.Time
	Store   *store.Store
	Client  *fetch.Client
	Begin   func(ctx context.Context) error
	Covered map[string]int
}

type job struct {
	Options
	name      string
	vars      []model.Variable
	derived   []model.Variable
	needed    map[string]bool
	kept      map[string]map[int][]float32
	keptMu    sync.Mutex
	inputs    map[string]model.Field
	fetchAt   map[int][]model.Field
	hours     []int
	lastFetch int
	headEnd   int
	cover     map[string]int
	native    *nativeGrid
	spatial   []float32
	inside    []bool
	ones      []float32
	cpu       chan struct{}
	clock     clock

	prev   map[string]accum.Field
	tracks map[string]*track
	open   *span
	suns   map[int][]float32
	sunMu  sync.Mutex
	grid   grid
	absent map[string]int
}

func Run(ctx context.Context, o Options) error {
	j, err := newJob(o)
	if err != nil {
		return err
	}
	end := j.hours[j.lastFetch]
	last := j.fetch(fetch.UntilDone(ctx), end)
	if last.err != nil {
		return fmt.Errorf("%s: step %d: %w", j.name, end, last.err)
	}
	if o.Begin != nil {
		if err := o.Begin(ctx); err != nil {
			return err
		}
	}
	began := time.Now()
	covered := 0
	for _, v := range j.vars {
		if j.cover[v.Name] > j.headEnd {
			covered++
		}
	}
	log.Printf("%s: fetching %d of %d steps, the models before it answer %d of %d series after the head",
		j.name, len(j.fetchAt), len(j.hours), covered, len(j.vars))
	if ns, ok := o.Model.Source.(model.NativeSource); ok {
		lat, lon, err := ns.Cells(ctx, o.Client, o.Run)
		if err != nil {
			return fmt.Errorf("%s: native grid: %w", j.name, err)
		}
		t, table := regrid.Derive(lat, lon)
		j.native = &nativeGrid{len(lat), t, table}
		log.Printf("%s: %d native cells on a regular grid of %d x %d, %.4f x %.4f degrees, %.0f %% of it covered",
			j.name, len(lat), t.Nx, t.Ny, t.DX, -t.DY, 100*table.Covered())
	}

	ctx, cancel := context.WithCancel(ctx)
	dl := j.download(ctx, last)
	defer func() {
		cancel()
		dl.workers.Wait()
	}()
	w, err := newWriter(o, j.vars)
	if err != nil {
		return err
	}
	parts, err := j.write(ctx, dl, w)
	if err != nil {
		w.abort()
		return fmt.Errorf("%s: %w", j.name, err)
	}
	if len(parts) == 0 || parts[0].Index != 0 {
		for _, p := range parts {
			os.Remove(p.Path)
		}
		return fmt.Errorf("%s: the provider has none of the fields", j.name)
	}
	if err := o.Store.AddRun(o.Model.ID(), o.Run, parts); err != nil {
		return err
	}

	sec := func(d time.Duration) float64 { return d.Seconds() }
	ck := &j.clock
	log.Printf("%s: %d hourly fields in %d files, %.0f s, of that %.0f s waiting for steps, %.0f s coding, %.0f s finishing files; workers spent %.0f s fetching %.0f MiB and %.0f s decoding",
		j.name, w.written.Load(), len(parts), sec(time.Since(began)), sec(ck.starve), sec(ck.code), sec(ck.finish),
		sec(time.Duration(ck.fetch.Load())), float64(ck.fetched.Load())/(1<<20), sec(time.Duration(ck.decode.Load())))
	for name, n := range j.absent {
		log.Printf("%s: %s has no source field at %d steps", j.name, name, n)
	}
	if n := w.dropped.Load(); n > 0 {
		log.Printf("%s: %d hourly fields dropped, a field came back after the file for its hours was finished", j.name, n)
	}
	return nil
}

func newJob(o Options) (*job, error) {
	m := o.Model
	j := &job{
		Options: o, name: m.ID() + " " + o.Run.UTC().Format("2006-01-02T15:04Z"),
		vars: m.Variables(), inputs: map[string]model.Field{},
		cpu:  make(chan struct{}, runtime.GOMAXPROCS(0)),
		prev: map[string]accum.Field{}, tracks: map[string]*track{}, suns: map[int][]float32{}, absent: map[string]int{},
	}
	j.hours = m.Steps(o.Run)
	if len(j.hours) == 0 {
		return nil, fmt.Errorf("%s: no steps", j.name)
	}
	j.needed, j.kept = map[string]bool{}, map[string]map[int][]float32{}
	for _, v := range j.vars {
		if v.Name == weight.Name {
			return nil, fmt.Errorf("%s: the name %s is taken by the weight of a run", m.ID(), weight.Name)
		}
		if v.Derive == nil && !v.Static {
			j.tracks[v.Name] = &track{}
		}
		if v.Derive != nil {
			j.derived = append(j.derived, v)
			for _, from := range slices.Concat(v.From, v.Optional) {
				j.needed[from.Name] = true
			}
		}
		for _, f := range v.ProviderFields() {
			had, ok := j.inputs[f.Name]
			if ok && had != f {
				return nil, fmt.Errorf("%s: field %s is used with two statistics", m.ID(), f.Name)
			}
			j.inputs[f.Name] = f
		}
	}

	j.headEnd = int(m.Next(o.Run).Sub(o.Run) / time.Hour)
	j.cover = map[string]int{}
	for _, v := range j.vars {
		j.cover[v.Name] = -1
		if c, ok := o.Covered[v.Name]; ok {
			j.cover[v.Name] = c
		}
	}
	for _, v := range j.derived {
		for _, from := range slices.Concat(v.From, v.Optional) {
			j.cover[from.Name] = min(j.cover[from.Name], j.cover[v.Name])
		}
	}
	j.fetchAt = map[int][]model.Field{}
	for i, h := range j.hours {
		seen := map[string]bool{}
		for _, v := range j.vars {
			if v.Derive != nil || v.Static && i > 0 || !v.Static && !j.fetches(v.Name, i) {
				continue
			}
			for _, f := range v.ProviderFields() {
				if seen[f.Name] || (h == 0 && f.Stat != model.Instant) {
					continue
				}
				seen[f.Name] = true
				j.fetchAt[h] = append(j.fetchAt[h], f)
			}
		}
		if len(j.fetchAt[h]) > 0 {
			j.lastFetch = i
		}
	}
	return j, nil
}

func (j *job) wantAt(step int) []model.Field { return j.fetchAt[step] }

func (j *job) writes(name string, hour int) bool { return hour <= j.headEnd || hour > j.cover[name] }

func (j *job) produces(name string, i int) bool {
	return i == 0 || j.hours[i-1] < j.headEnd || j.hours[i] > j.cover[name]
}

func (j *job) fetches(name string, i int) bool {
	for k := max(i-1, 0); k <= min(i+2, len(j.hours)-1); k++ {
		if j.produces(name, k) {
			return true
		}
	}
	return false
}

type span struct{ from, to int }

func (j *job) write(ctx context.Context, dl *download, w *writer) ([]encoder.Part, error) {
	for i, h := range j.hours {
		t0 := time.Now()
		d, err := dl.next(ctx, i)
		j.clock.starve += time.Since(t0)
		if err != nil {
			return nil, fmt.Errorf("step %d: %w", h, err)
		}
		if len(d.fields) == 0 {
			if err := j.close(i, nil, w); err != nil {
				return nil, fmt.Errorf("step %d: %w", h, err)
			}
			continue
		}
		if err := w.setGrid(d.grid); err != nil {
			return nil, fmt.Errorf("step %d: %w", h, err)
		}
		j.grid = d.grid
		if j.Model.Area != nil && j.inside == nil {
			if err := j.setArea(d.grid); err != nil {
				return nil, err
			}
		}
		before := 0
		if i > 0 {
			before = j.hours[i-1]
		}
		from := before + 1
		if i == 0 {
			from = h
		}
		if err := j.close(i, d.fields, w); err != nil {
			return nil, fmt.Errorf("step %d: %w", h, err)
		}
		j.open = &span{from, h}
		if (i+1)%10 == 0 || i == len(j.hours)-1 {
			log.Printf("%s: step %d of %d", j.name, i+1, len(j.hours))
		}
	}
	if err := j.close(len(j.hours), nil, w); err != nil {
		return nil, err
	}
	t0 := time.Now()
	parts, err := w.finish()
	j.clock.finish += time.Since(t0)
	return parts, err
}

func (j *job) close(i int, fields map[string]accum.Field, w *writer) error {
	t0 := time.Now()
	err := j.step(i, fields, w)
	if o := j.open; err == nil && o != nil {
		err = j.derive(o.from, o.to, j.grid, w)
		if err == nil {
			err = j.weights(o.from, o.to, j.grid, w)
		}
	}
	j.clock.code += time.Since(t0)
	if err != nil || j.open == nil {
		return err
	}
	t0 = time.Now()
	err = w.flush(j.open.to)
	j.clock.finish += time.Since(t0)
	j.open = nil
	j.dropSuns()
	return err
}

func (j *job) sun(hour int) []float32 {
	j.sunMu.Lock()
	defer j.sunMu.Unlock()
	if s, ok := j.suns[hour]; ok {
		return s
	}
	g := j.grid
	s := make([]float32, g.nx*g.ny)
	at := solar.HourBefore(j.Run.Add(time.Duration(hour) * time.Hour))
	for y := range g.ny {
		row := at.Row(g.lat0 + float64(y)*g.dy)
		for x := range g.nx {
			s[y*g.nx+x] = row.Terrestrial(g.lon0 + float64(x)*g.dx)
		}
	}
	j.suns[hour] = s
	return s
}

func (j *job) dropSuns() {
	j.sunMu.Lock()
	defer j.sunMu.Unlock()
	oldest := math.MaxInt
	for _, t := range j.tracks {
		for _, f := range []*stepField{t.a, t.b, t.c} {
			if f != nil {
				oldest = min(oldest, f.hour)
			}
		}
	}
	for hour := range j.suns {
		if hour <= oldest-24 {
			delete(j.suns, hour)
		}
	}
}

func (j *job) derive(from, to int, g grid, w *writer) error {
	defer func() { j.kept = map[string]map[int][]float32{} }()
	var wg sync.WaitGroup
	errs := make(chan error, len(j.derived)*(to-from+1))
	for _, v := range j.derived {
		for h := from; h <= to; h++ {
			if !j.writes(v.Name, h) {
				continue
			}
			args := make([][]float32, len(v.From), len(v.From)+len(v.Optional))
			missing := false
			for k, s := range v.From {
				args[k] = j.kept[s.Name][h]
				missing = missing || args[k] == nil
			}
			for _, s := range v.Optional {
				args = append(args, j.kept[s.Name][h])
			}
			if missing {
				continue
			}
			j.cpu <- struct{}{}
			wg.Go(func() {
				defer func() { <-j.cpu }()
				out := make([]float32, g.nx*g.ny)
				v.Derive(model.Place{
					Time: j.Run.Add(time.Duration(h) * time.Hour),
					Nx:   g.nx, Ny: g.ny, Lat0: g.lat0, Lon0: g.lon0, DX: g.dx, DY: g.dy,
				}, args, out)
				keep(out, j.inside)
				if err := w.write(v, h, out); err != nil {
					errs <- fmt.Errorf("%s: %w", v.Name, err)
				}
			})
		}
	}
	wg.Wait()
	select {
	case err := <-errs:
		return err
	default:
		return nil
	}
}

func (j *job) setArea(g grid) error {
	j.spatial = j.Model.Area.Weights(g.nx, g.ny, g.lat0, g.lon0, g.dx, g.dy)
	j.inside = make([]bool, len(j.spatial))
	n := 0
	for y := range g.ny {
		for x := range g.nx {
			if j.spatial[y*g.nx+x] == 0 {
				continue
			}
			n++
			for yy := max(y-1, 0); yy <= min(y+1, g.ny-1); yy++ {
				for xx := max(x-1, 0); xx <= min(x+1, g.nx-1); xx++ {
					j.inside[yy*g.nx+xx] = true
				}
			}
		}
	}
	if n == 0 {
		return fmt.Errorf("the area %s lies outside the grid", j.Model.Area)
	}
	log.Printf("%s: %.0f %% of the grid is in the area %s, the rest stays empty", j.name, 100*float64(n)/float64(len(j.spatial)), j.Model.Area)
	return nil
}

func keep(vals []float32, inside []bool) {
	if inside == nil {
		return
	}
	nan := float32(math.NaN())
	for i, in := range inside {
		if !in {
			vals[i] = nan
		}
	}
}

func ramp(h, last int) float32 {
	return float32(area.Smooth(float64(last+1-h) / (model.RampHours + 1)))
}

func (j *job) weights(from, to int, g grid, w *writer) error {
	last := j.hours[len(j.hours)-1]
	for h := from; h <= to; h++ {
		r := ramp(h, last)
		vals := j.spatial
		switch {
		case r < 1:
			vals = make([]float32, g.nx*g.ny)
			for i := range vals {
				vals[i] = r
				if j.spatial != nil {
					vals[i] *= j.spatial[i]
				}
			}
		case vals == nil:
			if j.ones == nil {
				j.ones = make([]float32, g.nx*g.ny)
				for i := range j.ones {
					j.ones[i] = 1
				}
			}
			vals = j.ones
		}
		if err := w.write(weight, h, vals); err != nil {
			return fmt.Errorf("%s: %w", weight.Name, err)
		}
	}
	return nil
}

func (j *job) static(v model.Variable, i int, in map[string][]float32, w *writer) error {
	if i != 0 {
		return nil
	}
	args := make([][]float32, len(v.Fields))
	for k, name := range v.Fields {
		if args[k] = in[name]; args[k] == nil {
			j.absent[v.Name]++
			return nil
		}
	}
	vals := make([]float32, len(args[0]))
	if v.Convert != nil {
		v.Convert(args, vals)
	} else {
		copy(vals, args[0])
	}
	keep(vals, j.inside)
	return w.write(v, 0, vals)
}

func (j *job) step(i int, fields map[string]accum.Field, w *writer) error {
	h := 0
	if i < len(j.hours) {
		h = j.hours[i]
	}
	in := map[string][]float32{}
	for name, f := range fields {
		inp := j.inputs[name]
		if inp.Stat != model.Sum && inp.Stat != model.Mean {
			in[name] = f.Values
			continue
		}
		var prev *accum.Field
		if p, ok := j.prev[name]; ok {
			prev = &p
		}
		part, err := perStep(inp, f, prev)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		in[name] = part
		j.prev[name] = f
	}

	var wg sync.WaitGroup
	errs := make(chan error, len(j.vars))
	for _, v := range j.vars {
		if v.Derive != nil {
			continue
		}
		if v.Static {
			if err := j.static(v, i, in, w); err != nil {
				return err
			}
			continue
		}
		var args [][]float32
		if fields != nil && j.fetches(v.Name, i) {
			args = make([][]float32, len(v.Fields))
			for k, name := range v.Fields {
				args[k] = in[name]
				if args[k] == nil {
					args = nil
					break
				}
			}
			if args == nil && h > 0 {
				j.absent[v.Name]++
			}
		}
		t := j.tracks[v.Name]
		if args == nil && t.c == nil {
			continue
		}
		j.cpu <- struct{}{}
		wg.Go(func() {
			defer func() { <-j.cpu }()
			var cur *stepField
			if args != nil {
				cur = &stepField{idx: i, hour: h, vals: make([]float32, len(args[0]))}
				if v.Convert != nil {
					v.Convert(args, cur.vals)
				} else {
					copy(cur.vals, args[0])
				}
				keep(cur.vals, j.inside)
			}
			stat := v.Stat
			if v.FromMean {
				stat = model.Mean
			}
			a, b, c := t.a, t.b, t.c
			if c != nil {
				t.a, t.b = b, c
				if b != nil && v.Curve != model.Smooth {
					t.a = &stepField{idx: b.idx, hour: b.hour}
				}
				if stat != model.Instant && v.Curve != model.Solar {
					t.b = &stepField{idx: c.idx, hour: c.hour}
				}
			}
			t.c = cur
			if c == nil || !j.produces(v.Name, c.idx) {
				return
			}
			before := 0
			if c.idx > 0 {
				before = j.hours[c.idx-1]
			}
			err := fill(v.Series, stat, before, a, b, c, cur, j.sun, func(hour int, vals []float32) error {
				if !j.writes(v.Name, hour) {
					return nil
				}
				if j.needed[v.Name] {
					j.keptMu.Lock()
					if j.kept[v.Name] == nil {
						j.kept[v.Name] = map[int][]float32{}
					}
					j.kept[v.Name][hour] = vals
					j.keptMu.Unlock()
				}
				return w.write(v, hour, vals)
			})
			if err != nil {
				errs <- fmt.Errorf("%s: %w", v.Name, err)
			}
		})
	}
	wg.Wait()
	select {
	case err := <-errs:
		return err
	default:
		return nil
	}
}
