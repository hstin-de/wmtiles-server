package bench

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/radar"
	"github.com/hstin-de/wmtiles-server/internal/radar/nowcast"
)

var levels = [3]float32{20, 30, 40}

type Score struct {
	Hit      [3]int64 `json:"hit"`
	Forecast [3]int64 `json:"forecast"`
	Observed [3]int64 `json:"observed"`
	Wet      int64    `json:"wet"`
	Off      float64  `json:"off"`
}

func (s *Score) add(forecast, observed float32) {
	for i, l := range levels {
		f, o := forecast >= l, observed >= l
		if f {
			s.Forecast[i]++
		}
		if o {
			s.Observed[i]++
		}
		if f && o {
			s.Hit[i]++
		}
	}
	if forecast >= nowcast.Threshold || observed >= nowcast.Threshold {
		s.Wet++
		d := float64(forecast - observed)
		s.Off += max(d, -d)
	}
}

func (s *Score) merge(o *Score) {
	for i := range levels {
		s.Hit[i] += o.Hit[i]
		s.Forecast[i] += o.Forecast[i]
		s.Observed[i] += o.Observed[i]
	}
	s.Wet += o.Wet
	s.Off += o.Off
}

type result struct {
	Start   time.Time         `json:"start"`
	Lead    int               `json:"lead"`
	Cells   int64             `json:"cells"`
	HXCells int64             `json:"hxCells"`
	Scores  map[string]*Score `json:"scores"`
}

func compareProducts(wnTruth, wnStart, ourWN, theirWN, hxTruth, hxStart, ourHX []float32) *result {
	wnCells, wn := scoreFields(wnTruth, ourWN, theirWN, wnStart)
	hxCells, hx := scoreFields(hxTruth, ourHX, hxStart)
	return &result{Cells: wnCells, HXCells: hxCells, Scores: map[string]*Score{
		ours: &wn[0], dwd: &wn[1], persistence: &wn[2],
		live: &hx[0], liveStill: &hx[1],
	}}
}

func scoreFields(truth []float32, fields ...[]float32) (int64, []Score) {
	var cells int64
	scores := make([]Score, len(fields))
cell:
	for i, o := range truth {
		if o != o {
			continue
		}
		for _, f := range fields {
			if f[i] != f[i] {
				continue cell
			}
		}
		cells++
		for j, f := range fields {
			scores[j].add(f[i], o)
		}
	}
	return cells, scores
}

type forecastKey struct {
	start time.Time
	lead  int
}

type hour struct {
	cells    [leads]int64
	starts   [leads]int
	scores   [leads]map[string]*Score
	won      [3]float64
	compared [3]int64
}

type results struct {
	dir string

	mu                 sync.Mutex
	hours              map[time.Time]*hour
	starts             map[time.Time][]map[string]*Score
	seen               map[forecastKey]bool
	observed           time.Time
	summary, summaryGz []byte
}

const startsShown = 24 * time.Hour

func loadResults(dir string) (*results, error) {
	r := &results{dir: dir, hours: map[time.Time]*hour{}, starts: map[time.Time][]map[string]*Score{}, seen: map[forecastKey]bool{}}
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	for _, path := range files {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var line result
			if json.Unmarshal(sc.Bytes(), &line) == nil {
				r.count(line)
			}
		}
		f.Close()
		if err := sc.Err(); err != nil {
			return nil, err
		}
	}
	r.forget()
	r.summarize()
	return r, nil
}

