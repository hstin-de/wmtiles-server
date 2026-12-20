package odim

import (
	"os"
	"testing"
	"time"
)

func TestRead(t *testing.T) {
	b, err := os.ReadFile("testdata/wn.h5")
	if err != nil {
		t.Fatal(err)
	}
	c, err := Read(b, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Nx != 1100 || c.Ny != 1200 || c.XScale != 1000 || c.YScale != 1000 {
		t.Fatalf("grid: %d x %d cells of %g x %g", c.Nx, c.Ny, c.XScale, c.YScale)
	}
	if want := time.Date(2026, 12, 11, 17, 30, 0, 0, time.UTC); !c.Time.Equal(want) {
		t.Errorf("time %s", c.Time)
	}
	if c.Quantity != "DBZH" || c.NoData != 65535 || !c.HasUndetect || c.Undetect != 0 {
		t.Errorf("quantity %q, nodata %g, undetect %g", c.Quantity, c.NoData, c.Undetect)
	}
	var outside, echo int
	for _, v := range c.Raw {
		switch {
		case float64(v) == c.NoData:
			outside++
		case float64(v) != c.Undetect:
			echo++
		}
	}
	if outside == 0 || echo == 0 || outside+echo >= len(c.Raw) {
		t.Errorf("%d cells outside and %d with an echo of %d", outside, echo, len(c.Raw))
	}
	if _, err := Read(b[:len(b)/2], nil); err == nil {
		t.Error("half a file is read without an error")
	}
}
