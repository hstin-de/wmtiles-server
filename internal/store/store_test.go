package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/hstin-de/wmtiles/encoder"
)

var day = time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestRunsRetention(t *testing.T) {
	s, err := Open(t.TempDir(), Keep{Runs: 2, Archives: 2})
	if err != nil {
		t.Fatal(err)
	}
	add := func(hour, parts int) {
		t.Helper()
		run := day.Add(time.Duration(hour) * time.Hour)
		base, err := s.TempPath("m", run)
		if err != nil {
			t.Fatal(err)
		}
		var ps []encoder.Part
		for i := range parts {
			p := encoder.Part{Index: i, Path: base + "." + string(rune('0'+i))}
			if err := os.WriteFile(p.Path, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			ps = append(ps, p)
		}
		if err := s.AddRun("m", run, ps); err != nil {
			t.Fatal(err)
		}
	}
	want := func(files ...string) {
		t.Helper()
		if got := names(t, filepath.Join(s.dir, "m")); !slices.Equal(got, files) {
			t.Fatalf("got %v, want %v", got, files)
		}
	}

	add(6, 3)
	want("2026-12-10T0600Z.001.wmt", "2026-12-10T0600Z.002.wmt", "2026-12-10T0600Z.head.wmt")
	add(12, 2)
	want("2026-12-10T0600Z.head.wmt", "2026-12-10T1200Z.001.wmt", "2026-12-10T1200Z.head.wmt")
	add(9, 2)
	want("2026-12-10T0900Z.head.wmt", "2026-12-10T1200Z.001.wmt", "2026-12-10T1200Z.head.wmt")
	add(12, 1)
	want("2026-12-10T0900Z.head.wmt", "2026-12-10T1200Z.head.wmt")

	runs, err := s.Runs("m")
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 || !runs[0].Time.Equal(day.Add(12*time.Hour)) || len(runs[0].Files) != 1 || !runs[1].Time.Equal(day.Add(9*time.Hour)) {
		t.Fatalf("runs %+v", runs)
	}
}

func TestPartsWithoutHeadAreNoRun(t *testing.T) {
	s, err := Open(t.TempDir(), Keep{Runs: 2, Archives: 2})
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(s.dir, "m"), 0o755)
	os.WriteFile(filepath.Join(s.dir, "m", "2026-12-10T0600Z.001.wmt"), nil, 0o644)
	if runs, _ := s.Runs("m"); len(runs) != 0 {
		t.Fatalf("runs %+v", runs)
	}
}

func TestPublishRetention(t *testing.T) {
	s, err := Open(t.TempDir(), Keep{Runs: 2, Archives: 2})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []int{1, 2, 3} {
		built := day.Add(time.Duration(h) * time.Hour)
		tmp, err := s.TempPath("a", built)
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(tmp, []byte("x"), 0o644)
		inputs := []string{filepath.Join(s.dir, "m", "run.head.wmt"), filepath.Join(s.dir, "m", string(rune('0'+h))+".wmt")}
		if s.Published("a", inputs) {
			t.Fatalf("archive %d counts as published before it is", h)
		}
		if _, err := s.Publish("a", tmp, Archive{Built: built, Size: 1}, inputs); err != nil {
			t.Fatal(err)
		}
		if !s.Published("a", inputs) || s.Published("a", inputs[:1]) {
			t.Fatalf("archive %d: Published disagrees with what it was linked from", h)
		}
	}
	if got := names(t, filepath.Join(s.dir, "a")); !slices.Equal(got, []string{"2026-12-10T020000Z.wmt", "2026-12-10T030000Z.wmt", "latest.json", "published.json"}) {
		t.Fatalf("files %v", got)
	}
	b, err := os.ReadFile(filepath.Join(s.dir, "a", "latest.json"))
	var l Archive
	if err != nil || json.Unmarshal(b, &l) != nil || l.File != "2026-12-10T030000Z.wmt" {
		t.Fatalf("latest.json %s %v", b, err)
	}
}

func TestBeyond(t *testing.T) {
	got := beyond([]string{"latest.json", "2026-12-10T030000Z.wmt", "notes.wmt", "2026-12-10T010000Z.wmt", "2026-12-10T020000Z.wmt", "2026-12-10T0000Z.head.wmt"}, 2)
	if !slices.Equal(got, []string{"2026-12-10T010000Z.wmt"}) {
		t.Fatalf("beyond keep: %v", got)
	}
}

func TestPrune(t *testing.T) {
	s, err := Open(t.TempDir(), Keep{Runs: 2, Archives: 1})
	if err != nil {
		t.Fatal(err)
	}
	for dir, files := range map[string][]string{
		"icon-d2": {"2026-12-10T0600Z.head.wmt"},
		"icon_d2": {"2026-12-10T0600Z.head.wmt", "2026-12-10T0600Z.001.wmt"},
		"old":     {"2026-12-10T020000Z.wmt", "latest.json", "published.json"},
		"foreign": {"2026-12-10T0600Z.head.wmt", "notes.txt"},
		"global":  {"latest.json"},
	} {
		os.MkdirAll(filepath.Join(s.dir, dir), 0o755)
		for _, f := range files {
			os.WriteFile(filepath.Join(s.dir, dir, f), nil, 0o644)
		}
	}
	removed, err := s.Prune([]string{"global", "icon-d2"})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(removed)
	if !slices.Equal(removed, []string{"icon_d2", "old"}) {
		t.Fatalf("removed %v", removed)
	}
	if got := names(t, s.dir); !slices.Equal(got, []string{"foreign", "global", "icon-d2"}) {
		t.Fatalf("left %v", got)
	}
}
