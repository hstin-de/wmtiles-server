package nowcast

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

func TestTransformRoundTrip(t *testing.T) {
	for _, nx := range []int{95, 96} {
		testRoundTrip(t, nx, 60)
	}
}
func testRoundTrip(t *testing.T, nx, ny int) {
	t.Helper()
	p := plan(nx, ny)
	spec := allocComplex(p.bins())
	in := realView(spec)
	defer freeComplex(spec)
	want := make([]float32, nx*ny)
	for i := range want {
		want[i] = rand.Float32()
	}
	for y := range ny {
		copy(in[y*p.stride():], want[y*nx:(y+1)*nx])
	}
	p.spectrum(spec)
	var sum float64
	for _, v := range want {
		sum += float64(v)
	}
	if d := math.Abs(float64(real(spec[0])) - sum); d > 1e-2 {
		t.Errorf("the first bin is %g, the sum of the field %g", real(spec[0]), sum)
	}
	back := p.field(spec)
	for i := range want {
		v := back[(i/nx)*p.stride()+i%nx]
		if d := math.Abs(float64(v)/float64(nx*ny) - float64(want[i])); d > 1e-5 {
			t.Fatalf("cell %d comes back as %g, was %g", i, v/float32(nx*ny), want[i])
		}
	}
}

func TestSmooth(t *testing.T) {
	for n, want := range map[int]int{1: 1, 11: 12, 4400: 4410, 3800: 3840, 7000: 7000, 1031: 1050} {
		if got := smooth(n); got != want {
			t.Errorf("smooth(%d) = %d, want %d", n, got, want)
		}
	}
}

func BenchmarkContinent(b *testing.B) {
	nx, ny := smooth(3800+64), smooth(4400+64)
	t0 := time.Now()
	p := plan(nx, ny)
	b.Logf("%d x %d planned in %s", nx, ny, time.Since(t0).Round(time.Millisecond))
	spec := allocComplex(p.bins())
	defer freeComplex(spec)
	in := realView(spec)
	for i := range in {
		in[i] = rand.Float32()
	}
	b.ResetTimer()
	for range b.N {
		p.spectrum(spec)
		p.field(spec)
	}
}
