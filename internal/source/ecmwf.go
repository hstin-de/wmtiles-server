package source

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/fetch"
	"github.com/hstin-de/wmtiles-server/internal/model"
)

func ECMWF() model.Source { return ecmwf{"ifs025", "ifs", "oper", "fc"} }

func AIFS() model.Source { return ecmwf{"aifs025", "aifs-single", "oper", "fc"} }

func ECMWFEnsemble() model.Source { return ecmwf{"ifs025-ens", "ifs", "enfo", "ef"} }

type ecmwf struct{ id, model, stream, kind string }

func (e ecmwf) ID() string     { return e.id }
func (ecmwf) Provider() string { return "ECMWF" }

func (e ecmwf) url(run time.Time, step int) string {
	run = run.UTC()
	return fmt.Sprintf("https://data.ecmwf.int/forecasts/%s/%02dz/%s/0p25/%s/%s0000-%dh-%s-%s",
		run.Format("20060102"), run.Hour(), e.model, e.stream, run.Format("2006010215"), step, e.stream, e.kind)
}

func (e ecmwf) Fetch(ctx context.Context, c *fetch.Client, run time.Time, step int, want []model.Field) (map[string][]byte, error) {
	base := e.url(run, step)
	idx, err := c.Get(ctx, base+".index")
	if err != nil {
		return nil, err
	}
	at := map[string]fetch.Range{}
	for line := range bytes.SplitSeq(idx, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var row struct {
			Param   string `json:"param"`
			LevType string `json:"levtype"`
			Number  string `json:"number"`
			Offset  int64  `json:"_offset"`
			Length  int64  `json:"_length"`
		}
		if err := json.Unmarshal(line, &row); err != nil {
			return nil, fmt.Errorf("%s.index: %w", base, err)
		}
		if row.LevType != "sfc" {
			continue
		}
		key := row.Param
		if row.Number != "" {
			key += "#" + row.Number
		}
		at[key] = fetch.Range{Off: row.Offset, Len: row.Length}
	}
	var names []string
	var ranges []fetch.Range
	for _, w := range want {
		r, ok := at[w.Name]
		if !ok {
			continue
		}
		names = append(names, w.Name)
		ranges = append(ranges, r)
	}
	return getRanges(ctx, c, base+".grib2", names, ranges)
}

func getRanges(ctx context.Context, c *fetch.Client, url string, names []string, ranges []fetch.Range) (map[string][]byte, error) {
	parts, err := c.GetRanges(ctx, url, ranges)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for i, n := range names {
		out[n] = parts[i]
	}
	return out, nil
}
