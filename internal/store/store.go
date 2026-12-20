package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hstin-de/wmtiles/encoder"
)

const (
	stamp        = "2006-01-02T1504Z"
	archiveStamp = "2006-01-02T150405Z"
)

type Keep struct {
	Runs     int
	Archives int
}

type Store struct {
	dir  string
	keep Keep
}

func Open(dir string, keep Keep) (*Store, error) {
	if keep.Runs < 1 || keep.Archives < 1 {
		return nil, fmt.Errorf("keep at least one run and one archive")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	stale, err := filepath.Glob(filepath.Join(dir, "*", "*.wmt.tmp*"))
	if err != nil {
		return nil, err
	}
	removeAll(stale)
	return &Store{dir: dir, keep: keep}, nil
}

func (s *Store) Prune(names []string) ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, e := range entries {
		if !e.IsDir() || slices.Contains(names, e.Name()) {
			continue
		}
		dir := filepath.Join(s.dir, e.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			return removed, err
		}
		if slices.ContainsFunc(files, func(f os.DirEntry) bool { return f.IsDir() || !own(f.Name()) }) {
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			return removed, err
		}
		removed = append(removed, e.Name())
	}
	return removed, nil
}

func own(name string) bool {
	return strings.HasSuffix(name, ".wmt") || strings.Contains(name, ".wmt.tmp") ||
		strings.TrimSuffix(name, ".tmp") == "latest.json" || strings.TrimSuffix(name, ".tmp") == "published.json"
}

func (s *Store) TempPath(name string, t time.Time) (string, error) {
	dir := filepath.Join(s.dir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return filepath.Join(dir, t.UTC().Format(archiveStamp)+".wmt.tmp"), nil
}

type Run struct {
	Time  time.Time
	Files []string
}

func (s *Store) Runs(model string) ([]Run, error) {
	entries, err := os.ReadDir(filepath.Join(s.dir, model))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	byTime := map[time.Time]*Run{}
	for _, e := range entries {
		t, part, ok := parseRunFile(e.Name())
		if !ok {
			continue
		}
		r := byTime[t]
		if r == nil {
			r = &Run{Time: t}
			byTime[t] = r
		}
		if part == 0 {
			r.Files = slices.Insert(r.Files, 0, filepath.Join(s.dir, model, e.Name()))
		} else {
			r.Files = append(r.Files, filepath.Join(s.dir, model, e.Name()))
		}
	}
	var runs []Run
	for _, r := range byTime {
		if strings.HasSuffix(r.Files[0], ".head.wmt") {
			runs = append(runs, *r)
		}
	}
	slices.SortFunc(runs, func(a, b Run) int { return b.Time.Compare(a.Time) })
	return runs, nil
}

func (s *Store) AddRun(model string, run time.Time, parts []encoder.Part) error {
	stale, err := filepath.Glob(filepath.Join(s.dir, model, run.UTC().Format(stamp)+".*.wmt"))
	if err != nil {
		return err
	}
	for _, p := range slices.Backward(parts) {
		path := filepath.Join(s.dir, model, runFile(run, p.Index))
		if err := os.Rename(p.Path, path); err != nil {
			return err
		}
		stale = slices.DeleteFunc(stale, func(f string) bool { return f == path })
	}
	removeAll(stale)
	runs, err := s.Runs(model)
	if err != nil {
		return err
	}
	for i, r := range runs {
		switch {
		case i >= s.keep.Runs:
			removeAll(r.Files)
		case i > 0:
			removeAll(r.Files[1:])
		}
	}
	return nil
}

func runFile(run time.Time, part int) string {
	if part == 0 {
		return run.UTC().Format(stamp) + ".head.wmt"
	}
	return fmt.Sprintf("%s.%03d.wmt", run.UTC().Format(stamp), part)
}

func parseRunFile(name string) (run time.Time, part int, ok bool) {
	base, rest, found := strings.Cut(name, ".")
	if !found {
		return
	}
	t, err := time.Parse(stamp, base)
	if err != nil {
		return
	}
	if rest == "head.wmt" {
		return t, 0, true
	}
	num, wmt := strings.CutSuffix(rest, ".wmt")
	if !wmt || len(num) != 3 {
		return
	}
	if part, err = strconv.Atoi(num); err != nil || part < 1 {
		return
	}
	return t, part, true
}

func removeAll(paths []string) {
	for _, p := range paths {
		os.Remove(p)
	}
}

type Archive struct {
	File  string    `json:"file"`
	Built time.Time `json:"built"`
	Size  int64     `json:"size"`
	First time.Time `json:"first"`
	Last  time.Time `json:"last"`
}

type published struct {
	Inputs []string `json:"inputs"`
}

func (s *Store) Published(name string, inputs []string) bool {
	b, err := os.ReadFile(filepath.Join(s.dir, name, "published.json"))
	var p published
	return err == nil && json.Unmarshal(b, &p) == nil && slices.Equal(p.Inputs, s.rel(inputs))
}

func (s *Store) rel(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = p
		if r, err := filepath.Rel(s.dir, p); err == nil {
			out[i] = filepath.ToSlash(r)
		}
	}
	return out
}

func (s *Store) Publish(name, tmp string, a Archive, inputs []string) (string, error) {
	dir := filepath.Join(s.dir, name)
	a.File = a.Built.UTC().Format(archiveStamp) + ".wmt"
	path := filepath.Join(dir, a.File)
	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}
	if err := writeJSON(filepath.Join(dir, "latest.json"), a); err != nil {
		return "", err
	}
	if err := writeJSON(filepath.Join(dir, "published.json"), published{s.rel(inputs)}); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	for _, old := range beyond(names, s.keep.Archives) {
		os.Remove(filepath.Join(dir, old))
	}
	return path, nil
}

func beyond(names []string, keep int) []string {
	var archives []string
	for _, n := range names {
		if _, err := time.Parse(archiveStamp+".wmt", n); err == nil {
			archives = append(archives, n)
		}
	}
	slices.Sort(archives)
	return archives[:max(len(archives)-keep, 0)]
}

func writeJSON(path string, v any) error {
	body, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", body, 0o644); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}
