package nowcast

import (
	"math"
	"math/rand/v2"
	"sync"
	"testing"
)

type storms struct {
	x, y, size, peak []float64
	u, v             float64
}

func newStorms(n, nx, ny int, u, v float64) *storms {
	r := rand.New(rand.NewPCG(1, 2))
	s := &storms{u: u, v: v}
	for range n {
		s.x = append(s.x, r.Float64()*float64(nx))
		s.y = append(s.y, r.Float64()*float64(ny))
		s.size = append(s.size, 4+r.Float64()*14)
		s.peak = append(s.peak, 20+r.Float64()*35)
	}
	return s
}

func (s *storms) frame(nx, ny int, step float64) []float32 {
	out := make([]float32, nx*ny)
	for i := range s.x {
		cx, cy := s.x[i]+s.u*step, s.y[i]+s.v*step
		reach := int(4 * s.size[i])
		for y := max(int(cy)-reach, 0); y < min(int(cy)+reach, ny); y++ {
			for x := max(int(cx)-reach, 0); x < min(int(cx)+reach, nx); x++ {
				d2 := (float64(x)-cx)*(float64(x)-cx) + (float64(y)-cy)*(float64(y)-cy)
				v := float32(s.peak[i] * math.Exp(-d2/(2*s.size[i]*s.size[i])))
				out[y*nx+x] = max(out[y*nx+x], v)
			}
		}
	}
	for i, v := range out {
		if v < Threshold {
			out[i] = 0
		}
	}
	return out
}

func TestEstimateFindsTheMotion(t *testing.T) {
	const nx, ny = 600, 480
	for _, c := range []struct{ u, v float64 }{{3.2, -1.6}, {-0.4, 0.7}, {9, 6}, {0, 0}} {
		s := newStorms(60, nx, ny, c.u, c.v)
		frames := [][]float32{s.frame(nx, ny, -3), s.frame(nx, ny, -2), s.frame(nx, ny, -1), s.frame(nx, ny, 0)}
		m := estimateFrames(frames, nx, ny, 1)
		var worst float64
		for i := range m.U {
			worst = max(worst, math.Hypot(float64(m.U[i])-c.u, float64(m.V[i])-c.v))
		}
		if worst > 0.15 {
			t.Errorf("motion %g, %g: off by up to %.2f cells per step", c.u, c.v, worst)
		}
	}
}

func TestLeadMovesTheEchoes(t *testing.T) {
	const nx, ny, steps = 600, 480, 12
	s := newStorms(60, nx, ny, 3.2, -1.6)
	frames := [][]float32{s.frame(nx, ny, -2), s.frame(nx, ny, -1), s.frame(nx, ny, 0)}
	n := fromFrames(frames, nx, ny, 1, steps, nil)
	defer n.Close()
	out := make([]float32, nx*ny)
	for _, k := range []int{1, 6, 12} {
		n.Lead(k, Identity(nx, ny), out)
		truth := s.frame(nx, ny, float64(k))
		still := frames[2]
		var errMoved, errStill float64
		var cells int
		for i, v := range out {
			if v != v {
				continue
			}
			cells++
			errMoved += math.Abs(float64(v - truth[i]))
			errStill += math.Abs(float64(still[i] - truth[i]))
		}
		if cells < nx*ny*3/4 {
			t.Fatalf("lead %d: only %d cells have a value", k, cells)
		}
		if errMoved > errStill/5 {
			t.Errorf("lead %d: mean error %.3f dBZ, a frame that stands still has %.3f", k, errMoved/float64(cells), errStill/float64(cells))
		}
	}
}

