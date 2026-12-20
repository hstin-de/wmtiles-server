package source

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/fetch"
	"github.com/hstin-de/wmtiles-server/internal/model"
)

func KNMI() model.Source { return &knmi{} }

type knmi struct {
	mu      sync.Mutex
	run     time.Time
	link    string
	linked  time.Time
	members map[int]fetch.Range
}

const knmiLinkFor = 20 * time.Minute

func (*knmi) ID() string       { return "harmonie-nl" }
func (*knmi) Provider() string { return "KNMI" }

func (s *knmi) tar(ctx context.Context, c *fetch.Client, run time.Time, step int) (string, fetch.Range, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := os.Getenv("KNMI_API_KEY")
	if key == "" {
		return "", fetch.Range{}, errors.New("KNMI_API_KEY is not set")
	}
	if !s.run.Equal(run) {
		s.run, s.link, s.members = run, "", nil
	}
	if s.link == "" || time.Since(s.linked) > knmiLinkFor {
		name := "HARM43_V1_P1_" + run.UTC().Format("2006010215") + ".tar"
		b, err := c.GetAuthorized(ctx, "https://api.dataplatform.knmi.nl/open-data/v1/datasets/harmonie_arome_cy43_p1/versions/1.0/files/"+name+"/url", key)
		if err != nil {
			return "", fetch.Range{}, err
		}
		var answer struct {
			URL string `json:"temporaryDownloadUrl"`
		}
		if err := json.Unmarshal(b, &answer); err != nil || answer.URL == "" {
			return "", fetch.Range{}, fmt.Errorf("%s: no link in the answer of the platform", name)
		}
		s.link, s.linked = answer.URL, time.Now()
	}
	if s.members == nil {
		members, err := tarMembers(ctx, c, s.link, func(name string) (int, bool) {
			p := strings.Split(name, "_")
			if len(p) != 5 || len(p[3]) != 5 {
				return 0, false
			}
			h, err := strconv.Atoi(p[3][:3])
			return h, err == nil
		})
		if err != nil {
			return "", fetch.Range{}, err
		}
		s.members = members
	}
	r, ok := s.members[step]
	if !ok {
		return "", fetch.Range{}, fmt.Errorf("the tar of %s has no hour %d", run.UTC().Format("2006-01-02T15Z"), step)
	}
	return s.link, r, nil
}

func tarMembers(ctx context.Context, c *fetch.Client, url string, key func(name string) (int, bool)) (map[int]fetch.Range, error) {
	out := map[int]fetch.Range{}
	for off := int64(0); ; {
		parts, err := c.GetRanges(ctx, url, []fetch.Range{{Off: off, Len: 512}})
		if err != nil {
			return nil, err
		}
		name, size, end, err := tarHeader(parts[0])
		if err != nil {
			return nil, fmt.Errorf("tar header at byte %d: %w", off, err)
		}
		if end {
			return out, nil
		}
		if k, ok := key(name); ok {
			out[k] = fetch.Range{Off: off + 512, Len: size}
		}
		off += 512 + (size+511)/512*512
	}
}

func tarHeader(h []byte) (name string, size int64, end bool, err error) {
	if len(h) != 512 {
		return "", 0, false, errors.New("short header")
	}
	if bytes.Equal(h, make([]byte, 512)) {
		return "", 0, true, nil
	}
	field := func(b []byte) string { return strings.TrimRight(string(bytes.TrimRight(b, "\x00")), " ") }
	name = field(h[:100])
	if size, err = strconv.ParseInt(field(h[124:136]), 8, 64); err != nil {
		return "", 0, false, fmt.Errorf("size of %s: %w", name, err)
	}
	if h[156] != '0' && h[156] != 0 {
		name = ""
	}
	return name, size, false, nil
}

func grib1Messages(data []byte) (map[[4]int][]byte, error) {
	out := map[[4]int][]byte{}
	for off := 0; off < len(data); {
		if len(data)-off < 8+21 || string(data[off:off+4]) != "GRIB" || data[off+7] != 1 {
			return nil, fmt.Errorf("no GRIB1 message at byte %d", off)
		}
		n := int(data[off+4])<<16 | int(data[off+5])<<8 | int(data[off+6])
		if n < 8+21 || off+n > len(data) {
			return nil, fmt.Errorf("a GRIB1 message of %d bytes at byte %d", n, off)
		}
		pds := data[off+8:]
		out[[4]int{int(pds[8]), int(pds[9]), int(pds[10])<<8 | int(pds[11]), int(pds[20])}] = data[off : off+n]
		off += n
	}
	return out, nil
}

func (s *knmi) Fetch(ctx context.Context, c *fetch.Client, run time.Time, step int, want []model.Field) (map[string][]byte, error) {
	link, r, err := s.tar(ctx, c, run, step)
	if err != nil {
		return nil, err
	}
	parts, err := c.GetRanges(ctx, link, []fetch.Range{r})
	if err != nil {
		return nil, err
	}
	msgs, err := grib1Messages(parts[0])
	if err != nil {
		return nil, fmt.Errorf("hour %d: %w", step, err)
	}
	out := map[string][]byte{}
	for _, f := range want {
		var key [4]int
		if n, _ := fmt.Sscanf(f.Name, "%d/%d/%d", &key[0], &key[1], &key[2]); n != 3 {
			return nil, fmt.Errorf("%s: a field is parameter/type of level/level", f.Name)
		}
		switch f.Stat {
		case model.Max:
			key[3] = 2
		case model.Sum, model.Mean:
			key[3] = 4
		}
		if msg, ok := msgs[key]; ok {
			out[f.Name] = msg
		}
	}
	return out, nil
}
