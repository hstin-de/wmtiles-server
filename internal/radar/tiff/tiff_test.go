package tiff

import (
	"os"
	"testing"
)

func TestDecode(t *testing.T) {
	b, err := os.ReadFile("testdata/vmi.tif")
	if err != nil {
		t.Fatal(err)
	}
	img, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if img.Nx != 96 || img.Ny != 64 || img.West != 360000 || img.North != -54000 || img.DX != 1000 || img.DY != 1000 {
		t.Fatalf("georeference: %d x %d at %g, %g, cells of %g x %g", img.Nx, img.Ny, img.West, img.North, img.DX, img.DY)
	}
	if img.Geo[3075] != 1 || img.Geo[3080] != 12.5 || img.Geo[3081] != 42 {
		t.Fatalf("projection: %v", img.Geo)
	}
	var wet, outside int
	var sum float64
	for _, v := range img.Data {
		switch {
		case v > 0:
			wet++
			sum += float64(v)
		case v == -9999:
			outside++
		}
	}
	if wet != 3621 || outside != 29 || sum != 88968.5 {
		t.Errorf("%d cells with an echo, %d outside, sum %g", wet, outside, sum)
	}
	if img.Data[10*96+20] != 28 || img.Data[63*96+95] != 10.5 || img.Data[0] != -9998 {
		t.Errorf("single cells: %g %g %g", img.Data[10*96+20], img.Data[63*96+95], img.Data[0])
	}
}

func TestDecodeRejects(t *testing.T) {
	b, err := os.ReadFile("testdata/vmi.tif")
	if err != nil {
		t.Fatal(err)
	}
	for _, cut := range []int{0, 7, 100, len(b) / 2} {
		if _, err := Decode(b[:cut]); err == nil {
			t.Errorf("a file cut to %d bytes is read without an error", cut)
		}
	}
}