func TestLeadWithoutHistory(t *testing.T) {
	const nx, ny = 200, 160
	s := newStorms(12, nx, ny, 0, 0)
	frame := s.frame(nx, ny, 0)
	for i := range 20 * nx {
		frame[i] = nan
	}
	n := fromFrames([][]float32{frame}, nx, ny, 1, 3, nil)
	defer n.Close()
	out := make([]float32, nx*ny)
	n.Lead(3, Identity(nx, ny), out)
	for i, v := range out {
		if want := frame[i]; (v != v) != (want != want) || (v == v && v != want) {
			t.Fatalf("cell %d is %g, was %g", i, v, want)
		}
	}

	dry := make([]float32, nx*ny)
	n = fromFrames([][]float32{dry, dry, dry}, nx, ny, 1, 3, nil)
	defer n.Close()
	n.Lead(2, Identity(nx, ny), out)
	for i, v := range out {
		if v != 0 {
			t.Fatalf("cell %d of a dry forecast is %g", i, v)
		}
	}
}

func TestLeadWithKnownMotion(t *testing.T) {
	const nx, ny = 600, 480
	s := newStorms(60, nx, ny, 3.2, -1.6)
	before := fromFrames([][]float32{s.frame(nx, ny, -3), s.frame(nx, ny, -2), s.frame(nx, ny, -1)}, nx, ny, 1, 6, nil)
	defer before.Close()
	n := fromFrames([][]float32{s.frame(nx, ny, 0)}, nx, ny, 1, 6, before.Motion())
	defer n.Close()
	out := make([]float32, nx*ny)
	n.Lead(6, Identity(nx, ny), out)
	truth, still := s.frame(nx, ny, 6), s.frame(nx, ny, 0)
	var errMoved, errStill float64
	for i, v := range out {
		if v == v {
			errMoved += math.Abs(float64(v - truth[i]))
			errStill += math.Abs(float64(still[i] - truth[i]))
		}
	}
	if errMoved > errStill/5 {
		t.Errorf("error %.0f with the known motion, %.0f standing still", errMoved, errStill)
	}
}

func TestLeadFadesWhatDoesNotLast(t *testing.T) {
	const nx, ny, steps = 400, 320, 12
	r := rand.New(rand.NewPCG(3, 4))
	lasting := newStorms(10, nx, ny, 0, 0)
	for i := range lasting.size {
		lasting.size[i] = 30
	}
	var frames [][]float32
	for range 3 {
		f := lasting.frame(nx, ny, 0)
		for range 300 {
			x, y := 2+r.IntN(nx-4), 2+r.IntN(ny-4)
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					f[(y+dy)*nx+x+dx] = 45
				}
			}
		}
		frames = append(frames, f)
	}
	n := fromFrames(frames, nx, ny, 1, steps, nil)
	defer n.Close()
	out := make([]float32, nx*ny)
	n.Lead(steps, Identity(nx, ny), out)
	clean := lasting.frame(nx, ny, 0)
	var errOut, errNewest float64
	for i, v := range out {
		errOut += math.Abs(float64(v - clean[i]))
		errNewest += math.Abs(float64(frames[2][i] - clean[i]))
	}
	if errOut > errNewest*0.8 {
		t.Errorf("the forecast is %.0f away from the lasting echoes, the newest frame %.0f", errOut, errNewest)
	}
}

func TestSettleKeepsTheModelFromSwinging(t *testing.T) {
	for _, g1 := range []float64{0, 0.001, 0.16, 0.5, 0.9, 0.999} {
		for _, g2 := range []float64{-0.5, 0, 0.3, 0.99} {
			s := settle(g1, g2)
			if s < g2 {
				t.Errorf("settle(%v, %v) = %v lowers the correlation", g1, g2, s)
			}
			phi1 := g1 * (1 - s) / (1 - g1*g1)
			phi2 := (s - g1*g1) / (1 - g1*g1)
			if phi1*phi1+4*phi2 < -1e-9 {
				t.Errorf("settle(%v, %v) = %v: the model swings", g1, g2, s)
			}
		}
	}
	if s := settle(0.9, 0.8); s != 0.8 {
		t.Errorf("settle(0.9, 0.8) = %v, want 0.8", s)
	}
}

