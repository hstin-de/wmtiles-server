package source

import (
	"fmt"
	"math"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/radar"
	"github.com/hstin-de/wmtiles-server/internal/radar/odim"
	"github.com/hstin-de/wmtiles-server/internal/radar/proj"
)

const timeout = 45 * time.Second

func decodeODIM(file []byte, t time.Time) (*radar.Frame, error) {
	c, err := odim.Read(file, nil)
	if err != nil {
		return nil, err
	}
	if c.Quantity != "DBZH" {
		return nil, fmt.Errorf("odim: quantity %q, not reflectivity", c.Quantity)
	}
	p, err := proj.Parse(c.ProjDef)
	if err != nil {
		return nil, err
	}
	west, south := p.Forward(c.LLLon, c.LLLat)
	west = math.Round(west/(c.XScale/2)) * (c.XScale / 2)
	south = math.Round(south/(c.YScale/2)) * (c.YScale / 2)
	g := &radar.Grid{
		Proj: p, Nx: c.Nx, Ny: c.Ny, DX: c.XScale, DY: c.YScale,
		X0: west + c.XScale/2, Y0: south + float64(c.Ny)*c.YScale - c.YScale/2,
	}
	dbz := c.Raw
	nodata, undetect := float32(c.NoData), float32(c.Undetect)
	gain, offset := float32(c.Gain), float32(c.Offset)
	nan := float32(math.NaN())
	for i, v := range dbz {
		switch {
		case v == nodata:
			dbz[i] = nan
		case c.HasUndetect && v == undetect:
			dbz[i] = radar.NoEcho
		default:
			dbz[i] = max(v*gain+offset, radar.NoEcho)
		}
	}
	return &radar.Frame{Time: t, Grid: g, DBZ: dbz}, nil
}
