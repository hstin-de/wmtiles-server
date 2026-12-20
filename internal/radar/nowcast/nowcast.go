package nowcast

import (
	"math"
	"sync"
)

const (
	Threshold = 5.0
	margin    = 32

	lookBack = 9

	share       = 0.93
	coreDBZ     = 30.0
	decayKM     = 2.5
	detailFloor = 0.25
	detailKM    = 3.5
	detailShare = 0.65
	trendSteps  = 8
	trendKM     = 45.0
	trendKeeps  = 0.94
	trendReach  = 8.0
	peakKM      = 9.0
	peakFree    = 20.0
)

type Nowcast struct {
	nx, ny int
	newest []float32
	motion *Motion
	du, dv [][]float32

	order        int
	plain        []float32
	px, py       int
	fft          *fft
	f0, f1       []complex64
	ring         []uint16
	perWave      float64
	gain0, gain1 [][]float32
	wet          int
	target       histogram
	coreWeight   float64
	cores        *raster
	coreCell     int
	grow         []float32
	grown        []float32
	peak         []float32
	still        *raster
	stillCell    int
	recent       *raster
	repeated     *raster
	recentCell   int

	mu      sync.Mutex
	spectra [][]complex64
}

func New(newest []float32, history int, past func(back int) ([]float32, error), nx, ny int, cellKM float64, steps int, known *Motion) (*Nowcast, error) {
	long := min(history, HistoryFrames-1)
	history = min(history, lookBack-1)
	n := &Nowcast{nx: nx, ny: ny, newest: newest}
	read := func(back int) ([]float32, error) {
		if back == 0 {
			return newest, nil
		}
		return past(back)
	}
	n.wet, n.coreWeight = echoStats(newest)
	n.order = min(history, 2)
	if n.wet == 0 {
		n.order = 0
	}
	motion, err := estimate(history+1, read, nx, ny, cellKM, n.coreWeight)
	if err != nil {
		return nil, err
	}
	n.motion = motion
	if history == 0 && known != nil && known.Nx == n.motion.Nx && known.Ny == n.motion.Ny && known.Cell == n.motion.Cell {
		n.motion = known
	}
	if n.order == 0 {
		n.du, n.dv = displacements(n.motion, steps)
		n.plain = make([]float32, len(n.newest))
		for i, v := range n.newest {
			if v >= Threshold {
				n.plain[i] = v
			}
		}
		return n, nil
	}
	local := *motion
	local.WideU, local.WideV = local.U, local.V
	n.du, n.dv = displacements(&local, long)
	if long+1 >= stillTimes {
		if err := n.standing(read, long+1, cellKM); err != nil {
			return nil, err
		}
		n.newest = make([]float32, len(newest))
		n.movingPart(newest, n.newest)
		n.wet, n.coreWeight = echoStats(n.newest)
		var buf []float32
		read = func(back int) ([]float32, error) {
			if back == 0 {
				return n.newest, nil
			}
			frame, err := past(back)
			if err != nil {
				return nil, err
			}
			if buf == nil {
				buf = make([]float32, len(frame))
			}
			n.movingPart(frame, buf)
			return buf, nil
		}
	}
	n.px, n.py = smooth(nx+margin), smooth(ny+margin)
	n.fft = plan(n.px, n.py)
	if err := n.cascade(read, steps, cellKM); err != nil {
		return nil, err
	}
	span := min(history, trendSteps)
	oldest, err := read(span)
	if err != nil {
		n.Close()
		return nil, err
	}
	n.trend(oldest, span, cellKM, steps)
	n.du, n.dv = displacements(n.motion, steps)
	n.peaks(cellKM)
	n.newest = nil
	return n, nil
}

func (n *Nowcast) Motion() *Motion { return n.motion }

func (n *Nowcast) Close() {
	freeComplex(n.f0)
	freeComplex(n.f1)
	for _, s := range n.spectra {
		freeComplex(s)
	}
	n.f0, n.f1, n.spectra = nil, nil, nil
}

