package places

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hstin-de/wmtiles/encoder"
)

const (
	zoneRelease = "2026f"
	zoneURL     = "https://github.com/evansiroky/timezone-boundary-builder/releases/download/" + zoneRelease + "/timezones-with-oceans.geojson.zip"
	zoneStep    = 0.0025
)

type zone struct {
	code                     int
	polygons                 [][][][2]float64
	west, south, east, north float64
}

func loadZones(ctx context.Context, dir string) ([]string, []zone, error) {
	path := filepath.Join(dir, "timezones-with-oceans-"+zoneRelease+".geojson.zip")
	if _, err := os.Stat(path); err != nil {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, nil, err
		}
		body, err := get(ctx, zoneURL)
		if err != nil {
			return nil, nil, err
		}
		defer body.Close()
		f, err := os.Create(path + ".part")
		if err != nil {
			return nil, nil, err
		}
		if _, err := io.Copy(f, body); err != nil {
			f.Close()
			return nil, nil, err
		}
		if err := f.Close(); err != nil {
			return nil, nil, err
		}
		if err := os.Rename(path+".part", path); err != nil {
			return nil, nil, err
		}
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, nil, err
	}
	defer zr.Close()
	var doc struct {
		Features []struct {
			Properties struct {
				TZID string `json:"tzid"`
			} `json:"properties"`
			Geometry struct {
				Type        string          `json:"type"`
				Coordinates json.RawMessage `json:"coordinates"`
			} `json:"geometry"`
		} `json:"features"`
	}
	for _, f := range zr.File {
		if !strings.HasSuffix(f.Name, "json") {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return nil, nil, err
		}
		err = json.NewDecoder(r).Decode(&doc)
		r.Close()
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", f.Name, err)
		}
	}
	if len(doc.Features) == 0 {
		return nil, nil, fmt.Errorf("%s: no time zones", path)
	}
	var names []string
	for _, f := range doc.Features {
		names = append(names, f.Properties.TZID)
	}
	slices.Sort(names)
	names = slices.Compact(names)
	zones := make([]zone, 0, len(doc.Features))
	for _, f := range doc.Features {
		z := zone{code: slices.Index(names, f.Properties.TZID), west: math.Inf(1), south: math.Inf(1), east: math.Inf(-1), north: math.Inf(-1)}
		switch f.Geometry.Type {
		case "Polygon":
			var p [][][2]float64
			if err := json.Unmarshal(f.Geometry.Coordinates, &p); err != nil {
				return nil, nil, fmt.Errorf("%s: %w", f.Properties.TZID, err)
			}
			z.polygons = [][][][2]float64{p}
		case "MultiPolygon":
			if err := json.Unmarshal(f.Geometry.Coordinates, &z.polygons); err != nil {
				return nil, nil, fmt.Errorf("%s: %w", f.Properties.TZID, err)
			}
		default:
			return nil, nil, fmt.Errorf("%s: geometry %s", f.Properties.TZID, f.Geometry.Type)
		}
		for _, p := range z.polygons {
			for _, pt := range p[0] {
				z.west, z.east = min(z.west, pt[0]), max(z.east, pt[0])
				z.south, z.north = min(z.south, pt[1]), max(z.north, pt[1])
			}
		}
		zones = append(zones, z)
	}
	return names, zones, nil
}

func rasterize(zones []zone, south, west int) (encoder.RawGridSpec, []float32) {
	n := int(math.Round(10 / zoneStep))
	nx, ny := n+1, n+1
	north := float64(south + 10)
	vals := make([]float32, nx*ny)
	for i := range vals {
		vals[i] = float32(math.NaN())
	}
	lat := func(j int) float64 { return math.Max(math.Min(north-float64(j)*zoneStep, 90-1e-9), -90+1e-9) }
	lon := func(i int) float64 { return math.Max(math.Min(float64(west)+float64(i)*zoneStep, 180-1e-9), -180+1e-9) }
	rows := make([][]float64, ny)
	for _, z := range zones {
		if z.east < float64(west) || z.west > float64(west+10) || z.north < float64(south) || z.south > north {
			continue
		}
		for _, p := range z.polygons {
			for j := range rows {
				rows[j] = rows[j][:0]
			}
			for _, ring := range p {
				for k := 1; k < len(ring); k++ {
					a, b := ring[k-1], ring[k]
					lo, hi := math.Min(a[1], b[1]), math.Max(a[1], b[1])
					if lo == hi || hi < float64(south) || lo > north {
						continue
					}
					j0 := max(int(math.Floor((north-hi)/zoneStep)), 0)
					j1 := min(int(math.Ceil((north-lo)/zoneStep)), ny-1)
					for j := j0; j <= j1; j++ {
						y := lat(j)
						if y < lo || y >= hi {
							continue
						}
						rows[j] = append(rows[j], a[0]+(y-a[1])*(b[0]-a[0])/(b[1]-a[1]))
					}
				}
			}
			for j, xs := range rows {
				if len(xs) < 2 {
					continue
				}
				slices.Sort(xs)
				for k := 0; k+1 < len(xs); k += 2 {
					i0 := max(int(math.Ceil((xs[k]-float64(west))/zoneStep))-1, 0)
					i1 := min(int(math.Floor((xs[k+1]-float64(west))/zoneStep))+1, nx-1)
					for i := i0; i <= i1; i++ {
						if x := lon(i); x >= xs[k] && x < xs[k+1] {
							vals[j*nx+i] = float32(z.code)
						}
					}
				}
			}
		}
	}
	return encoder.RawGridSpec{
		Series: "timezone", Nx: nx, Ny: ny, Lat0: north, Lon0: float64(west),
		DY: -zoneStep, DX: zoneStep, Precision: 1,
		Provider: "timezone-boundary-builder", Model: zoneRelease,
	}, vals
}
