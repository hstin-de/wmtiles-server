package nowcast

import (
	"math"
	"sync"
)

type Motion struct {
	Nx, Ny       int
	Cell         int
	U, V         []float32
	WideU, WideV []float32
}

const (
	estimateKM  = 2.0
	keepEvery   = 4
	maxLevels   = 4
	iterations  = 3
	windowSigma = 7.0
	ceiling     = 55.0

	wideSoften = 8.0
	wideWindow = 20.0
	handover   = 12
)

const full = 1 << (2 * (maxLevels - 1))

type coverage struct {
	nx, ny int
	v      []byte
}

func newCoverage(nx, ny int) *coverage { return &coverage{nx, ny, make([]byte, nx*ny)} }

func (m *coverage) aboveHalf(x, y float32) bool {
	x0, y0 := int(x), int(y)
	x1, y1 := min(x0+1, m.nx-1), min(y0+1, m.ny-1)
	fx, fy := x-float32(x0), y-float32(y0)
	a, b := float32(m.v[y0*m.nx+x0]), float32(m.v[y0*m.nx+x1])
	c, d := float32(m.v[y1*m.nx+x0]), float32(m.v[y1*m.nx+x1])
	return (a+(b-a)*fx)*(1-fy)+(c+(d-c)*fx)*fy > full/2
}

type pair struct {
	prev, cur *raster
	both      *coverage
	weight    float32
}

func estimate(count int, read func(int) ([]float32, error), nx, ny int, cellKM, strength float64) (*Motion, error) {
	cell := max(1, int(math.Round(estimateKM/cellKM)))
	lx, ly := nx/cell, ny/cell
	m := &Motion{Cell: cell * keepEvery, Nx: (lx + keepEvery - 1) / keepEvery, Ny: (ly + keepEvery - 1) / keepEvery}
	m.U, m.V = make([]float32, m.Nx*m.Ny), make([]float32, m.Nx*m.Ny)
	m.WideU, m.WideV = make([]float32, m.Nx*m.Ny), make([]float32, m.Nx*m.Ny)
	if count < 2 || lx < 8 || ly < 8 {
		return m, nil
	}
	img, mask := make([]*raster, count), make([]*coverage, count)
	for f := range count {
		frame, err := read(count - 1 - f)
		if err != nil {
			return nil, err
		}
		img[f], mask[f] = reduce(frame, nx, cell, lx, ly)
	}
	both := make([]*coverage, count-1)
	a, b, tmp := newRaster(lx, ly), newRaster(lx, ly), newRaster(lx, ly)
	for f := range both {
		both[f] = steady(img[f], img[f+1], mask[f], mask[f+1], a, b, tmp)
	}
	fine := make([]*raster, count)
	for i, r := range img {
		fine[i] = newRaster(lx, ly)
		for j, v := range r.v {
			r.v[j] = v * v / 30
		}
		copy(fine[i].v, r.v)
	}
	var wg sync.WaitGroup
	wg.Go(func() { track(fine, mask, both, cell, 0, windowSigma, m, m.U, m.V) })
	track(img, mask, both, cell, wideSoften, wideWindow+8*strength, m, m.WideU, m.WideV)
	wg.Wait()
	return m, nil
}

