package archive

import (
	"fmt"
	"log"
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/model"
	"github.com/hstin-de/wmtiles-server/internal/store"
	"github.com/hstin-de/wmtiles/encoder"
	"github.com/hstin-de/wmtiles/format"
	"github.com/hstin-de/wmtiles/reader"
)

type Archive struct {
	Name   string
	Models []*model.Model
	covers covers
}

func (a *Archive) Build(st *store.Store) error {
	start := time.Now()
	var files, missing []string
	for _, m := range a.Models {
		fs, err := runFiles(st, m.ID())
		if err != nil {
			return fmt.Errorf("%s: %w", m.ID(), err)
		}
		if len(fs) == 0 {
			missing = append(missing, m.ID())
		}
		files = append(files, fs...)
	}
	if len(files) == 0 {
		log.Printf("%s: no model has a run yet, the first archive is built when one is ingested", a.Name)
		return nil
	}
	if st.Published(a.Name, files) {
		log.Printf("%s: no new run, the published archive stays", a.Name)
		return nil
	}
	if len(missing) > 0 {
		log.Printf("%s: built without %s, which have no run yet", a.Name, strings.Join(missing, ", "))
	}

	built := start.UTC().Truncate(time.Second)
	tmp, err := st.TempPath(a.Name, built)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := encoder.Link(tmp, encoder.LinkOptions{ReferenceForecastTime: built, DropHidden: true}, files); err != nil {
		return fmt.Errorf("%s: link: %w", a.Name, err)
	}
	info, err := a.describe(tmp)
	if err != nil {
		return err
	}
	info.Built = built
	path, err := st.Publish(a.Name, tmp, info, files)
	if err != nil {
		return err
	}
	log.Printf("%s: %s, %d files linked, %s to %s, %.0f MiB, %s", a.Name, path, len(files),
		info.First.Format(time.RFC3339), info.Last.Format(time.RFC3339), float64(info.Size)/(1<<20),
		time.Since(start).Round(time.Second))
	return nil
}

func runFiles(st *store.Store, modelID string) ([]string, error) {
	runs, err := st.Runs(modelID)
	if err != nil {
		return nil, err
	}
	var files []string
	var last format.RawGridGeometry
	for i, r := range slices.Backward(runs) {
		take := r.Files[:1]
		if i == 0 {
			take = r.Files
		}
		for _, path := range take {
			g, err := gridOf(path)
			if err != nil {
				return nil, err
			}
			if len(files) > 0 && !sameGrid(&g, &last) {
				files = nil
			}
			last = g
			files = append(files, path)
		}
	}
	return files, nil
}

func sameGrid(a, b *format.RawGridGeometry) bool {
	return a.Nx == b.Nx && a.Ny == b.Ny && a.Lat0 == b.Lat0 && a.Lon0 == b.Lon0 && a.DX == b.DX && a.DY == b.DY
}

func gridOf(path string) (format.RawGridGeometry, error) {
	r, err := reader.Open(path)
	if err != nil {
		return format.RawGridGeometry{}, err
	}
	defer r.Close()
	grids := r.Grids()
	if len(grids) != 1 {
		return format.RawGridGeometry{}, fmt.Errorf("%s: a run has one grid, this file has %d", path, len(grids))
	}
	return grids[0].Geometry, nil
}

func (a *Archive) describe(path string) (store.Archive, error) {
	st, err := os.Stat(path)
	if err != nil {
		return store.Archive{}, err
	}
	r, err := reader.Open(path)
	if err != nil {
		return store.Archive{}, err
	}
	defer r.Close()
	at := func(k format.TimeKey) time.Time { return time.UnixMilli(k.UnixMs()).UTC() }
	for _, g := range r.Grids() {
		keys := r.GridTimeKeys(g.GridID)
		ds := r.Datasets(g.GridID)
		if len(keys) == 0 || len(ds) == 0 {
			continue
		}
		geo := &g.Geometry
		log.Printf("%s: %s on %d x %d cells of %.4g x %.4g degrees, %s to %s", a.Name, ds[0].Model,
			geo.Nx, geo.Ny, math.Abs(geo.DX), math.Abs(geo.DY),
			at(keys[0]).Format(time.RFC3339), at(keys[len(keys)-1]).Format(time.RFC3339))
	}
	keys := r.TimeKeys()
	if len(keys) == 0 {
		return store.Archive{}, fmt.Errorf("%s: the archive holds nothing", a.Name)
	}
	return store.Archive{Size: st.Size(), First: at(keys[0]), Last: at(keys[len(keys)-1])}, nil
}
