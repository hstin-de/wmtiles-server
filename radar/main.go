package main

import (
	"log"

	"github.com/hstin-de/wmtiles-server/internal/radar"
	"github.com/hstin-de/wmtiles-server/internal/radar/source"
)

var archives = []*radar.Archive{
	{
		Name: "europe",
		Regions: []*radar.Region{
			{Name: "Germany", Source: source.DWD(), Rim: 30},
			{Name: "Europe", Source: source.OPERA(), Fill: []radar.Source{source.Italy()}},
		},
	},
	{
		Name: "usa",
		Regions: []*radar.Region{
			{Name: "Contiguous States", Source: source.MRMS("CONUS")},
			{Name: "Alaska", Source: source.MRMS("ALASKA")},
			{Name: "Hawaii", Source: source.MRMS("HAWAII")},
			{Name: "Caribbean", Source: source.MRMS("CARIB")},
			{Name: "Guam", Source: source.MRMS("GUAM")},
		},
	},
}

func main() {
	if err := radar.Run(archives); err != nil {
		log.Fatal(err)
	}
}
