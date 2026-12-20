package source

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/fetch"
	"github.com/hstin-de/wmtiles-server/internal/model"
)

func GFS() model.Source { return gfs{} }

type gfs struct{}

func (gfs) ID() string       { return "gfs025" }
func (gfs) Provider() string { return "NOAA" }

func (gfs) url(run time.Time, file string, step int) string {
	run = run.UTC()
	return fmt.Sprintf("https://noaa-gfs-bdp-pds.s3.amazonaws.com/gfs.%s/%02d/atmos/gfs.t%02dz.%s.0p25.f%03d",
		run.Format("20060102"), run.Hour(), run.Hour(), file, step)
}

func (g gfs) Fetch(ctx context.Context, c *fetch.Client, run time.Time, step int, want []model.Field) (map[string][]byte, error) {
	byFile := map[string][]model.Field{}
	for _, w := range want {
		file, name, ok := strings.Cut(w.Name, "/")
		if !ok {
			file, name = "pgrb2", w.Name
		}
		w.Name = name
		byFile[file] = append(byFile[file], w)
	}
	out := map[string][]byte{}
	for file, want := range byFile {
		base := g.url(run, file, step)
		idx, err := c.Get(ctx, base+".idx")
		if err != nil {
			return nil, err
		}
		names, ranges, err := gfsPick(string(idx), want)
		if err != nil {
			return nil, fmt.Errorf("%s.idx: %w", base, err)
		}
		got, err := getRanges(ctx, c, base, names, ranges)
		if err != nil {
			return nil, err
		}
		for name, msg := range got {
			if file != "pgrb2" {
				name = file + "/" + name
			}
			out[name] = msg
		}
	}
	return out, nil
}

var (
	gfsInterval = regexp.MustCompile(`^\d+-\d+ (?:hour|day) (acc|ave) fcst$`)
	gfsInstant  = regexp.MustCompile(`^(anl|\d+ hour fcst)$`)
	gfsMax      = regexp.MustCompile(`^\d+-\d+ hour max fcst$`)
)

func gfsPick(idx string, want []model.Field) (names []string, ranges []fetch.Range, err error) {
	lines := strings.Split(strings.TrimSpace(idx), "\n")
	offs := make([]int64, len(lines))
	cols := make([][]string, len(lines))
	for i, l := range lines {
		cols[i] = strings.Split(l, ":")
		if len(cols[i]) < 6 {
			return nil, nil, fmt.Errorf("line %d: %q", i+1, l)
		}
		if offs[i], err = strconv.ParseInt(cols[i][1], 10, 64); err != nil {
			return nil, nil, fmt.Errorf("line %d: %w", i+1, err)
		}
	}
	for _, w := range want {
		for i := 0; i < len(lines)-1; i++ {
			if cols[i][3]+":"+cols[i][4] != w.Name {
				continue
			}
			switch w.Stat {
			case model.Instant:
				if !gfsInstant.MatchString(cols[i][5]) {
					continue
				}
			case model.Max:
				if !gfsInstant.MatchString(cols[i][5]) && !gfsMax.MatchString(cols[i][5]) {
					continue
				}
			default:
				p := gfsInterval.FindStringSubmatch(cols[i][5])
				if p == nil || (p[1] == "acc") != (w.Stat == model.Sum) {
					continue
				}
			}
			names = append(names, w.Name)
			ranges = append(ranges, fetch.Range{Off: offs[i], Len: offs[i+1] - offs[i]})
			break
		}
	}
	return names, ranges, nil
}
