package places

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/hstin-de/wmtiles/encoder"
	"github.com/hstin-de/wmtiles/format"
)

const (
	heightNotice = "produced using Copernicus WorldDEM-90 © DLR e.V. 2010-2014 and © Airbus Defence and Space GmbH 2014-2018 provided under COPERNICUS by the European Union and ESA; all rights reserved"
	zoneNotice   = "time zones from timezone-boundary-builder " + zoneRelease + ", © OpenStreetMap contributors, ODbL 1.0"
)

func Build(ctx context.Context, dir, out string) error {
	tiles := filepath.Join(dir, "glo90")
	if err := fetch(ctx, tiles); err != nil {
		return err
	}
	names, zones, err := loadZones(ctx, dir)
	if err != nil {
		return err
	}
	enc, err := encoder.NewStreamingEncoder(encoder.Options{
		NoPointPlane: true,
		Series: []encoder.SeriesSpec{
			{ShortName: "elevation", Unit: "m", Precision: 5, Role: format.RoleStatic},
			{ShortName: "timezone", Precision: 1, Role: format.RoleStaticCode},
		},
		Metadata: map[string]any{"attribution": []string{heightNotice, zoneNotice}, "timezones": names},
	}, out+".tmp")
	if err != nil {
		return err
	}
	type job func() (encoder.RawGridSpec, []float32, error)
	var jobs []job
	for i := 0; i+1 < len(demRows); i++ {
		for west := -180; west < 180; west += 10 {
			jobs = append(jobs, func() (encoder.RawGridSpec, []float32, error) {
				return heights(tiles, demRows[i], demRows[i+1], west)
			})
		}
	}
	for south := -90; south < 90; south += 10 {
		for west := -180; west < 180; west += 10 {
			jobs = append(jobs, func() (encoder.RawGridSpec, []float32, error) {
				spec, vals := rasterize(zones, south, west)
				return spec, vals, nil
			})
		}
	}
	queue := make(chan job)
	var mu sync.Mutex
	var errs []error
	var wg sync.WaitGroup
	start, done := time.Now(), 0
	for range 4 {
		wg.Go(func() {
			for j := range queue {
				spec, vals, err := j()
				mu.Lock()
				switch {
				case err != nil:
					errs = append(errs, err)
				case vals != nil:
					if err := enc.EncodeRawGridBlock(spec, vals); err != nil {
						errs = append(errs, err)
					}
				}
				done++
				if done%50 == 0 || done == len(jobs) {
					log.Printf("places: %d of %d grids, %s", done, len(jobs), time.Since(start).Round(time.Second))
				}
				mu.Unlock()
			}
		})
	}
	for _, j := range jobs {
		if ctx.Err() != nil {
			break
		}
		queue <- j
	}
	close(queue)
	wg.Wait()
	if err := errors.Join(append(errs, ctx.Err())...); err != nil {
		os.Remove(out + ".tmp")
		return err
	}
	if err := enc.Finish(); err != nil {
		return err
	}
	return os.Rename(out+".tmp", out)
}