func (n *Nowcast) Lead(k int, m *Mapping, out []float32) {
	if n.order == 0 {
		n.render(k, n.plain, n.nx, m, out)
		return
	}
	spectrum := n.scratch()
	defer n.release(spectrum)
	n.filter(k, spectrum)
	field := n.fft.field(spectrum)
	n.match(k, field)
	n.render(k, field, n.fft.stride(), m, out)
}

func (n *Nowcast) trend(oldest []float32, span int, cellKM float64, steps int) {
	nx, ny := n.nx, n.ny

	grow, near, tmp := newRaster(nx, ny), newRaster(nx, ny), newRaster(nx, ny)
	n.moved(oldest, span, grow.v, nx)
	for i, v := range n.newest {
		var current float32
		if v >= Threshold {
			current = v
		}
		prev := grow.v[i]
		if v != v || prev != prev {
			grow.v[i] = 0
			continue
		}
		grow.v[i] = (current*current - prev*prev) / (40 * float32(span))
	}
	grow.blur(trendKM/cellKM, tmp)
	if n.coreWeight < 1 {
		copy(tmp.v, grow.v)
		tmp.blur(trendKM/cellKM, near)
		light := float32(1 - n.coreWeight)
		for i, v := range n.newest {
			if v < coreDBZ {
				w := light * min(1, (coreDBZ-v)/10)
				grow.v[i] += w * (tmp.v[i] - grow.v[i])
			}
		}
	}
	for i, v := range n.newest {
		near.v[i] = 0
		if v >= Threshold {
			near.v[i] = 1
		}
	}
	near.blur(trendReach/cellKM, tmp)
	for i, g := range grow.v {
		if !(n.newest[i] >= Threshold) {
			grow.v[i] = g * min(2*near.v[i], 1)
		}
	}
	n.grow = grow.v
	n.grown = make([]float32, steps)
	sum, keeps := 0.0, 1.0
	for k := range n.grown {
		keeps *= trendKeeps
		sum += keeps
		n.grown[k] = float32(sum)
	}
}

func (n *Nowcast) peaks(cellKM float64) {
	nx, ny := n.nx, n.ny
	r := int(peakKM/cellKM + 0.5)
	most, tmp := newRaster(nx, ny), newRaster(nx, ny)
	rows(ny, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			lineMax(tmp.v[y*nx:], n.newest[y*nx:], nx, 1, r)
		}
	})
	rows(nx, func(x0, x1 int) {
		for x := x0; x < x1; x++ {
			lineMax(most.v[x:], tmp.v[x:], ny, nx, r)
		}
	})
	most.blur(float64(r)/5, tmp)
	for i, v := range n.newest {
		most.v[i] = max(most.v[i], v, peakFree)
	}
	n.peak = most.v
}

func (n *Nowcast) scratch() []complex64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	if k := len(n.spectra); k > 0 {
		s := n.spectra[k-1]
		n.spectra = n.spectra[:k-1]
		return s
	}
	return allocComplex(n.fft.bins())
}

func (n *Nowcast) release(s []complex64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.spectra = append(n.spectra, s)
}

func levels(size int) int {
	return min(8, max(3, int(math.Log2(float64(size)))-4))
}

func bandpass(size, levels, rings int, perWave float64) [][]float32 {
	q := math.Pow(0.5*float64(size), 1/float64(levels))
	logq := func(r float64) float64 {
		if r <= 0 {
			return 0
		}
		return math.Log(r) / math.Log(q)
	}
	centre := make([]float64, levels)
	for k := range centre {
		centre[k] = logq(0.5 * (math.Pow(q, float64(k)) + math.Pow(q, float64(k+1))))
	}
	const width = 0.5
	w := make([][]float32, levels)
	for k := range w {
		w[k] = make([]float32, rings)
	}
	for ring := range rings {
		x := logq(float64(ring) / perWave)
		var sum float64
		raw := make([]float64, levels)
		for k := range raw {
			d := x - centre[k]
			raw[k] = math.Exp(-d * d / (2 * width * width))
			sum += raw[k]
		}
		for k := range raw {
			w[k][ring] = float32(raw[k] / sum)
		}
	}
	return w
}

