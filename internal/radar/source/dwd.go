package source

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/fetch"
	"github.com/hstin-de/wmtiles-server/internal/radar"
)

func DWD() radar.Source {
	c := fetch.New(0)
	c.HTTP.Timeout = timeout
	return &dwd{client: c}
}

type dwd struct{ client *fetch.Client }

func (*dwd) Name() string { return "DWD HX" }

func (s *dwd) Frame(ctx context.Context, t time.Time) (*radar.Frame, error) {
	file, err := s.client.Get(ctx, "https://opendata.dwd.de/weather/radar/composite/hx/composite_hx_"+t.UTC().Format("20060102_1504")+"-hd5")
	if fetch.NotFound(err) {
		return nil, radar.ErrNotPublished
	}
	if err != nil {
		return nil, err
	}
	return ReadHX(file, t)
}

func ReadHX(file []byte, t time.Time) (*radar.Frame, error) {
	return decodeODIM(file, t)
}

type WN struct{ client *fetch.Client }

func DWDNowcast() *WN {
	c := fetch.New(0)
	c.HTTP.Timeout = timeout
	return &WN{client: c}
}

func (s *WN) Get(ctx context.Context, t time.Time) ([]byte, error) {
	file, err := s.client.Get(ctx, "https://opendata.dwd.de/weather/radar/composite/wn/composite_wn_"+t.UTC().Format("20060102_1504")+".tar")
	if fetch.NotFound(err) {
		return nil, radar.ErrNotPublished
	}
	return file, err
}

func ReadWN(file []byte, t time.Time, lead time.Duration) (*radar.Frame, error) {
	name := fmt.Sprintf("composite_wn_%s_%03d-hd5", t.UTC().Format("20060102_1504"), int(lead.Minutes()))
	tr := tar.NewReader(bytes.NewReader(file))
	for {
		h, err := tr.Next()
		if err != nil {
			return nil, fmt.Errorf("%s is not in the tar file: %w", name, err)
		}
		if h.Name != name {
			continue
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		return decodeODIM(b, t.Add(lead))
	}
}
