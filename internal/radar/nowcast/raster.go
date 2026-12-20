package nowcast

import (
	"runtime"
	"sync"
)

func rows(n int, do func(y0, y1 int)) {
	workers := min(8, runtime.GOMAXPROCS(0), (n+63)/64)
	if workers <= 1 {
		do(0, n)
		return
	}
	var wg sync.WaitGroup
	for w := range workers {
		y0, y1 := n*w/workers, n*(w+1)/workers
		wg.Go(func() { do(y0, y1) })
	}
	wg.Wait()
}

type raster struct {
	nx, ny int
	v      []float32
}

func newRaster(nx, ny int) *raster { return &raster{nx: nx, ny: ny, v: make([]float32, nx*ny)} }

func (r *raster) at(x, y float32) float32 {
	x = min(max(x, 0), float32(r.nx-1))
	y = min(max(y, 0), float32(r.ny-1))
	x0, y0 := int(x), int(y)
	x1, y1 := min(x0+1, r.nx-1), min(y0+1, r.ny-1)
	fx, fy := x-float32(x0), y-float32(y0)
	a, b := r.v[y0*r.nx+x0], r.v[y0*r.nx+x1]
	c, d := r.v[y1*r.nx+x0], r.v[y1*r.nx+x1]
	return (a+(b-a)*fx)*(1-fy) + (c+(d-c)*fx)*fy
}

func (r *raster) blur(sigma float64, tmp *raster) {
	if sigma <= 0 {
		return
	}
	k := 0
	for float64((k+1)*(k+2)) <= sigma*sigma {
		k++
	}
	if k == 0 {
		k = 1
	}
	for range 3 {
		boxRows(r, tmp, k)
		boxCols(tmp, r, k)
	}
}

func boxRows(src, dst *raster, k int) {
	nx := src.nx
	scale := 1 / float32(2*k+1)
	rows(src.ny, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			in, out := src.v[y*nx:(y+1)*nx], dst.v[y*nx:(y+1)*nx]
			var sum float32
			for x := 0; x < min(k, nx); x++ {
				sum += in[x]
			}
			x := 0
			for ; x < min(k+1, nx); x++ {
				if x+k < nx {
					sum += in[x+k]
				}
				out[x] = sum * scale
			}
			for ; x < nx-k; x++ {
				sum += in[x+k]
				sum -= in[x-k-1]
				out[x] = sum * scale
			}
			for ; x < nx; x++ {
				sum -= in[x-k-1]
				out[x] = sum * scale
			}
		}
	})
}

func boxCols(src, dst *raster, k int) {
	nx, ny := src.nx, src.ny
	scale := 1 / float32(2*k+1)
	const strip = 512
	var wg sync.WaitGroup
	for x0 := 0; x0 < nx; x0 += strip {
		wg.Go(func() {
			x1 := min(nx, x0+strip)
			var sums [strip]float32
			sum := sums[:x1-x0]
			for y := 0; y < min(k, ny); y++ {
				in := src.v[y*nx+x0 : y*nx+x1]
				for x, v := range in {
					sum[x] += v
				}
			}
			for y := range ny {
				out := dst.v[y*nx+x0 : y*nx+x1]
				if y+k < ny && y > k {
					add := src.v[(y+k)*nx+x0 : (y+k)*nx+x1]
					sub := src.v[(y-k-1)*nx+x0 : (y-k-1)*nx+x1]
					for x, s := range sum {
						s += add[x]
						s -= sub[x]
						sum[x], out[x] = s, s*scale
					}
					continue
				}
				if y+k < ny {
					in := src.v[(y+k)*nx+x0 : (y+k)*nx+x1]
					for x, v := range in {
						sum[x] += v
					}
				}
				if y > k {
					in := src.v[(y-k-1)*nx+x0 : (y-k-1)*nx+x1]
					for x, v := range in {
						sum[x] -= v
					}
				}
				for x, s := range sum {
					out[x] = s * scale
				}
			}
		})
	}
	wg.Wait()
}

func lineMax(dst, src []float32, n, stride, radius int) {
	for start := 0; start < n; start += 2*radius + 1 {
		end := min(start+2*radius, n-1)
		mid := start + radius
		var left, right float32
		for j := min(mid, n-1); j > end-radius && j >= 0; j-- {
			if v := src[j*stride]; v > left {
				left = v
			}
		}
		for i := end; i >= start; i-- {
			if j := i - radius; j >= 0 && src[j*stride] > left {
				left = src[j*stride]
			}
			dst[i*stride] = left
		}
		for i := start + 1; i <= end; i++ {
			if j := i + radius; j < n && src[j*stride] > right {
				right = src[j*stride]
			}
			dst[i*stride] = max(dst[i*stride], right)
		}
	}
}