func detail(v []float32, nx, ny int) (sum float64) {
	for y := 1; y < ny; y++ {
		for x := 1; x < nx; x++ {
			i := y*nx + x
			if v[i] != v[i] || v[i-1] != v[i-1] || v[i-nx] != v[i-nx] {
				continue
			}
			sum += math.Abs(float64(v[i]-v[i-1])) + math.Abs(float64(v[i]-v[i-nx]))
		}
	}
	return sum
}

func TestLeadKeepsTheDetail(t *testing.T) {
	const nx, ny, steps = 600, 480, 12
	s := newStorms(60, nx, ny, 3.2, -1.6)
	frames := [][]float32{s.frame(nx, ny, -3), s.frame(nx, ny, -2), s.frame(nx, ny, -1), s.frame(nx, ny, 0)}
	n := fromFrames(frames, nx, ny, 1, steps, nil)
	defer n.Close()
	out := make([]float32, nx*ny)
	n.Lead(steps, Identity(nx, ny), out)
	got, want := detail(out, nx, ny), detail(frames[3], nx, ny)
	if got < 0.8*want {
		t.Errorf("the frame %d steps ahead has %.0f%% of the detail of the newest", steps, 100*got/want)
	}
}

func TestLeadFollowsTheTrend(t *testing.T) {
	const nx, ny, steps = 400, 320, 12
	s := &storms{x: []float64{100, 300}, y: []float64{160, 160}, size: []float64{30, 30}, peak: []float64{24.5, 35.5}}
	var frames [][]float32
	for range 4 {
		frames = append(frames, s.frame(nx, ny, 0))
		s.peak[0] += 1.5
		s.peak[1] -= 1.5
	}
	n := fromFrames(frames, nx, ny, 1, steps, nil)
	defer n.Close()
	out := make([]float32, nx*ny)
	n.Lead(steps, Identity(nx, ny), out)
	grew, faded := out[160*nx+100], out[160*nx+300]
	if grew < faded+2 {
		t.Errorf("%d steps ahead the echo that grew has %.1f dBZ and the one that faded %.1f", steps, grew, faded)
	}
	var most float32
	for _, v := range out {
		most = max(most, v)
	}
	if most > 29.5 {
		t.Errorf("the strongest cell has %.1f dBZ, the newest frame has none above 29", most)
	}
}

func TestCubicStaysBetweenItsNeighbours(t *testing.T) {
	const n = 8
	field := make([]float32, n*n)
	field[3*n+3] = 50
	field[3*n+4] = 20
	for _, f := range [][2]float32{{0, 0}, {0.25, 0.5}, {0.5, 0.5}, {0.9, 0.1}} {
		got := cubic(field, n, 3, 3, f[0], f[1])
		if got < 0 || got > 50 {
			t.Errorf("at %v: %v is outside what the four cells around have", f, got)
		}
	}
	if got := cubic(field, n, 3, 3, 0, 0); got != 50 {
		t.Errorf("on a cell: %v, want its value 50", got)
	}
}

func TestBoxFilters(t *testing.T) {
	const nx, ny = 1031, 67
	src, dst := newRaster(nx, ny), newRaster(nx, ny)
	for i := range src.v {
		src.v[i] = float32(i % 17)
	}
	for _, k := range []int{1, 34, 160, 1033} {
		for _, vertical := range []bool{false, true} {
			if vertical {
				boxCols(src, dst, k)
			} else {
				boxRows(src, dst, k)
			}
			for i, got := range dst.v {
				x, n, stride := i%nx, nx, 1
				if vertical {
					x, n, stride = i/nx, ny, nx
				}
				var sum float32
				for j := max(0, x-k); j <= min(n-1, x+k); j++ {
					sum += src.v[i+(j-x)*stride]
				}
				if want := sum * (1 / float32(2*k+1)); got != want {
					t.Fatalf("vertical %t radius %d cell %d: got %g, want %g", vertical, k, i, got, want)
				}
			}
		}
	}
}

func TestCubicDryNextToGap(t *testing.T) {
	field := make([]float32, 16)
	for i := range field {
		field[i] = nan
		if got := cubic(field, 4, 1, 1, 0.2, 0.8); got == got {
			t.Fatalf("gap at %d lost", i)
		}
		field[i] = 0
	}
}

