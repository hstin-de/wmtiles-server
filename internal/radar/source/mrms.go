package source

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/fetch"
	"github.com/hstin-de/wmtiles-server/internal/radar"
)

func MRMS(domain string) radar.Source {
	c := fetch.New(0)
	c.HTTP.Timeout = timeout
	return &mrms{client: c, domain: domain}
}

const (
	mrmsBucket  = "https://noaa-mrms-pds.s3.amazonaws.com"
	mrmsProduct = "ReflectivityAtLowestAltitude_00.50"
	mrmsEvery   = 2 * time.Minute
)

type mrms struct {
	client *fetch.Client
	domain string
}

func (s *mrms) Name() string { return "MRMS " + s.domain }

func (s *mrms) Frame(ctx context.Context, t time.Time) (*radar.Frame, error) {
	t = t.UTC()
	from, to := t.Add(-mrmsEvery/2), t.Add(mrmsEvery/2)
	key, err := s.find(ctx, from, to)
	if err != nil {
		return nil, err
	}
	if key == "" && to.Day() != from.Day() {
		key, err = s.find(ctx, to.Truncate(24*time.Hour), to)
		if err != nil {
			return nil, err
		}
	}
	if key == "" {
		return nil, radar.ErrNotPublished
	}
	packed, err := s.client.Get(ctx, mrmsBucket+"/"+key)
	if err != nil {
		return nil, err
	}
	zr, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	msg, err := io.ReadAll(zr)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	f, err := mrmsFrame(msg, t)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	return f, nil
}

func (s *mrms) find(ctx context.Context, from, to time.Time) (string, error) {
	dir := s.domain + "/" + mrmsProduct + "/" + from.Format("20060102") + "/"
	name := "MRMS_" + mrmsProduct + "_"
	q := url.Values{
		"list-type": {"2"}, "max-keys": {"4"}, "prefix": {dir + name},
		"start-after": {dir + name + from.Add(-time.Second).Format("20060102-150405")},
	}
	b, err := s.client.Get(ctx, mrmsBucket+"/?"+q.Encode())
	if err != nil {
		return "", err
	}
	var list struct {
		Contents []struct {
			Key string
		}
	}
	if err := xml.Unmarshal(b, &list); err != nil {
		return "", fmt.Errorf("%s: listing: %w", mrmsBucket, err)
	}
	for _, c := range list.Contents {
		stamp, ok := strings.CutSuffix(strings.TrimPrefix(c.Key, dir+name), ".grib2.gz")
		if !ok {
			continue
		}
		at, err := time.Parse("20060102-150405", stamp)
		if err != nil {
			continue
		}
		if !at.Before(from) && at.Before(to) {
			return c.Key, nil
		}
	}
	return "", nil
}

func mrmsFrame(msg []byte, t time.Time) (*radar.Frame, error) {
	if len(msg) < 16 || string(msg[:4]) != "GRIB" || msg[7] != 2 {
		return nil, errors.New("grib: not a GRIB2 message")
	}
	sec := sections(msg)
	g, err := latLonGrid(sec[3])
	if err != nil {
		return nil, err
	}
	dbz, err := unpackPNG(sec[5], sec[7], g.Nx, g.Ny)
	if err != nil {
		return nil, err
	}
	const outside = -900
	nan := float32(math.NaN())
	for i, v := range dbz {
		if v < outside {
			dbz[i] = nan
		} else {
			dbz[i] = max(v, radar.NoEcho)
		}
	}
	return &radar.Frame{Time: t, Grid: g, DBZ: dbz}, nil
}

func sections(msg []byte) (sec [8][]byte) {
	for at := 16; at+5 <= len(msg); {
		n := int(binary.BigEndian.Uint32(msg[at:]))
		if n < 5 || at+n > len(msg) {
			break
		}
		if k := msg[at+4]; int(k) < len(sec) {
			sec[k] = msg[at : at+n]
		}
		at += n
	}
	return sec
}

func latLonGrid(def []byte) (*radar.Grid, error) {
	if len(def) < 72 || binary.BigEndian.Uint16(def[12:]) != 0 {
		return nil, errors.New("grib: not a grid in degrees")
	}
	unit := 1e-6
	if basic, sub := binary.BigEndian.Uint32(def[38:]), binary.BigEndian.Uint32(def[42:]); basic != 0 && sub != 0 && sub != math.MaxUint32 {
		unit = float64(basic) / float64(sub)
	}
	angle := func(at int) float64 {
		v := binary.BigEndian.Uint32(def[at:])
		if v&(1<<31) != 0 {
			return -float64(v&^(1<<31)) * unit
		}
		return float64(v) * unit
	}
	nx, ny := int(binary.BigEndian.Uint32(def[30:])), int(binary.BigEndian.Uint32(def[34:]))
	lat1, lon1, lat2, lon2 := angle(46), angle(50), angle(55), angle(59)
	if nx < 2 || ny < 2 || nx > 1<<15 || ny > 1<<15 || def[71] != 0 || lat2 >= lat1 {
		return nil, fmt.Errorf("grib: unexpected grid of %d x %d, scanning mode %d", nx, ny, def[71])
	}
	if lon2 < lon1 {
		lon2 += 360
	}
	if lon1 >= 180 {
		lon1, lon2 = lon1-360, lon2-360
	}
	round := func(v float64) float64 { return math.Round(v*1e6) / 1e6 }
	return &radar.Grid{
		Nx: nx, Ny: ny, X0: round(lon1), Y0: round(lat1),
		DX: round((lon2 - lon1) / float64(nx-1)), DY: round((lat1 - lat2) / float64(ny-1)),
	}, nil
}

func unpackPNG(repr, data []byte, nx, ny int) ([]float32, error) {
	if len(repr) < 21 || len(data) < 5 {
		return nil, errors.New("grib: no data section")
	}
	data = data[5:]
	if tpl := binary.BigEndian.Uint16(repr[9:]); tpl != 41 {
		return nil, fmt.Errorf("grib: data representation %d, not PNG", tpl)
	}
	signed := func(b []byte) int {
		v := int(binary.BigEndian.Uint16(b))
		if v&0x8000 != 0 {
			return -(v & 0x7fff)
		}
		return v
	}
	reference := float64(math.Float32frombits(binary.BigEndian.Uint32(repr[11:])))
	scale := math.Pow(2, float64(signed(repr[15:]))) / math.Pow(10, float64(signed(repr[17:])))
	reference /= math.Pow(10, float64(signed(repr[17:])))

	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("grib: %w", err)
	}
	if b := img.Bounds(); b.Dx() != nx || b.Dy() != ny {
		return nil, fmt.Errorf("grib: image of %d x %d for a grid of %d x %d", b.Dx(), b.Dy(), nx, ny)
	}
	out := make([]float32, nx*ny)
	switch px := img.(type) {
	case *image.Gray16:
		for y := range ny {
			row := px.Pix[y*px.Stride:]
			for x := range nx {
				out[y*nx+x] = float32(reference + scale*float64(binary.BigEndian.Uint16(row[2*x:])))
			}
		}
	case *image.Gray:
		for y := range ny {
			row := px.Pix[y*px.Stride:]
			for x := range nx {
				out[y*nx+x] = float32(reference + scale*float64(row[x]))
			}
		}
	default:
		return nil, fmt.Errorf("grib: PNG of type %T", img)
	}
	return out, nil
}
