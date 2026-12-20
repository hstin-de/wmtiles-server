package nowcast

import (
	"math"
	"sync"
)

const (
	targetStep = 0.1
	targetTop  = 100.0
	classes    = 4096
)

type histogram struct {
	upTo []int
}

func wetHistogram(frame []float32) histogram {
	bins := int((targetTop-Threshold)/targetStep) + 1
	count := make([]int, bins)
	for _, v := range frame {
		if v >= Threshold {
			count[min(int((v-Threshold)/targetStep), bins-1)]++
		}
	}
	for b := 1; b < bins; b++ {
		count[b] += count[b-1]
	}
	return histogram{upTo: count}
}

func (h histogram) value(below float64) float32 {
	lo, hi := 0, len(h.upTo)-1
	for lo < hi {
		mid := (lo + hi) / 2
		if float64(h.upTo[mid]) >= below {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	before := 0.0
	if lo > 0 {
		before = float64(h.upTo[lo-1])
	}
	inBin := float64(h.upTo[lo]) - before
	frac := 0.5
	if inBin > 0 {
		frac = min(max((below-before)/inBin, 0), 1)
	}
	return float32(Threshold + (float64(lo)+frac)*targetStep)
}

func (n *Nowcast) match(k int, field []float32) {
	nx, ny, px := n.nx, n.ny, n.fft.stride()
	scale := 1 / float32(n.px*n.py)
	fade := min(max(float32(k-4)/75, 0), 0.18)
	change := n.grown[k-1] * float32(n.px*n.py)
	gain := float32(n.coreWeight*2*math.Exp(-float64(k-1)/14)) * min(float32(k)/6, 1)

	var mu sync.Mutex
	lo, hi := float32(math.Inf(1)), float32(math.Inf(-1))
	rows(ny, func(y0, y1 int) {
		l, h := float32(math.Inf(1)), float32(math.Inf(-1))
		for y := y0; y < y1; y++ {
			row := field[y*px : y*px+nx]
			for x, v := range row {
				if peak := n.peak[y*nx+x]; peak != peak {
					row[x] = nan
					continue
				}
				v = (v + change*n.grow[y*nx+x]) * scale
				if v > 7 && n.cores != nil {
					v += n.coreChange(x, y) * gain * min((v-7)/15, 1)
				}
				row[x] = v
				l, h = min(l, v), max(h, v)
			}
		}
		mu.Lock()
		lo, hi = min(lo, l), max(hi, h)
		mu.Unlock()
	})
	if !(hi > lo) {
		for y := range ny {
			for x, peak := range n.peak[y*nx : (y+1)*nx] {
				field[y*px+x] = min(float32(0), peak)
			}
		}
		return
	}

	width := (hi - lo) / classes
	count := make([]int, classes)
	rows(ny, func(y0, y1 int) {
		part := make([]int, classes)
		for y := y0; y < y1; y++ {
			for _, v := range field[y*px : y*px+nx] {
				if v != v {
					continue
				}
				part[min(int((v-lo)/width), classes-1)]++
			}
		}
		mu.Lock()
		for c, k := range part {
			count[c] += k
		}
		mu.Unlock()
	})

	first := classes
	above := 0
	for first > 0 && above < n.wet {
		first--
		above += count[first]
	}
	dryPart := float32(above-n.wet) / float32(max(count[first], 1))
	cut := lo + (float32(first)+dryPart)*width

	edge := make([]float32, classes+1)
	below := float64(-(above - n.wet))
	for c := first; c < classes; c++ {
		edge[c] = n.target.value(max(below, 0))
		below += float64(count[c])
	}
	edge[classes] = n.target.value(float64(n.wet))

	rows(ny, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			row := field[y*px : y*px+nx]
			for x, v := range row {
				if !(v >= cut) {
					row[x] = min(float32(0), n.peak[y*nx+x])
					continue
				}
				pos := (v - lo) / width
				c := min(int(pos), classes-1)
				f := min(pos-float32(c), 1)
				val := edge[c] + (edge[c+1]-edge[c])*f
				limit := n.peak[y*nx+x]
				row[x] = min(val, limit-max(limit-coreDBZ, 0)*fade)
			}
		}
	})
}