func (n *Nowcast) rings() int {
	px, py := n.px, n.py
	half := px/2 + 1
	size := float64(max(px, py))
	n.perWave = 8
	for size*n.perWave > 60000 {
		n.perWave /= 2
	}
	sx, sy := size/float64(px)*n.perWave, size/float64(py)*n.perWave
	n.ring = make([]uint16, py*half)
	rows(py, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			ky := float64(min(y, py-y)) * sy
			row := n.ring[y*half : (y+1)*half]
			for kx := range row {
				row[kx] = uint16(math.Sqrt(float64(kx*kx)*sx*sx+ky*ky) + 0.5)
			}
		}
	})
	return int(math.Hypot(float64(px/2)*sx, float64(py/2)*sy)) + 2
}

func (n *Nowcast) cascade(read func(int) ([]float32, error), steps int, cellKM float64) error {
	px, py := n.px, n.py
	bins := n.fft.bins()
	half := px/2 + 1

	spectra := make([][]complex64, n.order+1)
	stride := n.fft.stride()
	for back := range spectra {
		frame, err := read(back)
		if err != nil {
			for _, s := range spectra {
				freeComplex(s)
			}
			return err
		}
		spectra[back] = allocComplex(bins)
		field := realView(spectra[back])
		clear(field)
		if back == 0 {
			for y := range n.ny {
				dst := field[y*stride:]
				for x, v := range frame[y*n.nx : (y+1)*n.nx] {
					if v >= Threshold {
						dst[x] = v
					}
				}
			}
		} else {
			n.moved(frame, back, field, stride)
			if back == 2 && n.coreWeight > 0 {
				n.coreTrend(field, stride, cellKM)
			}
		}
		rows(n.ny, func(y0, y1 int) {
			band := field[y0*stride : y1*stride]
			for i, v := range band {
				if v != v {
					band[i] = 0
					continue
				}
				core := max(v-coreDBZ, 0)
				band[i] = v*v/40 + core*core/20
			}
		})
		n.fft.spectrum(spectra[back])
	}
	n.f0, n.f1 = spectra[0], spectra[1]
	var f2 []complex64
	if n.order == 2 {
		f2 = spectra[2]
		defer freeComplex(f2)
	}

	count := n.rings()
	type sums struct{ p0, p1, p2, c01, c02 []float64 }
	parts := make([]sums, min(8, (py+63)/64))
	total := sums{make([]float64, count), make([]float64, count), make([]float64, count), make([]float64, count), make([]float64, count)}
	var wg sync.WaitGroup
	for band := range parts {
		wg.Go(func() {
			y0, y1 := band*py/len(parts), (band+1)*py/len(parts)
			part := sums{make([]float64, count), make([]float64, count), make([]float64, count), make([]float64, count), make([]float64, count)}
			for y := y0; y < y1; y++ {
				for kx := range half {
					if kx == 0 && y == 0 {
						continue
					}
					i := y*half + kx
					twice := 2.0
					if kx == 0 || 2*kx == px {
						twice = 1
					}
					ring := n.ring[i]
					a := n.f0[i]
					ar, ai := float64(real(a)), float64(imag(a))
					b := n.f1[i]
					br, bi := float64(real(b)), float64(imag(b))
					part.p0[ring] += twice * (ar*ar + ai*ai)
					part.p1[ring] += twice * (br*br + bi*bi)
					part.c01[ring] += twice * (ar*br + ai*bi)
					if f2 != nil {
						c := f2[i]
						cr, ci := float64(real(c)), float64(imag(c))
						part.p2[ring] += twice * (cr*cr + ci*ci)
						part.c02[ring] += twice * (ar*cr + ai*ci)
					}
				}
			}
			parts[band] = part
		})
	}
	wg.Wait()
	for _, part := range parts {
		for r := range count {
			total.p0[r] += part.p0[r]
			total.p1[r] += part.p1[r]
			total.p2[r] += part.p2[r]
			total.c01[r] += part.c01[r]
			total.c02[r] += part.c02[r]
		}
	}

	nl := levels(max(px, py))
	weight := bandpass(max(px, py), nl, count, n.perWave)
	phi1, phi2, ratio := make([]float64, nl), make([]float64, nl), make([]float64, nl)
	for k := range nl {
		var p0, p1, p2, c01, c02 float64
		for r, w := range weight[k] {
			w2 := float64(w) * float64(w)
			p0 += w2 * total.p0[r]
			p1 += w2 * total.p1[r]
			p2 += w2 * total.p2[r]
			c01 += w2 * total.c01[r]
			c02 += w2 * total.c02[r]
		}
		if p0 <= 0 || p1 <= 0 {
			continue
		}
		g1 := min(max(c01/math.Sqrt(p0*p1), 0), 1-1e-6)
		ratio[k] = math.Sqrt(p0 / p1)
		phi1[k] = g1
		if n.order == 2 && p2 > 0 {
			g2 := c02 / math.Sqrt(p0*p2)
			g2 = settle(g1, g2)
			phi1[k] = g1 * (1 - g2) / (1 - g1*g1)
			phi2[k] = (g2 - g1*g1) / (1 - g1*g1)
		}
	}

	n.gain0, n.gain1 = make([][]float32, steps), make([][]float32, steps)
	a, b := make([]float64, nl), make([]float64, nl)
	a1, b1 := make([]float64, nl), make([]float64, nl)
	for k := range nl {
		a[k], b1[k] = 1, 1
	}
	perRing := 1 / (n.perWave * float64(max(px, py)) * cellKM)
	detail := make([]float32, count)
	for r := range detail {
		q := detailKM * float64(r) * perRing
		detail[r] = float32(detailShare * (1 - math.Exp(-q*q)))
	}
	var power, cross float64
	for r := range count {
		power += total.p0[r] + total.p1[r]
		cross += total.c01[r]
	}
	mismatch := min(1.0, max(0.0, 6*(power-2*cross)/max(power, 1)))
	for s := range steps {
		g0, g1 := make([]float32, count), make([]float32, count)
		for k := range nl {
			na, nb := phi1[k]*a[k]+phi2[k]*a1[k], phi1[k]*b[k]+phi2[k]*b1[k]
			a1[k], b1[k], a[k], b[k] = a[k], b[k], na, nb
			for r, w := range weight[k] {
				g0[r] += (float32(na)*share + 1 - share) * w
				g1[r] += float32(nb*ratio[k]) * share * w
			}
		}
		extra := n.coreWeight * mismatch * min(1.0, float64(max(s-2, 0))/8)
		early := (1 - n.coreWeight) * max(0.0, 1-float64(s)/6)
		floor := detailFloor + 0.2*early - 0.16*extra
		for r := range g0 {
			q := decayKM * float64(s+1) * float64(r) * perRing * (1 + 0.6*extra)
			decay := float32(floor + (1-floor)*math.Exp(-q*q))
			w := detail[r] * float32(1-extra)
			g0[r] = (1-w)*decay*g0[r] + w
			g1[r] *= (1 - w) * decay
		}
		n.gain0[s], n.gain1[s] = g0, g1
	}

	n.target = wetHistogram(n.newest)
	return nil
}

