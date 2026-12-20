package sched

import (
	"context"
	"errors"
	"log"
	"os"
	"os/signal"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/archive"
	"github.com/hstin-de/wmtiles-server/internal/fetch"
	"github.com/hstin-de/wmtiles-server/internal/ingest"
	"github.com/hstin-de/wmtiles-server/internal/model"
	"github.com/hstin-de/wmtiles-server/internal/store"
)

const (
	dataDir    = "./data"
	fetchWait  = 90 * time.Minute
	parallel   = 4
	buildWait  = 20 * time.Minute
	buildQuiet = 90 * time.Second
	retryAfter = 10 * time.Minute
	pollEvery  = time.Minute
)

var keep = store.Keep{Runs: 2, Archives: 1}

type scheduler struct {
	archive  archive.Archive
	store    *store.Store
	client   *fetch.Client
	parallel int
}

func Run(name string, models []*model.Model) error {
	log.SetFlags(log.Ldate | log.Ltime | log.LUTC)
	if err := loadEnv(envFile); err != nil {
		return err
	}
	n, err := parallelRuns()
	if err != nil {
		return err
	}
	for _, m := range models {
		if err := m.Validate(); err != nil {
			return err
		}
	}
	st, err := store.Open(dataDir, keep)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s := scheduler{archive.Archive{Name: name, Models: models}, st, fetch.New(fetchWait), n}
	return s.loop(ctx)
}

func (s *scheduler) loop(ctx context.Context) error {
	names := []string{s.archive.Name}
	for _, m := range s.archive.Models {
		names = append(names, m.ID())
	}
	removed, err := s.store.Prune(names)
	if err != nil {
		return err
	}
	for _, dir := range removed {
		log.Printf("%s: removed %s, no model or archive has that name any more", s.archive.Name, dir)
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	log.Printf("%s: runs are ingested %d at a time", s.archive.Name, s.parallel)
	slots := newSlots(s.parallel)
	dirty := make(chan struct{}, 1)
	dirty <- struct{}{}
	wg.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-dirty:
				if !s.settle(ctx, slots) {
					return
				}
				if err := s.archive.Build(s.store); err != nil {
					log.Printf("%s: build failed: %v", s.archive.Name, err)
				}
			}
		}
	})
	for rank, m := range s.archive.Models {
		wg.Go(func() { s.watch(ctx, m, rank, slots, dirty) })
	}
	return nil
}

func (s *scheduler) settle(ctx context.Context, slots *slots) bool {
	late := time.After(buildWait)
	quiet := time.Now()
	for time.Since(quiet) < buildQuiet {
		select {
		case <-ctx.Done():
			return false
		case <-late:
			return true
		case <-time.After(time.Second):
		}
		if !slots.idle() {
			quiet = time.Now()
		}
	}
	return ctx.Err() == nil
}

var errOutdated = errors.New("a newer run is due")

func (s *scheduler) watch(ctx context.Context, m *model.Model, rank int, slots *slots, dirty chan struct{}) {
	var failedRun, failedAt time.Time
	for {
		now := time.Now()
		run := m.LatestRun(now)
		paused := run.Equal(failedRun) && time.Since(failedAt) <= retryAfter
		if covered, due := s.due(m, run, now); !paused && due {
			err := s.ingest(ctx, m, run, rank, slots, covered)
			switch {
			case ctx.Err() != nil:
			case errors.Is(err, errOutdated):
				continue
			case err != nil:
				log.Printf("%s %s: failed: %v", m.ID(), run.Format(time.RFC3339), err)
				failedRun, failedAt = run, time.Now()
			default:
				select {
				case dirty <- struct{}{}:
				default:
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pollEvery):
		}
	}
}

func (s *scheduler) due(m *model.Model, run, now time.Time) (map[string]int, bool) {
	covered, err := s.archive.Covered(s.store, m, run, now)
	if err != nil {
		log.Printf("%s: what the models before it cover: %v; a run is fetched whole", m.ID(), err)
		covered = nil
	}
	runs, err := s.store.Runs(m.ID())
	if err != nil {
		log.Printf("%s: %v", m.ID(), err)
		return covered, false
	}
	i := slices.IndexFunc(runs, func(r store.Run) bool { return r.Time.Equal(run) })
	if i < 0 {
		return covered, true
	}
	left, err := ingest.Covered(runs[i].Files[0])
	if err != nil {
		log.Printf("%s %s: %v", m.ID(), run.Format(time.RFC3339), err)
		return covered, false
	}
	for name, end := range left {
		if c, ok := covered[name]; !ok || c < end {
			log.Printf("%s %s: ingested again, it left out %s up to hour %d, which the models before it no longer answer",
				m.ID(), run.Format(time.RFC3339), name, end)
			return covered, true
		}
	}
	return covered, false
}

func (s *scheduler) ingest(ctx context.Context, m *model.Model, run time.Time, rank int, slots *slots, covered map[string]int) error {
	ctx, cancel := context.WithDeadline(ctx, m.Next(run).Add(m.Delay+s.client.Wait))
	defer cancel()
	held := false
	defer func() {
		if held {
			slots.give()
		}
	}()
	return ingest.Run(ctx, ingest.Options{Model: m, Run: run, Store: s.store, Client: s.client, Covered: covered, Begin: func(ctx context.Context) error {
		if !slots.take(ctx, rank) {
			return ctx.Err()
		}
		held = true
		if !m.LatestRun(time.Now()).Equal(run) {
			return errOutdated
		}
		log.Printf("%s %s: ingest starts", m.ID(), run.Format(time.RFC3339))
		return nil
	}})
}

type slots struct {
	mu      sync.Mutex
	all     int
	free    int
	waiting map[int]chan struct{}
}

func newSlots(n int) *slots { return &slots{all: n, free: n, waiting: map[int]chan struct{}{}} }

func (s *slots) idle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.free == s.all
}

func (s *slots) take(ctx context.Context, rank int) bool {
	s.mu.Lock()
	if s.free > 0 {
		s.free--
		s.mu.Unlock()
		return true
	}
	got := make(chan struct{})
	s.waiting[rank] = got
	s.mu.Unlock()
	select {
	case <-got:
		return true
	case <-ctx.Done():
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.waiting[rank] == got {
			delete(s.waiting, rank)
			return false
		}
		s.handOver()
		return false
	}
}

func (s *slots) give() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handOver()
}

func (s *slots) handOver() {
	first := -1
	for rank := range s.waiting {
		if first < 0 || rank < first {
			first = rank
		}
	}
	if first < 0 {
		s.free++
		return
	}
	close(s.waiting[first])
	delete(s.waiting, first)
}
