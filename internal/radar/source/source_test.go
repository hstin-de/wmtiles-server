package source

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"math"
	"os"
	"testing"
	"time"

	"github.com/hstin-de/wmtiles-server/internal/radar"
	"github.com/hstin-de/wmtiles-server/internal/radar/tiff"
)

var at = time.Date(2026, 12, 11, 17, 30, 0, 0, time.UTC)

func TestDecodeODIM(t *testing.T) {
	file, err := os.ReadFile("../odim/testdata/wn.h5")
	if err != nil {
		t.Fatal(err)
	}
	f, err := decodeODIM(file, at)
	if err != nil {
		t.Fatal(err)
	}
	g := f.Grid
	if g.Nx != 1100 || g.Ny != 1200 || g.DX != 1000 || g.DY != 1000 || g.X0 != 0 || g.Y0 != 0 {
		t.Fatalf("grid %d x %d, first cell at %g, %g", g.Nx, g.Ny, g.X0, g.Y0)
	}
	if lon, lat := g.Degrees(-0.5, 1199.5); math.Abs(lon-3.56699) > 1e-4 || math.Abs(lat-45.6964) > 1e-4 {
		t.Errorf("south-west corner at %g, %g", lon, lat)
	}
	if lon, lat := g.Degrees(1099.5, -0.5); math.Abs(lon-18.7316) > 1e-4 || math.Abs(lat-55.8454) > 1e-4 {
		t.Errorf("north-east corner at %g, %g", lon, lat)
	}
	var outside, echo int
	for _, v := range f.DBZ {
		switch {
		case v != v:
			outside++
		case v < radar.NoEcho || v > 80:
			t.Fatalf("a cell has %g dBZ", v)
		case v > radar.NoEcho:
			echo++
		}
	}
	if outside < 100000 || echo < 10000 {
		t.Errorf("%d cells outside the coverage, %d with an echo", outside, echo)
	}
}

func TestItalyFrame(t *testing.T) {
	file, err := os.ReadFile("../tiff/testdata/vmi.tif")
	if err != nil {
		t.Fatal(err)
	}
	img, err := tiff.Decode(file)
	if err != nil {
		t.Fatal(err)
	}
	f, err := italyFrame(img, at)
	if err != nil {
		t.Fatal(err)
	}
	g := f.Grid
	if lon, lat := g.Degrees(-0.5, -0.5); math.Abs(lon-16.8066375) > 1e-6 || math.Abs(lat-41.4331188) > 1e-6 {
		t.Errorf("north-west corner at %g, %g", lon, lat)
	}
	var outside int
	for _, v := range f.DBZ {
		if v != v {
			outside++
		} else if v < radar.NoEcho {
			t.Fatalf("a cell has %g dBZ", v)
		}
	}
	if outside != 29 || f.DBZ[10*96+20] != 28 || f.DBZ[0] != radar.NoEcho {
		t.Errorf("%d cells outside, single cells %g and %g", outside, f.DBZ[10*96+20], f.DBZ[0])
	}
}

func grib(nx, ny int, lat1, lon1, step float64, pixels []uint16) []byte {
	micro := func(deg float64) uint32 { return uint32(math.Round(deg * 1e6)) }
	grid := make([]byte, 72)
	binary.BigEndian.PutUint32(grid, 72)
	grid[4] = 3
	binary.BigEndian.PutUint32(grid[30:], uint32(nx))
	binary.BigEndian.PutUint32(grid[34:], uint32(ny))
	binary.BigEndian.PutUint32(grid[46:], micro(lat1))
	binary.BigEndian.PutUint32(grid[50:], micro(lon1))
	binary.BigEndian.PutUint32(grid[55:], micro(lat1-float64(ny-1)*step))
	binary.BigEndian.PutUint32(grid[59:], micro(lon1+float64(nx-1)*step))

	repr := make([]byte, 21)
	binary.BigEndian.PutUint32(repr, 21)
	repr[4] = 5
	binary.BigEndian.PutUint16(repr[9:], 41)
	binary.BigEndian.PutUint32(repr[11:], math.Float32bits(-9990))
	binary.BigEndian.PutUint16(repr[17:], 1)
	repr[19] = 16

	img := image.NewGray16(image.Rect(0, 0, nx, ny))
	for i, p := range pixels {
		binary.BigEndian.PutUint16(img.Pix[2*i:], p)
	}
	var packed bytes.Buffer
	png.Encode(&packed, img)
	data := make([]byte, 5, 5+packed.Len())
	binary.BigEndian.PutUint32(data, uint32(5+packed.Len()))
	data[4] = 7
	data = append(data, packed.Bytes()...)

	msg := []byte{'G', 'R', 'I', 'B', 0, 0, 209, 2, 0, 0, 0, 0, 0, 0, 0, 0}
	ident := make([]byte, 21)
	binary.BigEndian.PutUint32(ident, 21)
	ident[4] = 1
	for _, sec := range [][]byte{ident, grid, repr, data, []byte("7777")} {
		msg = append(msg, sec...)
	}
	binary.BigEndian.PutUint64(msg[8:], uint64(len(msg)))
	return msg
}

func TestMRMSFrame(t *testing.T) {
	pixels := []uint16{0, 9000, 10345, 9995, 9960, 9000}
	f, err := mrmsFrame(grib(3, 2, 54.995, 230.005, 0.01, pixels), at)
	if err != nil {
		t.Fatal(err)
	}
	g := f.Grid
	if g.Nx != 3 || g.Ny != 2 || g.X0 != -129.995 || g.Y0 != 54.995 || g.DX != 0.01 || g.DY != 0.01 || g.Proj != nil {
		t.Fatalf("grid %+v", g)
	}
	want := []float32{float32(math.NaN()), 0, 35.5, 0.5, 0, 0}
	for i, w := range want {
		if v := f.DBZ[i]; v != w && (v == v || w == w) {
			t.Errorf("cell %d has %g dBZ, want %g", i, v, w)
		}
	}

	if _, err := mrmsFrame([]byte("GRIB\x00\x00\x00\x01"), at); err == nil {
		t.Error("a message of GRIB edition 1 is read")
	}
	msg := grib(3, 2, 54.995, 230.005, 0.01, pixels)
	if _, err := mrmsFrame(msg[:len(msg)-40], at); err == nil {
		t.Error("a message cut short is read")
	}
}
