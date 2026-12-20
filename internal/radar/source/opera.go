package source

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/fetch"
	"github.com/hstin-de/wmtiles-server/internal/radar"
)

func OPERA() radar.Source {
	c := fetch.New(0)
	c.HTTP.Timeout = timeout
	return &opera{client: c}
}

var operaBuckets = [...]string{
	"https://s3.r1.cloud.eumetsat.int/openradar-24h",
	"https://object-store.os-api.cci1.ecmwf.int/openradar-24h-backup",
}

type opera struct {
	client *fetch.Client
	last   atomic.Int32
}

func (*opera) Name() string { return "OPERA" }

func (s *opera) Frame(ctx context.Context, t time.Time) (*radar.Frame, error) {
	t = t.UTC()
	key := t.Format("/2006/01/02") + "/OPERA/COMP/OPERA@" + t.Format("20060102T1504") + "@0@DBZH.h5"
	first := int(s.last.Load())
	var failed error
	for i := range operaBuckets {
		b := (first + i) % len(operaBuckets)
		file, err := s.client.Get(ctx, operaBuckets[b]+key)
		if fetch.NotFound(err) {
			continue
		}
		if err != nil {
			failed = err
			continue
		}
		s.last.Store(int32(b))
		return decodeODIM(file, t)
	}
	if failed != nil {
		return nil, failed
	}
	return nil, radar.ErrNotPublished
}
