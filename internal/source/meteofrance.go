package source

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/fetch"
	"github.com/hstin-de/wmtiles-server/internal/model"
	"github.com/hstin-de/wmtiles/parser"
)

func Arome() model.Source {
	return &meteoFrance{id: "arome", model: "arome", grid: "0025",
		blocks: []string{"00H06H", "07H12H", "13H18H", "19H24H", "25H30H", "31H36H", "37H42H", "43H48H", "49H51H"}}
}

func AromeHD() model.Source {
	blocks := make([]string, 52)
	for h := range blocks {
		blocks[h] = fmt.Sprintf("%02dH", h)
	}
	return &meteoFrance{id: "arome-hd", model: "arome", grid: "001", blocks: blocks}
}

func ArpegeEurope() model.Source {
	return &meteoFrance{id: "arpege-eu", model: "arpege", grid: "01",
		blocks: []string{"000H012H", "013H024H", "025H036H", "037H048H", "049H060H", "061H072H", "073H084H", "085H096H", "097H102H"}}
}

func ArpegeWorld() model.Source {
	return &meteoFrance{id: "arpege-world", model: "arpege", grid: "025",
		blocks: []string{"000H024H", "025H048H", "049H072H", "073H102H"}}
}

type meteoFrance struct {
	id, model, grid string
	blocks          []string

	mu    sync.Mutex
	files []*mfFile
}

const mfKeep = 6

type mfFile struct {
	url  string
	once sync.Once
	err  error
	msgs map[mfKey][]byte
}

type mfKey struct {
	step int
	name string
}

func (s *meteoFrance) ID() string     { return s.id }
func (*meteoFrance) Provider() string { return "Météo-France" }

func (s *meteoFrance) block(step int) (string, error) {
	for _, b := range s.blocks {
		var from, to int
		if n, _ := fmt.Sscanf(b, "%dH%dH", &from, &to); n < 2 {
			to = from
		}
		if step >= from && step <= to {
			return b, nil
		}
	}
	return "", fmt.Errorf("no file has step %d", step)
}

func (s *meteoFrance) url(pkg, block string, run time.Time) string {
	stamp := run.UTC().Format("2006-01-02T15:04:05Z")
	return fmt.Sprintf("https://meteofrance-pnt.s3.rbx.io.cloud.ovh.net/pnt/%s/%s/%s/%s/%s__%s__%s__%s__%s.grib2",
		stamp, s.model, s.grid, pkg, s.model, s.grid, pkg, block, stamp)
}

func (s *meteoFrance) file(ctx context.Context, c *fetch.Client, url string) (*mfFile, error) {
	s.mu.Lock()
	var f *mfFile
	for i, have := range s.files {
		if have.url == url {
			f = have
			s.files = append(s.files[:i], s.files[i+1:]...)
			break
		}
	}
	if f == nil {
		f = &mfFile{url: url}
	}
	s.files = append(s.files, f)
	if len(s.files) > mfKeep {
		s.files = s.files[len(s.files)-mfKeep:]
	}
	s.mu.Unlock()

	f.once.Do(func() {
		data, err := c.Get(ctx, url)
		if err != nil {
			f.err = err
			return
		}
		f.msgs, f.err = mfIndex(data)
	})
	if f.err != nil {
		s.mu.Lock()
		for i, have := range s.files {
			if have == f {
				s.files = append(s.files[:i], s.files[i+1:]...)
				break
			}
		}
		s.mu.Unlock()
		return nil, fmt.Errorf("%s: %w", url, f.err)
	}
	return f, nil
}

func mfIndex(data []byte) (map[mfKey][]byte, error) {
	ranges, err := parser.MessageRanges(data)
	if err != nil {
		return nil, err
	}
	msgs := map[mfKey][]byte{}
	for _, r := range ranges {
		msg := data[r.Offset : r.Offset+r.Length]
		h, err := parser.ParseHeaderBytes(msg)
		if err != nil {
			return nil, err
		}
		step := int(h.StepEnd / time.Hour)
		msgs[mfKey{step, h.ShortName}] = msg
		msgs[mfKey{step, fmt.Sprintf("%d.%d.%d", h.Discipline, h.ParameterCategory, h.ParameterNumber)}] = msg
	}
	return msgs, nil
}

func (s *meteoFrance) Fetch(ctx context.Context, c *fetch.Client, run time.Time, step int, want []model.Field) (map[string][]byte, error) {
	block, err := s.block(step)
	if err != nil {
		return nil, err
	}
	byPkg := map[string][]string{}
	for _, f := range want {
		pkg, _, _ := strings.Cut(f.Name, "/")
		byPkg[pkg] = append(byPkg[pkg], f.Name)
	}
	out := map[string][]byte{}
	var mu sync.Mutex
	var first error
	var wg sync.WaitGroup
	for pkg, names := range byPkg {
		wg.Go(func() {
			f, err := s.file(ctx, c, s.url(pkg, block, run))
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				first = cmp.Or(first, err)
				return
			}
			for _, name := range names {
				_, field, _ := strings.Cut(name, "/")
				if msg, ok := f.msgs[mfKey{step, field}]; ok {
					out[name] = msg
				}
			}
		})
	}
	wg.Wait()
	return out, first
}
