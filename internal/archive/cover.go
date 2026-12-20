package archive

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/model"
	"github.com/hstin-de/wmtiles-server/internal/store"
	"github.com/hstin-de/wmtiles/format"
	"github.com/hstin-de/wmtiles/reader"
)

func (a *Archive) Covered(st *store.Store, m *model.Model, run, now time.Time) (map[string]int, error) {
	at := slices.Index(a.Models, m)
	if at < 0 {
		return nil, fmt.Errorf("%s is not in the archive %s", m.ID(), a.Name)
	}
	own, err := st.Runs(m.ID())
	if err != nil || len(own) == 0 {
		return nil, err
	}
	mine, err := a.covers.of(own[0].Files[0])
	if err != nil {
		return nil, err
	}
	steps := m.Steps(run)
	if len(steps) == 0 {
		return nil, fmt.Errorf("%s has no run at %s", m.ID(), run.Format(time.RFC3339))
	}
	head, last := m.Next(run), run.Add(time.Duration(steps[len(steps)-1])*time.Hour)

	full := map[string]map[time.Time]bool{}
	for _, e := range a.Models[:at] {
		runs, err := st.Runs(e.ID())
		if err != nil {
			return nil, err
		}
		if len(runs) == 0 {
			continue
		}
		until := reach(e, runs[0].Time, now)
		files, err := runFiles(st, e.ID())
		if err != nil {
			return nil, err
		}
		answers := map[string]map[time.Time]bool{}
		for _, path := range files {
			f, err := a.covers.of(path)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if !f.grid.Contains(&mine.grid) {
				continue
			}
			for name, hours := range f.full {
				if answers[name] == nil {
					answers[name] = map[time.Time]bool{}
				}
				for t, ok := range hours {
					answers[name][t] = ok
				}
			}
		}
		for name, hours := range answers {
			for t, ok := range hours {
				if ok && !t.After(until) {
					if full[name] == nil {
						full[name] = map[time.Time]bool{}
					}
					full[name][t] = true
				}
			}
		}
	}

	out := map[string]int{}
	for _, v := range m.Variables() {
		end := head
		for t := head.Add(time.Hour); !t.After(last) && full[v.Name][t]; t = t.Add(time.Hour) {
			end = t
		}
		if end.After(head) {
			out[v.Name] = int(end.Sub(run) / time.Hour)
		}
	}
	return out, nil
}

func reach(m *model.Model, newest, now time.Time) time.Time {
	end := func(r time.Time) time.Time {
		steps := m.Steps(r)
		return r.Add(time.Duration(steps[len(steps)-1]-model.RampHours) * time.Hour)
	}
	until := end(newest)
	for r := m.Next(newest); !r.Add(m.Delay).After(now.Add(24 * time.Hour)); r = m.Next(r) {
		if e := end(r); e.Before(until) {
			until = e
		}
	}
	return until
}

type fileCover struct {
	grid format.RawGridGeometry
	full map[string]map[time.Time]bool
}

type covers struct {
	mu    sync.Mutex
	files map[string]cachedCover
}

type cachedCover struct {
	mod  time.Time
	size int64
	fileCover
}

func (c *covers) of(path string) (fileCover, error) {
	info, err := os.Stat(path)
	if err != nil {
		return fileCover{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if f, ok := c.files[path]; ok && f.mod.Equal(info.ModTime()) && f.size == info.Size() {
		return f.fileCover, nil
	}
	f, err := readCover(path)
	if err != nil {
		return fileCover{}, err
	}
	if c.files == nil {
		c.files = map[string]cachedCover{}
	}
	for p := range c.files {
		if _, err := os.Stat(p); err != nil {
			delete(c.files, p)
		}
	}
	c.files[path] = cachedCover{info.ModTime(), info.Size(), f}
	return f, nil
}

func readCover(path string) (fileCover, error) {
	r, err := reader.Open(path)
	if err != nil {
		return fileCover{}, err
	}
	defer r.Close()
	grids := r.Grids()
	if len(grids) != 1 {
		return fileCover{}, fmt.Errorf("%s: a run has one grid, this file has %d", path, len(grids))
	}
	f := fileCover{grid: grids[0].Geometry, full: map[string]map[time.Time]bool{}}
	for _, s := range r.Snapshot.Series {
		if s.Role == format.RoleWeight || s.Role.Static() {
			continue
		}
		name := s.DisplayName()
		keys, err := r.SeriesTimeKeys(name)
		if err != nil {
			return fileCover{}, fmt.Errorf("%s: %s: %w", path, name, err)
		}
		f.full[name] = map[time.Time]bool{}
		for _, k := range keys {
			layers, err := r.Layers(name, k)
			if err != nil || len(layers) != 1 {
				return fileCover{}, fmt.Errorf("%s: %s at %d: %d layers, %v", path, name, k.UnixMs(), len(layers), err)
			}
			_, weighted := layers[0].Weight()
			f.full[name][time.UnixMilli(k.UnixMs()).UTC()] = layers[0].Complete() && !weighted
		}
	}
	return f, nil
}