func track(frames []*raster, masks, both []*coverage, cell int, blurred, window float64, m *Motion, outU, outV []float32) {
	lx, ly := frames[0].nx, frames[0].ny
	levels := 1
	for levels < maxLevels && min(lx, ly)>>levels >= 16 {
		levels++
	}
	img := make([][]*raster, levels)
	mask := make([][]*coverage, levels)
	valid := make([][]*coverage, levels)
	img[0], mask[0], valid[0] = frames, masks, both
	tmp, seen := newRaster(lx, ly), newRaster(lx, ly)
	for f, frame := range frames {
		soften(frame, masks[f], blurred, tmp, seen)
	}
	for l := 1; l < levels; l++ {
		img[l], mask[l] = make([]*raster, len(frames)), make([]*coverage, len(frames))
		for f := range frames {
			img[l][f], mask[l][f] = shrink(img[l-1][f], mask[l-1][f])
		}
		valid[l] = make([]*coverage, len(both))
		for f := range both {
			_, valid[l][f] = shrink(nil, valid[l-1][f])
		}
	}

	var u, v *raster
	for l := levels - 1; l >= 0; l-- {
		w, h := img[l][0].nx, img[l][0].ny
		if u == nil {
			u, v = newRaster(w, h), newRaster(w, h)
		} else {
			u, v = enlarge(u, w, h), enlarge(v, w, h)
		}
		pairs := make([]pair, 0, len(frames)-1)
		for f := 1; f < len(frames); f++ {
			weight := float32(math.Pow(0.7, float64(len(frames)-1-f)))
			pairs = append(pairs, pair{img[l][f-1], img[l][f], valid[l][f-1], weight})
		}
		var s scratch
		for i := range s {
			s[i] = newRaster(w, h)
		}
		for range iterations {
			refine(pairs, u, v, window, &s)
		}
		fill(u, v, &s)
	}

	for y := range m.Ny {
		for x := range m.Nx {
			fx := (float32(x)+0.5)*keepEvery - 0.5
			fy := (float32(y)+0.5)*keepEvery - 0.5
			outU[y*m.Nx+x] = u.at(fx, fy) * float32(cell)
			outV[y*m.Nx+x] = v.at(fx, fy) * float32(cell)
		}
	}
}

func reduce(frame []float32, nx, cell, lx, ly int) (img *raster, mask *coverage) {
	img, mask = newRaster(lx, ly), newCoverage(lx, ly)
	rows(ly, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := range lx {
				var sum float32
				var n int
				for yy := y * cell; yy < (y+1)*cell; yy++ {
					row := frame[yy*nx+x*cell : yy*nx+(x+1)*cell]
					for _, v := range row {
						if v == v {
							sum += min(v, ceiling)
							n++
						}
					}
				}
				if 2*n >= cell*cell {
					img.v[y*lx+x] = sum / float32(n)
					mask.v[y*lx+x] = full
				}
			}
		}
	})
	return img, mask
}

func steady(prev, cur *raster, prevMask, curMask *coverage, a, b, tmp *raster) *coverage {
	const around = 60 / estimateKM
	const fastest = 200.0 / 12 / estimateKM
	limit := float32(fastest / (around * math.Sqrt(2*math.Pi)))
	both := newCoverage(prev.nx, prev.ny)
	clear(a.v)
	clear(b.v)
	for i := range both.v {
		k := prevMask.v[i] & curMask.v[i]
		both.v[i] = k
		if k > 0 && prev.v[i] >= Threshold {
			a.v[i] = 1
		}
		if k > 0 && cur.v[i] >= Threshold {
			b.v[i] = 1
		}
	}
	a.blur(around, tmp)
	b.blur(around, tmp)
	for i := range both.v {
		if d := a.v[i] - b.v[i]; d > limit || -d > limit {
			both.v[i] = 0
		}
	}
	return both
}

func soften(img *raster, mask *coverage, sigma float64, tmp, seen *raster) {
	for i, k := range mask.v {
		seen.v[i] = float32(k) / full
	}
	for _, field := range []*raster{img, seen} {
		if sigma == 0 {
			boxRows(field, tmp, 1)
			boxCols(tmp, field, 1)
		} else {
			field.blur(sigma, tmp)
		}
	}
	for i, k := range seen.v {
		if k > 0.05 {
			img.v[i] /= k
		} else {
			img.v[i] = 0
		}
	}
}

func shrink(img *raster, mask *coverage) (*raster, *coverage) {
	m := newCoverage(mask.nx/2, mask.ny/2)
	var o *raster
	if img != nil {
		o = newRaster(m.nx, m.ny)
	}
	nx := mask.nx
	rows(m.ny, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := range m.nx {
				var sum, seen float32
				for _, i := range [4]int{2*y*nx + 2*x, 2*y*nx + 2*x + 1, (2*y+1)*nx + 2*x, (2*y+1)*nx + 2*x + 1} {
					if img != nil {
						sum += img.v[i] * float32(mask.v[i])
					}
					seen += float32(mask.v[i])
				}
				if img != nil && seen > 0 {
					o.v[y*o.nx+x] = sum / seen
				}
				m.v[y*m.nx+x] = byte(seen / 4)
			}
		}
	})
	return o, m
}

func enlarge(r *raster, w, h int) *raster {
	o := newRaster(w, h)
	rows(h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := range w {
				o.v[y*w+x] = 2 * r.at(float32(x)/2-0.25, float32(y)/2-0.25)
			}
		}
	})
	return o
}