func (r *results) count(line result) {
	key := forecastKey{line.Start, line.Lead}
	if r.seen[key] || line.Lead < 5 || line.Lead > 5*leads {
		return
	}
	r.seen[key] = true
	if v := line.Start.Add(time.Duration(line.Lead) * time.Minute); v.After(r.observed) {
		r.observed = v
	}
	at := line.Start.Truncate(time.Hour)
	h := r.hours[at]
	if h == nil {
		h = &hour{}
		r.hours[at] = h
	}
	k := line.Lead/5 - 1
	if o, d := line.Scores[ours], line.Scores[dwd]; o != nil && d != nil {
		oc, dc := shown(o, minArea).CSI, shown(d, minArea).CSI
		for i := range levels {
			if oc[i] == nil || dc[i] == nil {
				continue
			}
			h.compared[i]++
			switch {
			case *oc[i] > *dc[i]:
				h.won[i]++
			case *oc[i] == *dc[i]:
				h.won[i] += 0.5
			}
		}
	}
	h.cells[k] += line.Cells
	h.starts[k]++
	if h.scores[k] == nil {
		h.scores[k] = map[string]*Score{}
	}
	for name, s := range line.Scores {
		if h.scores[k][name] == nil {
			h.scores[k][name] = &Score{}
		}
		h.scores[k][name].merge(s)
	}
	if m := slices.Index(mapLeads, line.Lead); m >= 0 {
		st := r.starts[line.Start]
		if st == nil {
			st = make([]map[string]*Score, len(mapLeads))
			r.starts[line.Start] = st
		}
		st[m] = line.Scores
	}
}

func (r *results) forget() {
	for key := range r.seen {
		if key.start.Before(r.observed.Add(-catchUp - leads*radar.Step)) {
			delete(r.seen, key)
		}
	}
	for at := range r.starts {
		if at.Before(r.observed.Add(-startsShown - leads*radar.Step)) {
			delete(r.starts, at)
		}
	}
}

