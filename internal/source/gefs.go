package source

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/fetch"
	"github.com/hstin-de/wmtiles-server/internal/model"
)

func GEFS() model.Source { return gefs{} }

type gefs struct{}

func (gefs) ID() string       { return "gefs05" }
func (gefs) Provider() string { return "NOAA" }

func (gefs) url(run time.Time, member, step int) string {
	run = run.UTC()
	file := fmt.Sprintf("gep%02d", member)
	if member == 0 {
		file = "gec00"
	}
	return fmt.Sprintf("https://noaa-gefs-pds.s3.amazonaws.com/gefs.%s/%02d/atmos/pgrb2ap5/%s.t%02dz.pgrb2a.0p50.f%03d",
		run.Format("20060102"), run.Hour(), file, run.Hour(), step)
}

func (g gefs) Fetch(ctx context.Context, c *fetch.Client, run time.Time, step int, want []model.Field) (map[string][]byte, error) {
	byMember := map[int][]model.Field{}
	for _, w := range want {
		name, n, ok := strings.Cut(w.Name, "#")
		member, err := strconv.Atoi(n)
		if !ok || err != nil {
			return nil, fmt.Errorf("gefs: field %q names no member", w.Name)
		}
		w.Name = name
		byMember[member] = append(byMember[member], w)
	}
	out := map[string][]byte{}
	var mu sync.Mutex
	var first error
	var wg sync.WaitGroup
	for member, want := range byMember {
		wg.Go(func() {
			got, err := g.member(ctx, c, run, member, step, want)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				first = cmp.Or(first, err)
				return
			}
			for name, msg := range got {
				out[name+"#"+strconv.Itoa(member)] = msg
			}
		})
	}
	wg.Wait()
	return out, first
}

func (g gefs) member(ctx context.Context, c *fetch.Client, run time.Time, member, step int, want []model.Field) (map[string][]byte, error) {
	base := g.url(run, member, step)
	idx, err := c.Get(ctx, base+".idx")
	if err != nil {
		return nil, err
	}
	names, ranges, err := gfsPick(string(idx), want)
	if err != nil {
		return nil, fmt.Errorf("%s.idx: %w", base, err)
	}
	return getRanges(ctx, c, base, names, ranges)
}
