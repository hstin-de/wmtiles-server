package source

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/fetch"
	"github.com/hstin-de/wmtiles-server/internal/model"
)

func ItaliaMeteo() model.Source { return &italiaMeteo{fields: map[string]*gribWalk{}} }

type italiaMeteo struct {
	mu     sync.Mutex
	run    time.Time
	fields map[string]*gribWalk
}

func (*italiaMeteo) ID() string       { return "icon-2i" }
func (*italiaMeteo) Provider() string { return "ItaliaMeteo" }

func (*italiaMeteo) url(field string, run time.Time) string {
	name, level, _ := strings.Cut(field, "/")
	stamp := run.UTC().Format("2006010215")
	return fmt.Sprintf("https://meteohub.agenziaitaliameteo.it/nwp/ICON-2I_SURFACE_PRESSURE_LEVELS/%s/%s/ICON_2I_SURFACE_PRESSURE_LEVELS_%s_%s.grib",
		stamp, name, stamp, level)
}

func (s *italiaMeteo) walk(field string, run time.Time) *gribWalk {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.run.Equal(run) {
		s.run, s.fields = run, map[string]*gribWalk{}
	}
	w := s.fields[field]
	if w == nil {
		w = &gribWalk{url: s.url(field, run)}
		s.fields[field] = w
	}
	return w
}

func (s *italiaMeteo) Fetch(ctx context.Context, c *fetch.Client, run time.Time, step int, want []model.Field) (map[string][]byte, error) {
	out := map[string][]byte{}
	var mu sync.Mutex
	var first error
	var wg sync.WaitGroup
	for _, f := range want {
		wg.Go(func() {
			w := s.walk(f.Name, run)
			r, err := w.message(ctx, c, step)
			var parts [][]byte
			if err == nil {
				parts, err = c.GetRanges(ctx, w.url, []fetch.Range{r})
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				first = cmp.Or(first, fmt.Errorf("%s: %w", f.Name, err))
				return
			}
			out[f.Name] = parts[0]
		})
	}
	wg.Wait()
	return out, first
}

type gribWalk struct {
	url   string
	mu    sync.Mutex
	found []fetch.Range
}

func (w *gribWalk) message(ctx context.Context, c *fetch.Client, n int) (fetch.Range, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for len(w.found) <= n {
		off := int64(0)
		if k := len(w.found); k > 0 {
			off = w.found[k-1].Off + w.found[k-1].Len
		}
		head, err := c.GetRanges(ctx, w.url, []fetch.Range{{Off: off, Len: 16}})
		if err != nil {
			return fetch.Range{}, err
		}
		length, err := grib2Length(head[0])
		if err != nil {
			return fetch.Range{}, fmt.Errorf("%s at byte %d: %w", w.url, off, err)
		}
		w.found = append(w.found, fetch.Range{Off: off, Len: length})
	}
	return w.found[n], nil
}

func grib2Length(head []byte) (int64, error) {
	if len(head) < 16 || string(head[:4]) != "GRIB" {
		return 0, errors.New("no GRIB message starts here")
	}
	if head[7] != 2 {
		return 0, fmt.Errorf("GRIB edition %d, expected 2", head[7])
	}
	n := binary.BigEndian.Uint64(head[8:16])
	if n < 16 || n > 1<<32 {
		return 0, fmt.Errorf("a message of %d bytes", n)
	}
	return int64(n), nil
}