func settle(g1, g2 float64) float64 {
	x := g1 * g1
	least := 0.75 * x
	if x > 1e-6 {
		least = (3*x - 2 + 2*math.Pow(1-x, 1.5)) / x
	}
	return min(max(g2, least), 1-1e-10)
}

func (n *Nowcast) moved(frame []float32, steps int, out []float32, stride int) {
	nx, ny := n.nx, n.ny
	du, dv := n.du[steps-1], n.dv[steps-1]
	mo := n.motion
	rows(ny, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := range nx {
				u, v := lattice(du, dv, mo.Nx, mo.Ny, mo.Cell, float32(x), float32(y))
				s := sample(frame, nx, ny, float32(x)-u, float32(y)-v)
				if s < Threshold {
					s = 0
				}
				out[y*stride+x] = s
			}
		}
	})
}

func (n *Nowcast) filter(k int, out []complex64) {
	g0, g1 := n.gain0[k-1], n.gain1[k-1]
	half := n.px/2 + 1
	rows(n.py, func(y0, y1 int) {
		for i := y0 * half; i < y1*half; i++ {
			p, q := g0[n.ring[i]], g1[n.ring[i]]
			a, b := n.f0[i], n.f1[i]
			out[i] = complex(p*real(a)+q*real(b), p*imag(a)+q*imag(b))
		}
	})
	out[0] = n.f0[0]
}
