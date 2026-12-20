package proj

import (
	"math"
	"testing"
)

func TestAgainstPROJ(t *testing.T) {
	cases := []struct {
		def            string
		lon, lat, x, y float64
	}{
		{"+proj=stere +lat_ts=60 +lat_0=90 +lon_0=10 +x_0=543196.83521776402 +y_0=3622588.8619310022 +units=m +a=6378137 +b=6356752.3142451802 +no_defs", 10, 51, 543196.8352, -600143.1425},
		{"+proj=stere +lat_ts=60 +lat_0=90 +lon_0=10 +x_0=543196.83521776402 +y_0=3622588.8619310022 +units=m +a=6378137 +b=6356752.3142451802 +no_defs", 3.56699, 45.6964, -500.7337, -1199503.0039},
		{"+proj=stere +lat_ts=60 +lat_0=90 +lon_0=10 +x_0=543196.83521776402 +y_0=3622588.8619310022 +units=m +a=6378137 +b=6356752.3142451802 +no_defs", 13.4, 52.52, 783149.8987, -416280.6613},
		{"+proj=laea +lat_0=55.0 +lon_0=10.0 +x_0=1950000.0 +y_0=-2100000.0 +units=m +ellps=WGS84", 10, 51, 1950000.0000, -2545070.5768},
		{"+proj=laea +lat_0=55.0 +lon_0=10.0 +x_0=1950000.0 +y_0=-2100000.0 +units=m +ellps=WGS84", -10.4346, 31.7462, -2.5292, -4400001.0260},
		{"+proj=laea +lat_0=55.0 +lon_0=10.0 +x_0=1950000.0 +y_0=-2100000.0 +units=m +ellps=WGS84", 57.812, 67.621, 3800003.9725, -2.1159},
		{"+proj=laea +lat_0=55.0 +lon_0=10.0 +x_0=1950000.0 +y_0=-2100000.0 +units=m +ellps=WGS84", -5, 36, 589274.1249, -4064620.6041},
		{"+proj=tmerc +lat_0=42 +lon_0=12.5 +k=1 +x_0=0 +y_0=0 +ellps=WGS84", 4.523392, 47.570861, -599999.9728, 649999.8659},
		{"+proj=tmerc +lat_0=42 +lon_0=12.5 +k=1 +x_0=0 +y_0=0 +ellps=WGS84", 19.072878, 35.065086, 599999.9913, -749999.9760},
		{"+proj=tmerc +lat_0=42 +lon_0=12.5 +k=1 +x_0=0 +y_0=0 +ellps=WGS84", 7, 45, -433657.7811, 348048.0467},
	}
	for _, c := range cases {
		p, err := Parse(c.def)
		if err != nil {
			t.Fatal(err)
		}
		x, y := p.Forward(c.lon, c.lat)
		if math.Abs(x-c.x) > 0.01 || math.Abs(y-c.y) > 0.01 {
			t.Errorf("%.20s forward(%g, %g) = %.4f, %.4f, PROJ has %.4f, %.4f", c.def, c.lon, c.lat, x, y, c.x, c.y)
		}
		lon, lat := p.Inverse(c.x, c.y)
		if math.Abs(lon-c.lon) > 1e-7 || math.Abs(lat-c.lat) > 1e-7 {
			t.Errorf("%.20s inverse(%g, %g) = %.8f, %.8f, want %g, %g", c.def, c.x, c.y, lon, lat, c.lon, c.lat)
		}
	}
}

func TestParseRejects(t *testing.T) {
	for _, def := range []string{"+proj=merc", "+proj=stere +lat_0=-90", "+proj=laea +ellps=bessel", "+proj=laea +lat_0=x"} {
		if _, err := Parse(def); err == nil {
			t.Errorf("%q: no error", def)
		}
	}
}
