package ingest

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hstin-de/wmtiles/accum"
)

const (
	decodeAhead   = 4
	fetchBudget   = 1 << 30
	maxFetchAhead = 16
	decodeRetries = 4
	decodeRetryIn = 30 * time.Second
)

type clock struct {
	fetch, decode        atomic.Int64
	fetched              atomic.Int64
	starve, code, finish time.Duration
}

type fetched struct {
	msgs map[string][]byte
	err  error
}

type download struct {
	results []chan decoded
	slots   chan struct{}
	workers sync.WaitGroup
}

func (j *job) fetch(ctx context.Context, step int) fetched {
	want := j.wantAt(step)
	if len(want) == 0 {
		return fetched{msgs: map[string][]byte{}}
	}
	t0 := time.Now()
	msgs, err := j.Model.Source.Fetch(ctx, j.Client, j.Run, step, want)
	j.clock.fetch.Add(int64(time.Since(t0)))
	return fetched{msgs, err}
}

func (j *job) download(ctx context.Context, last fetched) *download {
	n := len(j.hours)
	dl := &download{results: make([]chan decoded, n), slots: make(chan struct{}, decodeAhead)}
	raw := make([]chan fetched, n)
	for i := range n {
		dl.results[i] = make(chan decoded, 1)
		raw[i] = make(chan fetched, 1)
	}

	var window, largest atomic.Int64
	window.Store(decodeAhead)
	grow := func(f fetched) fetched {
		var size int64
		for _, msg := range f.msgs {
			size += int64(len(msg))
		}
		j.clock.fetched.Add(size)
		if size > largest.Load() {
			largest.Store(size)
			window.Store(min(max(fetchBudget/size, decodeAhead), maxFetchAhead))
		}
		return f
	}
	fetchStep := func(step int) fetched { return grow(j.fetch(ctx, step)) }
	load := func(step int, f fetched) decoded {
		for try := 0; ; try++ {
			if try > 0 {
				f = fetchStep(step)
			}
			d := decoded{err: f.err}
			if f.err == nil {
				d = j.decodeStep(f.msgs)
			}
			var bad decodeError
			if d.err == nil || ctx.Err() != nil || try == decodeRetries || !errors.As(d.err, &bad) {
				return d
			}
			select {
			case <-ctx.Done():
			case <-time.After(decodeRetryIn):
			}
		}
	}

	taken := make(chan struct{}, n)
	dl.workers.Go(func() {
		open := 0
		for i, h := range j.hours {
			for int64(open) >= window.Load() {
				select {
				case <-taken:
					open--
				case <-ctx.Done():
					return
				}
			}
			open++
			if i == j.lastFetch {
				raw[i] <- grow(last)
				continue
			}
			dl.workers.Go(func() { raw[i] <- fetchStep(h) })
		}
	})
	dl.workers.Go(func() {
		for i, h := range j.hours {
			select {
			case dl.slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			dl.workers.Go(func() {
				var f fetched
				select {
				case f = <-raw[i]:
				case <-ctx.Done():
					f.err = ctx.Err()
				}
				taken <- struct{}{}
				dl.results[i] <- load(h, f)
			})
		}
	})
	return dl
}

type decoded struct {
	fields map[string]accum.Field
	grid   grid
	err    error
}

func (dl *download) next(ctx context.Context, i int) (decoded, error) {
	select {
	case d := <-dl.results[i]:
		<-dl.slots
		return d, d.err
	case <-ctx.Done():
		return decoded{}, ctx.Err()
	}
}
