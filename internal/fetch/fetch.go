package fetch

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"
)

var errNotFound = errors.New("not found")

func NotFound(err error) bool { return errors.Is(err, errNotFound) }

type Client struct {
	HTTP  *http.Client
	Wait  time.Duration
	Retry time.Duration
	mu    sync.Mutex
	conns map[string]chan struct{}
}

const perHost = 32

func (c *Client) host(name string) chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conns[name] == nil {
		c.conns[name] = make(chan struct{}, perHost)
	}
	return c.conns[name]
}

func New(wait time.Duration) *Client {
	return &Client{
		HTTP: &http.Client{Timeout: 5 * time.Minute, Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment, MaxIdleConnsPerHost: perHost, IdleConnTimeout: 90 * time.Second,
			ForceAttemptHTTP2: true,
		}},
		Wait:  wait,
		Retry: 15 * time.Second,
		conns: map[string]chan struct{}{},
	}
}

type Range struct{ Off, Len int64 }

type ask struct {
	authorization string
	json          []byte
}

func (c *Client) once(ctx context.Context, url string, r *Range, a ask) ([]byte, error) {
	method, body := http.MethodGet, io.Reader(nil)
	if a.json != nil {
		method, body = http.MethodPost, bytes.NewReader(a.json)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "wmtiles-server")
	if a.authorization != "" {
		req.Header.Set("Authorization", a.authorization)
	}
	if a.json != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	want := http.StatusOK
	if r != nil {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", r.Off, r.Off+r.Len-1))
		want = http.StatusPartialContent
	}
	conns := c.host(req.URL.Host)
	select {
	case conns <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-conns }()
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errNotFound
	}
	if resp.StatusCode != want {
		return nil, fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if r != nil && int64(len(b)) != r.Len {
		return nil, fmt.Errorf("%s: got %d bytes of %d", url, len(b), r.Len)
	}
	return b, nil
}

type untilDone struct{}

func UntilDone(ctx context.Context) context.Context {
	return context.WithValue(ctx, untilDone{}, true)
}

func (c *Client) get(ctx context.Context, url string, r *Range, a ask) ([]byte, error) {
	deadline := time.Now().Add(c.Wait)
	if end, ok := ctx.Deadline(); ok && ctx.Value(untilDone{}) != nil {
		deadline = end
	}
	for {
		b, err := c.once(ctx, url, r, a)
		if err == nil {
			return b, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if time.Now().Add(c.Retry).After(deadline) {
			return nil, fmt.Errorf("%s: %w", url, err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(c.Retry):
		}
	}
}

func (c *Client) Get(ctx context.Context, url string) ([]byte, error) {
	return c.get(ctx, url, nil, ask{})
}

func (c *Client) GetAuthorized(ctx context.Context, url, authorization string) ([]byte, error) {
	return c.get(ctx, url, nil, ask{authorization: authorization})
}

func (c *Client) PostJSON(ctx context.Context, url string, body []byte) ([]byte, error) {
	return c.get(ctx, url, nil, ask{json: body})
}

func (c *Client) GetRanges(ctx context.Context, url string, ranges []Range) ([][]byte, error) {
	order := make([]int, len(ranges))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int { return cmp.Compare(ranges[a].Off, ranges[b].Off) })
	out := make([][]byte, len(ranges))
	var wg sync.WaitGroup
	var mu sync.Mutex
	var first error
	for len(order) > 0 {
		n := 1
		span := ranges[order[0]]
		for n < len(order) && ranges[order[n]].Off == span.Off+span.Len {
			span.Len += ranges[order[n]].Len
			n++
		}
		keys := order[:n]
		order = order[n:]
		wg.Go(func() {
			b, err := c.get(ctx, url, &span, ask{})
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				first = cmp.Or(first, err)
				return
			}
			for _, k := range keys {
				o := ranges[k].Off - span.Off
				out[k] = b[o : o+ranges[k].Len]
			}
		})
	}
	wg.Wait()
	if first != nil {
		return nil, first
	}
	return out, nil
}
