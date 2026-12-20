package fetch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGetRangesJoinsNeighbours(t *testing.T) {
	body := "0123456789abcdefghij"
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.Header.Get("Range"))
		mu.Unlock()
		http.ServeContent(w, r, "f", time.Time{}, strings.NewReader(body))
	}))
	defer srv.Close()
	c := New(0)
	got, err := c.GetRanges(context.Background(), srv.URL, []Range{{10, 3}, {2, 2}, {4, 3}, {15, 1}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"abc", "23", "456", "f"}
	for i := range want {
		if string(got[i]) != want[i] {
			t.Errorf("range %d: got %q, want %q", i, got[i], want[i])
		}
	}
	sort.Strings(asked)
	if len(asked) != 3 || asked[2] != "bytes=2-6" {
		t.Errorf("requests %v, want three with the first two ranges joined", asked)
	}
}

func TestGetWaitsForAFile(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) < 3 {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte("there"))
	}))
	defer srv.Close()
	c := New(5 * time.Second)
	c.Retry = 10 * time.Millisecond
	b, err := c.Get(context.Background(), srv.URL)
	if err != nil || string(b) != "there" {
		t.Fatalf("got %q, %v", b, err)
	}
	if _, err := New(0).Get(context.Background(), srv.URL+"/x"); err != nil {
		t.Fatalf("after the file is there: %v", err)
	}
	n.Store(-100)
	if _, err := New(0).Get(context.Background(), srv.URL); err == nil {
		t.Fatal("a missing file without wait must fail")
	}
}

func TestUntilDoneWaitsPastWait(t *testing.T) {
	start := time.Now()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if time.Since(start) < 300*time.Millisecond || r.URL.Path == "/never" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte("there"))
	}))
	defer srv.Close()
	c := New(50 * time.Millisecond)
	c.Retry = 10 * time.Millisecond
	if _, err := c.Get(context.Background(), srv.URL); !NotFound(err) {
		t.Fatalf("within Wait: %v, want not found", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if b, err := c.Get(UntilDone(ctx), srv.URL); err != nil || string(b) != "there" {
		t.Fatalf("until done: %q, %v", b, err)
	}
	short, cancel2 := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel2()
	if _, err := c.Get(UntilDone(short), srv.URL+"/never"); err == nil {
		t.Fatal("a file that never comes, past the end of ctx")
	}
}
