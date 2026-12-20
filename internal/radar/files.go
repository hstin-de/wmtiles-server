package radar

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hstin-de/wmtiles/encoder"
	"github.com/hstin-de/wmtiles/format"
	"github.com/hstin-de/wmtiles/reader"
)

var (
	reflectivity = encoder.SeriesSpec{ShortName: "reflectivity", Unit: "dBZ", Precision: 0.5}
	weight       = encoder.SeriesSpec{ShortName: "weight", Precision: 0.05, Role: format.RoleWeight}
	motionU      = encoder.SeriesSpec{ShortName: "motion_u", Unit: "km/h", Precision: 0.5}
	motionV      = encoder.SeriesSpec{ShortName: "motion_v", Unit: "km/h", Precision: 0.5}
)

const (
	stamp          = "2006-01-02T1504Z"
	archiveStamp   = "2006-01-02T150405Z"
	observed       = ".obs.wmt"
	forecast       = ".now.wmt"
	observedMotion = ".obs-motion.wmt"
	forecastMotion = ".now-motion.wmt"
)

var kinds = [...]struct{ forecast, observed string }{
	{forecast, observed},
	{forecastMotion, observedMotion},
}

type writer struct {
	enc       *encoder.StreamingEncoder
	grid      *Grid
	tmp, path string
}

func create(dir, kind string, t time.Time, lead time.Duration, provider, name string, grid *Grid, series ...encoder.SeriesSpec) (*writer, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, t.UTC().Format(stamp)+kind)
	opts := encoder.Options{
		Provider: provider, Model: name, Series: series,
		NoPointPlane: true,
	}
	if lead > 0 {
		path = filepath.Join(dir, fmt.Sprintf("%s+%03d%s", t.UTC().Format(stamp), int(lead/time.Minute), kind))
		opts.ReferenceForecastTime = t.UTC()
	}
	enc, err := encoder.NewStreamingEncoder(opts, path+".tmp")
	if err != nil {
		return nil, err
	}
	return &writer{enc: enc, grid: grid, tmp: path + ".tmp", path: path}, nil
}

func (w *writer) add(series encoder.SeriesSpec, t time.Time, values []float32) error {
	key, err := format.TimeKeyFromUnixMs(t.UnixMilli())
	if err != nil {
		return err
	}
	g := w.grid
	return w.enc.EncodeRawGridBlock(encoder.RawGridSpec{
		Series: series.ShortName, TimeKey: key, Precision: series.Precision,
		Nx: g.Nx, Ny: g.Ny, Lat0: g.Y0, Lon0: g.X0, DY: -g.DY, DX: g.DX,
	}, values)
}

func (w *writer) finish() error {
	if err := w.enc.Finish(); err != nil {
		os.Remove(w.tmp)
		return err
	}
	return nil
}

func (w *writer) place() error { return os.Rename(w.tmp, w.path) }

func (w *writer) abort() {
	w.enc.Close()
	os.Remove(w.tmp)
}

type frameFile struct {
	path string
	time time.Time
	lead int
}

func list(dir, kind string) []frameFile {
	entries, _ := os.ReadDir(dir)
	var files []frameFile
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), kind)
		if !ok {
			continue
		}
		f := frameFile{path: filepath.Join(dir, e.Name())}
		if at, lead, ok := strings.Cut(name, "+"); ok {
			name = at
			var err error
			if f.lead, err = strconv.Atoi(lead); err != nil {
				continue
			}
		}
		var err error
		if f.time, err = time.Parse(stamp, name); err != nil {
			continue
		}
		files = append(files, f)
	}
	slices.SortFunc(files, func(a, b frameFile) int {
		return cmp.Or(a.time.Compare(b.time), cmp.Compare(a.lead, b.lead))
	})
	return files
}

func linked(dir string) (files []string, newest time.Time) {
	obs := list(dir, observed)
	if len(obs) == 0 {
		return nil, time.Time{}
	}
	newest = obs[len(obs)-1].time
	for _, k := range kinds {
		if now := list(dir, k.forecast); len(now) > 0 && !now[len(now)-1].time.Before(newest.Add(-history)) {
			from := now[len(now)-1].time
			for _, f := range now {
				if f.time.Equal(from) {
					files = append(files, f.path)
				}
			}
		}
		for _, f := range list(dir, k.observed) {
			if !f.time.Before(newest.Add(-history)) {
				files = append(files, f.path)
			}
		}
	}
	return files, newest
}

func onGrid(path string, g *Grid) (bool, error) {
	r, err := reader.Open(path)
	if err != nil {
		return false, err
	}
	defer r.Close()
	grids := r.Grids()
	if len(grids) != 1 {
		return false, nil
	}
	geo := &grids[0].Geometry
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-6 }
	return int(geo.Nx) == g.Nx && int(geo.Ny) == g.Ny && near(geo.Lat0, g.Y0) && near(geo.Lon0, g.X0) &&
		near(geo.DX, g.DX) && near(geo.DY, -g.DY), nil
}

func prune(dir string, newest time.Time) {
	for _, k := range kinds {
		for _, f := range list(dir, k.observed) {
			if f.time.Before(newest.Add(-history)) {
				os.Remove(f.path)
			}
		}
		now := list(dir, k.forecast)
		for _, f := range now {
			if f.time.Before(now[len(now)-1].time) || f.time.Before(newest.Add(-history)) {
				os.Remove(f.path)
			}
		}
	}
}

func removeTemporary(dir string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

type Latest struct {
	File    string         `json:"file"`
	Built   time.Time      `json:"built"`
	Size    int64          `json:"size"`
	First   time.Time      `json:"first"`
	Last    time.Time      `json:"last"`
	Regions []LatestRegion `json:"regions"`
}

type LatestRegion struct {
	Name     string    `json:"name"`
	Observed time.Time `json:"observed"`
}

func publish(dir, tmp string, l Latest) (string, error) {
	l.File = l.Built.UTC().Format(archiveStamp) + ".wmt"
	path := filepath.Join(dir, l.File)
	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}
	body, err := json.MarshalIndent(l, "", " ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "latest.json.tmp"), body, 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(filepath.Join(dir, "latest.json.tmp"), filepath.Join(dir, "latest.json")); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var built []time.Time
	for _, e := range entries {
		if t, err := time.Parse(archiveStamp+".wmt", e.Name()); err == nil {
			built = append(built, t)
		}
	}
	disk := !inMemory(dir)
	for i := 0; i+1 < len(built); i++ {
		old := filepath.Join(dir, built[i].Format(archiveStamp)+".wmt")
		if l.Built.Sub(built[i+1]) > keepFor {
			os.Remove(old)
		} else if disk && i >= len(built)-3 {
			releaseCache(old)
		}
	}
	return path, nil
}

func tempArchive(dir string, built time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return filepath.Join(dir, fmt.Sprintf("%s.wmt.tmp", built.UTC().Format(archiveStamp))), nil
}
