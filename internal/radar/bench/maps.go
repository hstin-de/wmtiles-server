package bench

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/area"
	"github.com/hstin-de/wmtiles-server/internal/radar"
)

var mapLeads = []int{15, 30, 60, 90, 120}

const mapsKept = 7 * 24 * time.Hour

func (b *bench) mapFile(name string, t time.Time, minutes int) string {
	file := "observed.gz"
	if minutes > 0 {
		file = fmt.Sprintf("%s-%03d.gz", name, minutes)
	}
	return filepath.Join(b.dir, "map", stamp(t), file)
}

func (b *bench) saveMap(name string, t time.Time, minutes int, field []float32, g *radar.Grid) error {
	raw := make([]byte, 4+len(field))
	binary.LittleEndian.PutUint16(raw[0:], uint16(g.Nx))
	binary.LittleEndian.PutUint16(raw[2:], uint16(g.Ny))
	for i, v := range field {
		switch {
		case v != v:
			raw[4+i] = 0
		case v < 5:
			raw[4+i] = 1
		default:
			raw[4+i] = uint8(min(v, 255))
		}
	}
	var buf bytes.Buffer
	z, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return err
	}
	if _, err := z.Write(raw); err != nil {
		return err
	}
	if err := z.Close(); err != nil {
		return err
	}
	return writeFile(b.mapFile(name, t, minutes), buf.Bytes())
}

var (
	bordersMu   sync.Mutex
	bordersGrid radar.Grid
	bordersJSON []byte
)

func bordersOn(g *radar.Grid) ([]byte, error) {
	bordersMu.Lock()
	defer bordersMu.Unlock()
	if bordersJSON != nil && bordersGrid.Same(g) {
		return bordersJSON, nil
	}
	const margin = 50
	inside := func(x, y float64) bool {
		return x > -margin && y > -margin && x < float64(g.Nx+margin) && y < float64(g.Ny+margin)
	}
	lines := [][]float64{}
	for _, ring := range area.Borders() {
		var line []float64
		end := func() {
			if len(line) >= 4 {
				lines = append(lines, line)
			}
			line = nil
		}
		for p := 0; p+1 < len(ring); p += 2 {
			x, y := g.Position(ring[p], ring[p+1])
			if !inside(x, y) {
				end()
				continue
			}
			x, y = math.Round(x*10)/10, math.Round(y*10)/10
			if n := len(line); n > 0 {
				dx, dy := x-line[n-2], y-line[n-1]
				if dx*dx+dy*dy < 1 {
					continue
				}
			}
			line = append(line, x, y)
		}
		end()
	}
	out, err := json.Marshal(lines)
	if err != nil {
		return nil, err
	}
	bordersGrid, bordersJSON = *g, slices.Clip(out)
	return out, nil
}
