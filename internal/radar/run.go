package radar

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/hstin-de/wmtiles/encoder"
	"github.com/hstin-de/wmtiles/format"
	"github.com/hstin-de/wmtiles/reader"
)

const (
	dataDir   = "./data-radar"
	pollEvery = 4 * time.Second
	keepFor   = 5 * time.Minute
)

type Archive struct {
	Name    string
	Regions []*Region
}

func tuneMemory() func() {
	oldGC := debug.SetGCPercent(40)
	oldLimit := debug.SetMemoryLimit(-1)
	if os.Getenv("GOMEMLIMIT") == "" && oldLimit > 1536<<20 {
		debug.SetMemoryLimit(1536 << 20)
	}
	return func() { debug.SetGCPercent(oldGC); debug.SetMemoryLimit(oldLimit) }
}

func Run(archives []*Archive) error {
	log.SetFlags(log.Ldate | log.Ltime | log.LUTC)
	defer tuneMemory()()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	width := 0
	for _, ar := range archives {
		for _, r := range ar.Regions {
			width = max(width, len(ar.Name+"/"+r.Name))
		}
	}
	var all []*archive
	for _, ar := range archives {
		if ar.Name == "" || slices.ContainsFunc(all, func(o *archive) bool { return o.name == ar.Name }) {
			return fmt.Errorf("archive %q: every archive needs a name of its own", ar.Name)
		}
		a := &archive{name: ar.Name, dir: filepath.Join(dataDir, ar.Name), wake: make(chan struct{}, 1)}
		for _, r := range ar.Regions {
			if r.Name == "" || r.Source == nil {
				return fmt.Errorf("%s: a region needs a name and a source", ar.Name)
			}
			if slices.ContainsFunc(a.regions, func(o *region) bool { return o.ID() == r.ID() }) {
				return fmt.Errorf("%s: two regions are called %q", ar.Name, r.Name)
			}
			dir := filepath.Join(a.dir, r.ID())
			removeTemporary(dir)
			label := fmt.Sprintf("%-*s", width, ar.Name+"/"+r.Name)
			a.regions = append(a.regions, &region{Region: r, dir: dir, label: label, files: &a.files, changed: a.changed})
		}
		removeTemporary(a.dir)
		all = append(all, a)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	if !inMemory(dataDir) {
		log.Printf("%s is on a disk: the archives are rewritten every few seconds, mount a tmpfs there", dataDir)
	}

	idle := time.AfterFunc(Step, func() {
		if len(forecastSlots) == 0 && len(historySlots) == 0 {
			debug.FreeOSMemory()
		}
	})
	idle.Stop()
	defer idle.Stop()

	var wg sync.WaitGroup
	for _, a := range all {
		wg.Go(func() { a.run(ctx) })
		for _, r := range a.regions {
			wg.Go(func() { r.run(ctx, idle) })
		}
	}
	wg.Wait()
	return nil
}

func inMemory(dir string) bool {
	const tmpfs = 0x01021994
	var st syscall.Statfs_t
	return syscall.Statfs(dir, &st) == nil && st.Type == tmpfs
}

func (r *region) run(ctx context.Context, idle *time.Timer) {
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	var said string
	for {
		worked, err := r.poll(ctx, time.Now().UTC())
		if worked {
			idle.Reset(20 * time.Second)
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil && err.Error() != said {
			logRun(r.label+"      ", "failed", err.Error())
		}
		said = ""
		if err != nil {
			said = err.Error()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

type archive struct {
	name, dir string
	regions   []*region
	wake      chan struct{}
	files     sync.RWMutex
	last      []string
	doneMu    sync.Mutex
	done      []*progress
}

func (a *archive) changed(done *progress) {
	if done != nil {
		a.doneMu.Lock()
		a.done = append(a.done, done)
		a.doneMu.Unlock()
	}
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

func (a *archive) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.wake:
		}
		if err := a.build(); err != nil {
			log.Printf("%s: %v", a.name, err)
		}
	}
}

func (a *archive) build() (err error) {
	if wait := time.Until(a.builtAt().Add(time.Second)); wait > 0 {
		time.Sleep(wait)
	}
	a.files.Lock()
	unlock := sync.OnceFunc(a.files.Unlock)
	defer unlock()
	a.doneMu.Lock()
	done := a.done
	a.done = nil
	a.doneMu.Unlock()
	finish := func() {
		for _, p := range done {
			p.r.say(p.time, stepDone, "%s, %s after its time", ms(time.Since(p.start)), time.Since(p.time).Round(time.Second))
		}
	}
	var files []string
	l := Latest{}
	for _, r := range a.regions {
		fs, newest := linked(r.dir)
		if len(fs) == 0 {
			continue
		}
		files = append(files, fs...)
		l.Regions = append(l.Regions, LatestRegion{Name: r.Name, Observed: newest})
	}
	if len(files) == 0 {
		return nil
	}
	if len(done) == 0 && slices.Equal(files, a.last) {
		return nil
	}
	l.Built = time.Now().UTC().Truncate(time.Second)
	defer func() {
		if err != nil {
			a.doneMu.Lock()
			a.done = append(done, a.done...)
			a.doneMu.Unlock()
		}
	}()
	tmp, err := tempArchive(a.dir, l.Built)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := encoder.Link(tmp, encoder.LinkOptions{ReferenceForecastTime: l.Built}, files); err != nil {
		return fmt.Errorf("link: %w", err)
	}
	unlock()
	if err := describe(tmp, &l); err != nil {
		return err
	}
	if _, err = publish(a.dir, tmp, l); err != nil {
		return err
	}
	a.last = files
	finish()
	return nil
}

func (a *archive) builtAt() time.Time {
	entries, _ := os.ReadDir(a.dir)
	var newest time.Time
	for _, e := range entries {
		if t, err := time.Parse(archiveStamp+".wmt", e.Name()); err == nil && t.After(newest) {
			newest = t
		}
	}
	return newest
}

func describe(path string, l *Latest) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	r, err := reader.Open(path)
	if err != nil {
		return err
	}
	defer r.Close()
	keys := r.TimeKeys()
	if len(keys) == 0 {
		return fmt.Errorf("the archive holds nothing")
	}
	at := func(k format.TimeKey) time.Time { return time.UnixMilli(k.UnixMs()).UTC() }
	l.Size, l.First, l.Last = st.Size(), at(keys[0]), at(keys[len(keys)-1])
	return nil
}