func (r *results) add(t time.Time, lines []result) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out = map[string]*bytes.Buffer{}
	for _, line := range lines {
		if r.seen[forecastKey{line.Start, line.Lead}] {
			continue
		}
		b, err := json.Marshal(line)
		if err != nil {
			return err
		}
		day := line.Start.Format("2006-01-02")
		if out[day] == nil {
			out[day] = &bytes.Buffer{}
		}
		out[day].Write(append(b, '\n'))
		r.count(line)
	}
	for day, buf := range out {
		f, err := os.OpenFile(filepath.Join(r.dir, day+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		_, err = f.Write(buf.Bytes())
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	if t.After(r.observed) {
		r.observed = t
	}
	r.forget()
	r.summarize()
	return nil
}

type summary struct {
	Updated  time.Time  `json:"updated"`
	Observed time.Time  `json:"observed"`
	Levels   [3]float32 `json:"levels"`
	Windows  []window   `json:"windows"`
	MapLeads []int      `json:"mapLeads"`
	Hours    []point    `json:"hours"`
	Starts   []point    `json:"starts"`
}

type window struct {
	Name     string      `json:"name"`
	From     time.Time   `json:"from"`
	Starts   int         `json:"starts"`
	Won      [3]*float64 `json:"won"`
	Compared [3]int64    `json:"compared"`
	Leads    []leadScore `json:"leads"`
}

type leadScore struct {
	Lead   int                   `json:"lead"`
	Rain   [3]*float64           `json:"rain"`
	Scores map[string]scoreShown `json:"scores"`
}

type scoreShown struct {
	CSI   [3]*float64 `json:"csi"`
	Bias  [3]*float64 `json:"bias"`
	Error *float64    `json:"error"`
}

type point struct {
	At  time.Time                `json:"at"`
	CSI map[string][][3]*float64 `json:"csi"`
}

func csiOf(scores []map[string]*Score) map[string][][3]*float64 {
	out := map[string][][3]*float64{}
	for _, name := range []string{ours, dwd, persistence} {
		row := make([][3]*float64, len(mapLeads))
		for m, at := range scores {
			if s := at[name]; s != nil {
				row[m] = shown(s, minArea).CSI
				for i, v := range row[m] {
					if v != nil {
						r := math.Round(*v*1000) / 1000
						row[m][i] = &r
					}
				}
			}
		}
		out[name] = row
	}
	return out
}

const minArea = 500

func ratio(a, b float64) *float64 {
	if b == 0 {
		return nil
	}
	v := a / b
	return &v
}

func shown(s *Score, minimum int64) scoreShown {
	var out scoreShown
	for i := range levels {
		either := s.Forecast[i] + s.Observed[i] - s.Hit[i]
		if either >= minimum {
			out.CSI[i] = ratio(float64(s.Hit[i]), float64(either))
		}
		if s.Observed[i] >= minimum {
			out.Bias[i] = ratio(float64(s.Forecast[i]), float64(s.Observed[i]))
		}
	}
	out.Error = ratio(s.Off, float64(s.Wet))
	return out
}

func (r *results) sum(from time.Time, k int) (cells int64, starts int, scores map[string]*Score) {
	scores = map[string]*Score{}
	for _, name := range variants {
		scores[name] = &Score{}
	}
	for at, h := range r.hours {
		if at.Before(from) || h.scores[k] == nil {
			continue
		}
		cells += h.cells[k]
		starts += h.starts[k]
		for name, s := range h.scores[k] {
			if scores[name] != nil {
				scores[name].merge(s)
			}
		}
	}
	return cells, starts, scores
}

func (r *results) summarize() {
	s := summary{Updated: time.Now().UTC(), Observed: r.observed, Levels: levels}
	first := r.observed
	for at := range r.hours {
		if at.Before(first) {
			first = at
		}
	}
	for _, w := range []struct {
		name string
		span time.Duration
	}{{"24 Stunden", 24 * time.Hour}, {"7 Tage", 7 * 24 * time.Hour}, {"30 Tage", 30 * 24 * time.Hour}, {"Gesamt", 0}} {
		from := first
		if w.span > 0 {
			from = r.observed.Add(-w.span).Truncate(time.Hour)
		}
		win := window{Name: w.name, From: from}
		var won [3]float64
		for at, h := range r.hours {
			if at.Before(from) {
				continue
			}
			for i := range levels {
				won[i] += h.won[i]
				win.Compared[i] += h.compared[i]
			}
		}
		for i := range levels {
			win.Won[i] = ratio(won[i], float64(win.Compared[i]))
		}
		for k := range leads {
			cells, starts, scores := r.sum(from, k)
			if k == 0 {
				win.Starts = starts
			}
			ls := leadScore{Lead: 5 * (k + 1), Scores: map[string]scoreShown{}}
			for i := range levels {
				ls.Rain[i] = ratio(float64(scores[persistence].Observed[i]), float64(cells))
			}
			for name, sc := range scores {
				ls.Scores[name] = shown(sc, 1)
			}
			win.Leads = append(win.Leads, ls)
		}
		s.Windows = append(s.Windows, win)
	}
	var hours []time.Time
	for at := range r.hours {
		if !at.Before(r.observed.Add(-7 * 24 * time.Hour)) {
			hours = append(hours, at)
		}
	}
	slices.SortFunc(hours, func(a, b time.Time) int { return a.Compare(b) })
	s.MapLeads = mapLeads
	for _, at := range hours {
		h := r.hours[at]
		scores := make([]map[string]*Score, len(mapLeads))
		for m, lead := range mapLeads {
			scores[m] = h.scores[lead/5-1]
		}
		s.Hours = append(s.Hours, point{At: at, CSI: csiOf(scores)})
	}
	var starts []time.Time
	for at := range r.starts {
		if !at.Before(r.observed.Add(-startsShown)) {
			starts = append(starts, at)
		}
	}
	slices.SortFunc(starts, func(a, b time.Time) int { return a.Compare(b) })
	for _, at := range starts {
		s.Starts = append(s.Starts, point{At: at, CSI: csiOf(r.starts[at])})
	}
	b, err := json.Marshal(s)
	if err != nil {
		return
	}
	var gz bytes.Buffer
	z := gzip.NewWriter(&gz)
	z.Write(b)
	if z.Close() == nil {
		r.summary, r.summaryGz = b, gz.Bytes()
	}
}

func (r *results) summaryJSON() (plain, gzipped []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.summary, r.summaryGz
}