func TestReusedHistoryBuffer(t *testing.T) {
	const nx, ny = 283, 181
	storms := newStorms(8, nx, ny, 2.4, -1.2)
	frames := make([][]float32, HistoryFrames)
	for i := range frames {
		frames[i] = storms.frame(nx, ny, float64(i))
		for j := 0; j < nx*ny; j += 97 {
			frames[i][j] = nan
		}
	}
	last := len(frames) - 1
	buf := make([]float32, nx*ny)
	read := func(back int) ([]float32, error) {
		copy(buf, frames[last-back])
		return buf, nil
	}
	want := fromFrames(frames, nx, ny, 1, 24, nil)
	defer want.Close()
	got, err := New(frames[last], last, read, nx, ny, 1, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	clear(buf)
	m := Identity(nx, ny)
	a, b := make([]float32, nx*ny), make([]float32, nx*ny)
	for _, k := range []int{1, 12, 24} {
		want.Lead(k, m, a)
		got.Lead(k, m, b)
		for i, v := range a {
			if (v != v) != (b[i] != b[i]) || math.Abs(float64(v-b[i])) > 1e-4 {
				t.Fatalf("step %d cell %d: got %g, want %g", k, i, b[i], v)
			}
		}
	}
}

func TestLineMax(t *testing.T) {
	for _, stride := range []int{1, 7} {
		for n := 1; n <= 64; n++ {
			src, dst := make([]float32, n*stride), make([]float32, n*stride)
			for i := range n {
				src[i*stride] = float32(i * 17 % 23)
				if i%5 == 1 {
					src[i*stride] = nan
				}
			}
			for _, r := range []int{0, 1, 3, 9, 36, 70} {
				lineMax(dst, src, n, stride, r)
				for i := range n {
					var want float32
					for j := max(0, i-r); j <= min(n-1, i+r); j++ {
						if v := src[j*stride]; v > want {
							want = v
						}
					}
					if got := dst[i*stride]; got != want {
						t.Fatalf("n=%d stride=%d r=%d i=%d: got %g, want %g", n, stride, r, i, got, want)
					}
				}
			}
		}
	}
}

func TestFirstLeadIndependentOfHorizon(t *testing.T) {
	const nx, ny = 240, 192
	s := newStorms(12, nx, ny, 2.1, 1.3)
	frames := make([][]float32, lookBack)
	for i := range frames {
		frames[i] = s.frame(nx, ny, float64(i))
	}
	m := Identity(nx, ny)
	first := func(steps int) []float32 {
		n := fromFrames(frames, nx, ny, 1, steps, nil)
		defer n.Close()
		out := make([]float32, nx*ny)
		n.Lead(1, m, out)
		return out
	}
	a, b := first(1), first(24)
	for i, v := range a {
		if math.Float32bits(v) != math.Float32bits(b[i]) {
			t.Fatalf("first lead at %d: %g vs %g", i, v, b[i])
		}
	}
}

func TestCoreCeiling(t *testing.T) {
	const nx, ny = 192, 160
	for _, peak := range []float64{25, 50} {
		s := &storms{x: []float64{96}, y: []float64{80}, size: []float64{12}, peak: []float64{peak}}
		frame := s.frame(nx, ny, 0)
		n := fromFrames([][]float32{frame, frame, frame}, nx, ny, 1, 24, nil)
		defer n.Close()
		out := make([]float32, nx*ny)
		m := Identity(nx, ny)
		for _, k := range []int{1, 4, 12, 24} {
			n.Lead(k, m, out)
			want := peak
			if peak == 50 {
				switch k {
				case 12:
					want = 50 - 20*8.0/75
				case 24:
					want = 46.4
				}
			}
			if got := float64(out[80*nx+96]); !(math.Abs(got-want) < 0.15) {
				t.Errorf("peak %.0f at step %d: got %.2f want %.2f", peak, k, got, want)
			}
		}
	}
}

func TestFineMotionSmoothing(t *testing.T) {
	const size = 12
	img, mask := newRaster(size, size), newCoverage(size, size)
	for y := range size {
		for x := range size / 2 {
			i := y*size + x
			mask.v[i] = full
			img.v[i] = 20
		}
	}
	img.v[5*size+5] = 50
	soften(img, mask, 0, newRaster(size, size), newRaster(size, size))
	for x, want := range []float32{20, 20, 20, 20, 20 + 30.0/9, 25, 30, 0} {
		if got := img.v[5*size+x]; !(math.Abs(float64(got-want)) < 1e-4) {
			t.Errorf("x=%d got %g want %g", x, got, want)
		}
	}
}

func TestLocalCoreTrend(t *testing.T) {
	const nx, ny = 192, 128
	s := &storms{x: []float64{72, 120}, y: []float64{64, 64}, size: []float64{8, 8}, peak: []float64{43, 43}}
	frame := s.frame(nx, ny, 0)
	frames := make([][]float32, lookBack)
	for i := range frames {
		frames[i] = frame
	}
	s.peak[0], s.peak[1] = 31, 55
	frames[lookBack-3] = s.frame(nx, ny, 0)
	n := fromFrames(frames, nx, ny, 1, 6, nil)
	defer n.Close()
	if !(n.coreChange(72, 64) > 0 && n.coreChange(120, 64) < 0) {
		t.Fatal("wrong sign for the two local trends")
	}
	out := make([]float32, len(frame))
	n.Lead(6, Identity(nx, ny), out)
	growing, fading := out[64*nx+72], out[64*nx+120]
	if !(growing > fading+2) {
		t.Errorf("30 min: growing %.2f, fading %.2f", growing, fading)
	}
}

func TestCoreTrendCoverage(t *testing.T) {
	const nx, ny = 129, 131
	s := &storms{x: []float64{65}, y: []float64{64}, size: []float64{12}, peak: []float64{45}}
	frame := s.frame(nx, ny, 0)
	missing := make([]float32, len(frame))
	for i := range missing {
		missing[i] = nan
	}
	for _, history := range [][][]float32{{frame, frame}, {missing, frame, frame}} {
		n := fromFrames(history, nx, ny, 0.25, 1, nil)
		defer n.Close()
		if len(history) == 2 {
			if n.cores != nil {
				t.Error("short history produced a ten-minute trend")
			}
			continue
		}
		if n.cores.nx != 33 || n.cores.ny != 33 {
			t.Fatalf("core grid %d by %d", n.cores.nx, n.cores.ny)
		}
		for i, v := range n.grow {
			if v != 0 || n.coreChange(i%nx, i/nx) != 0 {
				t.Fatalf("missing history changed trend at %d", i)
			}
		}
		out := make([]float32, len(frame))
		n.Lead(1, Identity(nx, ny), out)
		if !(out[64*nx+65] > 40) {
			t.Error("coverage gap corrupted the forecast")
		}
	}
}

func TestEchoStats(t *testing.T) {
	if wet, w := echoStats([]float32{nan, 0, 4, 5, 19}); wet != 2 || w != 0 {
		t.Errorf("no moderate rain: wet %d, weight %g", wet, w)
	}
	frame := make([]float32, 102)
	frame[100], frame[101] = 10, nan
	for i := range 100 {
		frame[i] = 20
	}
	for i, want := range []float64{0, 0.25, 0.50, 0.75, 1, 1} {
		frame[i] = 40
		wet, w := echoStats(frame)
		if wet != 101 || math.Abs(w-want) > 1e-8 {
			t.Errorf("%d strong cells: wet %d, weight %g, want %g", i+1, wet, w, want)
		}
	}
}

func TestConcurrentLeadsRepeatExactly(t *testing.T) {
	const nx, ny = 240, 192
	s := newStorms(14, nx, ny, 2.1, 1.3)
	frames := make([][]float32, HistoryFrames)
	for i := range frames {
		frames[i] = s.frame(nx, ny, float64(i))
	}
	n := fromFrames(frames, nx, ny, 1, 24, nil)
	defer n.Close()
	m := Identity(nx, ny)
	leads := []int{1, 6, 12, 24}
	expected := make([][]float32, len(leads))
	for j, k := range leads {
		expected[j] = make([]float32, nx*ny)
		n.Lead(k, m, expected[j])
	}
	var wg sync.WaitGroup
	for j, k := range leads {
		wg.Go(func() {
			out := make([]float32, nx*ny)
			n.Lead(k, m, out)
			for i, v := range out {
				if math.Float32bits(v) != math.Float32bits(expected[j][i]) {
					t.Errorf("lead %d cell %d changed from %g to %g", k, i, expected[j][i], v)
					return
				}
			}
		})
	}
	wg.Wait()
}

func TestMatchIgnoresUnobservedRanks(t *testing.T) {
	const nx, ny = 32, 32
	frame := make([]float32, nx*ny)
	frame[0], frame[1], frame[2] = nan, 35, 25
	n := fromFrames([][]float32{frame, frame}, nx, ny, 1, 1, nil)
	defer n.Close()
	clear(n.grow)
	field := make([]float32, n.fft.stride()*ny)
	field[0], field[1], field[2] = 3, 2, 1
	n.match(1, field)
	if !math.IsNaN(float64(field[0])) || !(field[1] > field[2] && field[2] >= Threshold) {
		t.Fatalf("ranked values %v", field[:3])
	}
}

func TestFlowHandover(t *testing.T) {
	m := &Motion{Nx: 1, Ny: 1, Cell: 1, U: []float32{0}, V: []float32{1}, WideU: []float32{1}, WideV: []float32{0}}
	for k := 0; k <= handover; k++ {
		u, v := m.Flow(k).At(0, 0)
		reverse, _ := m.Flow(handover-k).At(0, 0)
		if math.Abs(float64(v-reverse)) > 1e-6 || u+v != 1 || (k > 0 && k < handover/2 && u >= float32(k)/handover) {
			t.Errorf("unexpected transition at step %d: %g, %g, reverse %g", k, u, v, reverse)
		}
	}
}

func TestRenderGapDoesNotSpread(t *testing.T) {
	const nx, ny, stride = 8, 8, 10
	coverage := make([]float32, nx*ny)
	field := make([]float32, stride*ny)
	for y := range ny {
		for x := range nx {
			v := float32(10 + y + x)
			if x == 1 && y == 1 {
				v = nan
			}
			coverage[y*nx+x], field[y*stride+x] = v, v
		}
	}
	n := Nowcast{nx: nx, ny: ny, peak: coverage}
	out := make([]float32, nx*ny)
	for _, offset := range []float64{0, 0.25} {
		m := NewMapping(nx, ny, func(x, y int) (float64, float64) {
			return float64(x) + offset, float64(y) + offset
		})
		n.render(0, field, stride, m, out)
		for _, i := range []int{0, nx + 1, 2*nx + 2} {
			want := coverage[i]
			if got := out[i]; got != want && (got == got || want == want) {
				t.Fatalf("offset %g cell %d: got %g, want %g", offset, i, got, want)
			}
		}
	}
}

func estimateFrames(frames [][]float32, nx, ny int, cellKM float64) *Motion {
	var strength float64
	if len(frames) > 0 {
		_, strength = echoStats(frames[len(frames)-1])
	}
	m, _ := estimate(len(frames), func(back int) ([]float32, error) {
		return frames[len(frames)-1-back], nil
	}, nx, ny, cellKM, strength)
	return m
}

func fromFrames(frames [][]float32, nx, ny int, cellKM float64, steps int, known *Motion) *Nowcast {
	last := len(frames) - 1
	n, _ := New(frames[last], last, func(back int) ([]float32, error) {
		return frames[last-back], nil
	}, nx, ny, cellKM, steps, known)
	return n
}
