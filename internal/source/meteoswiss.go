package source

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/fetch"
	"github.com/hstin-de/wmtiles-server/internal/model"
	"github.com/hstin-de/wmtiles/parser"
)

func MeteoSwiss(model string) model.Source { return meteoSwiss{model} }

type meteoSwiss struct{ model string }

func (s meteoSwiss) ID() string     { return "icon-" + s.model }
func (meteoSwiss) Provider() string { return "MeteoSwiss" }

const stacAPI = "https://data.geo.admin.ch/api/stac/v1"

func (s meteoSwiss) collection() string { return "ch.meteoschweiz.ogd-forecasting-icon-" + s.model }

func (s meteoSwiss) link(ctx context.Context, c *fetch.Client, field string, run time.Time, step int) (string, error) {
	query, err := json.Marshal(map[string]any{
		"collections":                 []string{s.collection()},
		"forecast:reference_datetime": run.UTC().Format("2006-01-02T15:04:05Z"),
		"forecast:variable":           field,
		"forecast:perturbed":          false,
		"forecast:horizon":            fmt.Sprintf("P0DT%02dH00M00S", step),
	})
	if err != nil {
		return "", err
	}
	b, err := c.PostJSON(ctx, stacAPI+"/search", query)
	if err != nil {
		return "", err
	}
	var found struct {
		Features []struct {
			Assets map[string]struct {
				Href string `json:"href"`
			} `json:"assets"`
		} `json:"features"`
	}
	if err := json.Unmarshal(b, &found); err != nil {
		return "", err
	}
	for _, f := range found.Features {
		for _, a := range f.Assets {
			return a.Href, nil
		}
	}
	return "", errNotThere
}

var errNotThere = errors.New("the search found no file")

func (s meteoSwiss) Fetch(ctx context.Context, c *fetch.Client, run time.Time, step int, want []model.Field) (map[string][]byte, error) {
	out := map[string][]byte{}
	var search []model.Field
	var consts map[string][]byte
	for _, f := range want {
		name, ok := strings.CutPrefix(f.Name, "constants/")
		if !ok {
			search = append(search, f)
			continue
		}
		if consts == nil {
			var err error
			if consts, err = s.constants(ctx, c); err != nil {
				return nil, err
			}
		}
		if msg, ok := consts[name]; ok {
			out[f.Name] = msg
		}
	}
	deadline := time.Now().Add(c.Wait)
	for {
		got, err := s.fetch(ctx, c, run, step, search)
		if err != nil || len(got) > 0 || len(search) == 0 {
			for name, msg := range got {
				out[name] = msg
			}
			return out, err
		}
		if time.Now().Add(c.Retry).After(deadline) {
			return nil, fmt.Errorf("%s %s: no field of step %d is published", s.ID(), run.UTC().Format("2006-01-02T15Z"), step)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(c.Retry):
		}
	}
}

func (s meteoSwiss) fetch(ctx context.Context, c *fetch.Client, run time.Time, step int, want []model.Field) (map[string][]byte, error) {
	out := map[string][]byte{}
	var mu sync.Mutex
	var first error
	var wg sync.WaitGroup
	for _, f := range want {
		wg.Go(func() {
			var b []byte
			href, err := s.link(ctx, c, f.Name, run, step)
			if err == nil {
				b, err = c.Get(ctx, href)
			}
			mu.Lock()
			defer mu.Unlock()
			switch {
			case errors.Is(err, errNotThere):
			case err != nil:
				first = cmp.Or(first, fmt.Errorf("%s: %w", f.Name, err))
			default:
				out[f.Name] = b
			}
		})
	}
	wg.Wait()
	return out, first
}

func (s meteoSwiss) constants(ctx context.Context, c *fetch.Client) (map[string][]byte, error) {
	b, err := c.Get(ctx, stacAPI+"/collections/"+s.collection()+"/assets")
	if err != nil {
		return nil, err
	}
	var list struct {
		Assets []struct {
			ID   string `json:"id"`
			Href string `json:"href"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, err
	}
	href := ""
	for _, a := range list.Assets {
		if strings.HasPrefix(a.ID, "horizontal_constants") {
			href = a.Href
		}
	}
	if href == "" {
		return nil, errors.New("the collection has no horizontal constants")
	}
	data, err := c.Get(ctx, href)
	if err != nil {
		return nil, err
	}
	ranges, err := parser.MessageRanges(data)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for _, r := range ranges {
		msg := data[r.Offset : r.Offset+r.Length]
		h, err := parser.ParseHeaderBytes(msg)
		if err != nil {
			return nil, err
		}
		out[h.ShortName] = msg
	}
	return out, nil
}

func (s meteoSwiss) Cells(ctx context.Context, c *fetch.Client, run time.Time) (lat, lon []float32, err error) {
	consts, err := s.constants(ctx, c)
	if err != nil {
		return nil, nil, err
	}
	for name, dst := range map[string]*[]float32{"tlat": &lat, "tlon": &lon} {
		msg, ok := consts[name]
		if !ok {
			continue
		}
		g, _, err := parser.ParseMessage(msg, nil)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", name, err)
		}
		*dst = g.DataValues
	}
	if len(lat) == 0 || len(lat) != len(lon) {
		return nil, nil, errors.New("the horizontal constants have no cell centres")
	}
	return lat, lon, nil
}
