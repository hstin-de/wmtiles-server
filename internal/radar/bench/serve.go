package bench

import (
	"context"
	_ "embed"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

//go:embed page.html
var page []byte

var mapName = regexp.MustCompile(`^(observed|(ours|dwd)-[0-9]{3})\.gz$`)

func (b *bench) serve(ctx context.Context, addr string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	})
	mux.HandleFunc("GET /summary.json", func(w http.ResponseWriter, r *http.Request) {
		plain, gzipped := b.results.summaryJSON()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Vary", "Accept-Encoding")
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
			w.Write(gzipped)
			return
		}
		w.Write(plain)
	})
	mux.HandleFunc("GET /map/borders.json", func(w http.ResponseWriter, r *http.Request) {
		g := b.grid.Load()
		if g == nil {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}
		out, err := bordersOn(g)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "max-age=86400")
		w.Write(out)
	})
	mux.HandleFunc("GET /map/{stamp}/{file}", func(w http.ResponseWriter, r *http.Request) {
		at, file := r.PathValue("stamp"), r.PathValue("file")
		_, err := time.Parse("20060102_1504", at)
		var data []byte
		if err == nil && mapName.MatchString(file) {
			data, err = os.ReadFile(filepath.Join(b.dir, "map", at, file))
		}
		if err != nil || data == nil {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Cache-Control", "max-age=604800, immutable")
		w.Write(data)
	})
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shut)
	}()
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
