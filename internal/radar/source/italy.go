package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/fetch"
	"github.com/hstin-de/wmtiles-server/internal/radar"
	"github.com/hstin-de/wmtiles-server/internal/radar/proj"
	"github.com/hstin-de/wmtiles-server/internal/radar/tiff"
)

func Italy() radar.Source {
	c := fetch.New(0)
	c.HTTP.Timeout = timeout
	return &italy{client: c}
}

const italyAPI = "https://radar-api.protezionecivile.it"

type italy struct {
	client *fetch.Client
	mu     sync.Mutex
	newest time.Time
	asked  time.Time
}

func (*italy) Name() string { return "Italy VMI" }

func (s *italy) Frame(ctx context.Context, t time.Time) (*radar.Frame, error) {
	newest, err := s.newestProduct(ctx)
	if err != nil {
		return nil, err
	}
	if t.After(newest) {
		return nil, radar.ErrNotPublished
	}

	ask, _ := json.Marshal(map[string]any{"productType": "VMI", "productDate": t.UnixMilli()})
	b, err := s.client.PostJSON(ctx, italyAPI+"/downloadProduct", ask)
	if err != nil {
		return nil, err
	}
	var where struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(b, &where); err != nil || where.URL == "" {
		return nil, errors.New(italyAPI + ": no download address in the answer")
	}
	file, err := s.client.Get(ctx, where.URL)
	if err != nil {
		return nil, err
	}
	img, err := tiff.Decode(file)
	if err != nil {
		return nil, err
	}
	return italyFrame(img, t)
}

func (s *italy) newestProduct(ctx context.Context) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.asked) < 3*time.Second {
		return s.newest, nil
	}
	b, err := s.client.Get(ctx, italyAPI+"/findLastProductByType?type=VMI")
	if err != nil {
		return time.Time{}, err
	}
	var last struct {
		LastProducts []struct {
			Time int64 `json:"time"`
		} `json:"lastProducts"`
	}
	if err := json.Unmarshal(b, &last); err != nil || len(last.LastProducts) == 0 {
		return time.Time{}, errors.New(italyAPI + ": no newest product in the answer")
	}
	s.newest, s.asked = time.UnixMilli(last.LastProducts[0].Time), time.Now()
	return s.newest, nil
}

const (
	geoProjection = 3075
	geoOriginLon  = 3080
	geoOriginLat  = 3081
	geoEasting    = 3082
	geoNorthing   = 3083
	geoScale      = 3092

	transverseMercator = 1
)

func italyFrame(img *tiff.Image, t time.Time) (*radar.Frame, error) {
	if img.Geo[geoProjection] != transverseMercator {
		return nil, fmt.Errorf("tiff: projection %g, not transverse Mercator", img.Geo[geoProjection])
	}
	lon0, ok1 := img.Geo[geoOriginLon]
	lat0, ok2 := img.Geo[geoOriginLat]
	if !ok1 || !ok2 {
		return nil, errors.New("tiff: no origin of the projection")
	}
	k0, ok := img.Geo[geoScale]
	if !ok {
		k0 = 1
	}
	const a, f = 6378137.0, 1 / 298.257223563
	g := &radar.Grid{
		Proj: proj.TransverseMercator(a, f, lat0, lon0, k0, img.Geo[geoEasting], img.Geo[geoNorthing]),
		Nx:   img.Nx, Ny: img.Ny, DX: img.DX, DY: img.DY,
		X0: img.West + img.DX/2, Y0: img.North - img.DY/2,
	}
	const outside = -9999
	dbz := img.Data
	nan := float32(math.NaN())
	for i, v := range dbz {
		if v == outside || v != v {
			dbz[i] = nan
		} else {
			dbz[i] = max(v, radar.NoEcho)
		}
	}
	return &radar.Frame{Time: t, Grid: g, DBZ: dbz}, nil
}