type scratch [8]*raster

func refine(pairs []pair, u, v *raster, window float64, s *scratch) {
	w, h := u.nx, u.ny
	a11, a12, a22, b1, b2, conf, moved, valid := s[0], s[1], s[2], s[3], s[4], s[5], s[6], s[7]
	for _, a := range s[:5] {
		clear(a.v)
	}
	for _, p := range pairs {
		rows(h, func(y0, y1 int) {
			for y := y0; y < y1; y++ {
				for x := range w {
					i := y*w + x
					sx, sy := float32(x)-u.v[i], float32(y)-v.v[i]
					moved.v[i] = p.prev.at(sx, sy)
					valid.v[i] = 0
					inside := sx >= 0 && sy >= 0 && sx <= float32(w-1) && sy <= float32(h-1)
					if inside && p.both.v[i] > full/2 && p.both.aboveHalf(sx, sy) {
						valid.v[i] = p.weight
					}
				}
			}
		})
		rows(h, func(y0, y1 int) {
			for y := max(y0, 1); y < min(y1, h-1); y++ {
				for x := 1; x < w-1; x++ {
					i := y*w + x
					k := valid.v[i]
					if k == 0 {
						continue
					}
					ix := (moved.v[i+1] - moved.v[i-1] + p.cur.v[i+1] - p.cur.v[i-1]) / 4
					iy := (moved.v[i+w] - moved.v[i-w] + p.cur.v[i+w] - p.cur.v[i-w]) / 4
					it := p.cur.v[i] - moved.v[i]
					const tolerance = 4
					k /= 1 + it*it/(tolerance*tolerance+ix*ix+iy*iy)
					a11.v[i] += k * ix * ix
					a12.v[i] += k * ix * iy
					a22.v[i] += k * iy * iy
					b1.v[i] -= k * ix * it
					b2.v[i] -= k * iy * it
				}
			}
		})
	}
	for _, a := range s[:5] {
		a.blur(window, moved)
	}
	const damp = 1e-3
	rows(h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := range w {
				i := y*w + x
				p, q, r := a11.v[i]+damp, a12.v[i], a22.v[i]+damp
				det := p*r - q*q
				du := (r*b1.v[i] - q*b2.v[i]) / det
				dv := (p*b2.v[i] - q*b1.v[i]) / det
				u.v[i] += min(max(du, -1), 1)
				v.v[i] += min(max(dv, -1), 1)
				mean, diff := (a11.v[i]+a22.v[i])/2, (a11.v[i]-a22.v[i])/2
				conf.v[i] = max(mean-float32(math.Sqrt(float64(diff*diff+q*q))), 0)
			}
		}
	})
}

func fill(u, v *raster, s *scratch) {
	conf, weight := s[5], s[0]
	wu, wv, ws, outU, outV, tmp := s[1], s[2], s[3], s[4], s[6], s[7]
	n := len(conf.v)
	var total float64
	for _, c := range conf.v {
		total += float64(c)
	}
	half := float32(total/float64(n)) + 1e-6
	var su, sv, sw float64
	for i, c := range conf.v {
		k := c / (c + half)
		weight.v[i] = k
		su += float64(k * u.v[i])
		sv += float64(k * v.v[i])
		sw += float64(k)
	}
	var meanU, meanV float32
	if sw > 0 {
		meanU, meanV = float32(su/sw), float32(sv/sw)
	}
	for i := range outU.v {
		outU.v[i], outV.v[i] = meanU, meanV
	}
	for _, sigma := range [...]float64{160, 40, 8} {
		for i, k := range weight.v {
			wu.v[i], wv.v[i], ws.v[i] = k*u.v[i], k*v.v[i], k
		}
		wu.blur(sigma, tmp)
		wv.blur(sigma, tmp)
		ws.blur(sigma, tmp)
		const enough = 0.02
		for i, k := range ws.v {
			if k <= 1e-6 {
				continue
			}
			share := k / (k + enough)
			outU.v[i] += share * (wu.v[i]/k - outU.v[i])
			outV.v[i] += share * (wv.v[i]/k - outV.v[i])
		}
	}
	copy(u.v, outU.v)
	copy(v.v, outV.v)
}
