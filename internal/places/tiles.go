package places

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

const bucket = "https://copernicus-dem-90m.s3.amazonaws.com/"

func fetch(ctx context.Context, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	names, err := list(ctx)
	if err != nil {
		return err
	}
	var missing []string
	for _, n := range names {
		if _, err := os.Stat(filepath.Join(dir, n+".tif")); err != nil {
			missing = append(missing, n)
		}
	}
	log.Printf("places: %d tiles, %d to download", len(names), len(missing))
	jobs := make(chan string)
	var wg sync.WaitGroup
	var done atomic.Int64
	var first error
	var once sync.Once
	for range 16 {
		wg.Go(func() {
			for n := range jobs {
				if err := download(ctx, n, dir); err != nil {
					once.Do(func() { first = err })
					continue
				}
				if d := done.Add(1); d%1000 == 0 {
					log.Printf("places: %d of %d tiles downloaded", d, len(missing))
				}
			}
		})
	}
	for _, n := range missing {
		jobs <- n
	}
	close(jobs)
	wg.Wait()
	return first
}

func list(ctx context.Context) ([]string, error) {
	body, err := get(ctx, bucket+"tileList.txt")
	if err != nil {
		return nil, err
	}
	defer body.Close()
	var names []string
	sc := bufio.NewScanner(body)
	for sc.Scan() {
		if n := strings.TrimSpace(sc.Text()); n != "" {
			names = append(names, n)
		}
	}
	return names, sc.Err()
}

func download(ctx context.Context, name, dir string) error {
	body, err := get(ctx, bucket+name+"/"+name+".tif")
	if err != nil {
		return err
	}
	defer body.Close()
	path := filepath.Join(dir, name+".tif")
	f, err := os.Create(path + ".part")
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, body); err != nil {
		f.Close()
		os.Remove(f.Name())
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func get(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("%s: %s", url, res.Status)
	}
	return res.Body, nil
}
