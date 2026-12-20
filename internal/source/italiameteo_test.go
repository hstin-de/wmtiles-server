package source

import (
	"testing"
	"time"
)

func TestGrib2Length(t *testing.T) {
	head := []byte{'G', 'R', 'I', 'B', 0xff, 0xff, 0, 2, 0, 0, 0, 0, 0, 0x11, 0xad, 0x1c}
	if n, err := grib2Length(head); err != nil || n != 1158428 {
		t.Errorf("length %d, %v", n, err)
	}
	for name, bad := range map[string][]byte{
		"short":       head[:10],
		"no GRIB":     append([]byte("GRIX"), head[4:]...),
		"edition 1":   append(append([]byte{}, head[:7]...), append([]byte{1}, head[8:]...)...),
		"zero length": append(append([]byte{}, head[:8]...), make([]byte, 8)...),
	} {
		if _, err := grib2Length(bad); err == nil {
			t.Errorf("%s: taken for a message", name)
		}
	}
	s := ItaliaMeteo().(*italiaMeteo)
	want := "https://meteohub.agenziaitaliameteo.it/nwp/ICON-2I_SURFACE_PRESSURE_LEVELS/2026121100/T_2M/ICON_2I_SURFACE_PRESSURE_LEVELS_2026121100_heightAboveGround-2.grib"
	if got := s.url("T_2M/heightAboveGround-2", time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)); got != want {
		t.Errorf("url %s", got)
	}
}
