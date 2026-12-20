package source

import (
	"testing"

	"github.com/hstin-de/wmtiles-server/internal/model"
)

const idx7 = `596:1000:d=2026121012:APCP:surface:6-7 hour acc fcst:
597:1300:d=2026121012:APCP:surface:0-7 hour acc fcst:
636:2000:d=2026121012:TCDC:entire atmosphere:7 hour fcst:
637:2500:d=2026121012:TCDC:entire atmosphere:6-7 hour ave fcst:
653:3000:d=2026121012:DSWRF:surface:6-7 hour ave fcst:
654:3900:d=2026121012:DLWRF:surface:6-7 hour ave fcst:
`

func TestGfsPick(t *testing.T) {
	names, ranges, err := gfsPick(idx7, []model.Field{
		{Name: "APCP:surface", Stat: model.Sum},
		{Name: "TCDC:entire atmosphere", Stat: model.Instant},
		{Name: "DSWRF:surface", Stat: model.Mean},
		{Name: "GUST:surface", Stat: model.Instant},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 3 {
		t.Fatalf("picked %v, want three fields", names)
	}
	if ranges[0].Off != 1000 || ranges[0].Len != 300 {
		t.Errorf("APCP: %+v", ranges[0])
	}
	if ranges[1].Off != 2000 {
		t.Errorf("TCDC: %+v", ranges[1])
	}
	if ranges[2].Off != 3000 || ranges[2].Len != 900 {
		t.Errorf("DSWRF: %+v", ranges[2])
	}
}
