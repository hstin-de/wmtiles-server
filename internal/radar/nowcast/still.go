package nowcast

import "slices"

const (
	stillKM         = 4.0
	HistoryFrames   = 24
	recentFrames    = 12
	peakLossPerStep = 0.25
	stillTimes      = 12
	stillScaleKM    = 80.0
	stillPasses     = 4
	stillHandover   = 6
)

func (n *Nowcast) standing(read func(int) ([]float32, error), count int, cellKM float64) error {
	cell := max(1, int(stillKM/cellKM+0.5))
	lx, ly := (n.nx+cell-1)/cell, (n.ny+cell-1)/cell
	c := max(1, int(1/cellKM+0.5))
	n.recentCell = c
	n.recent = newRaster((n.nx+c-1)/c, (n.ny+c-1)/c)
	n.repeated = newRaster(n.recent.nx, n.recent.ny)
	earlier := make([]float32, len(n.recent.v))
	for i := range n.recent.v {
		n.recent.v[i] = nan
	}
	var reduced []float32
	if c > 1 {
		reduced = make([]float32, len(n.recent.v))
	}
	frames := make([][]float32, count)
	for back := range frames {
		frame, err := read(back)
		if err != nil {
			return err
		}
		frames[back] = make([]float32, lx*ly)
		thin(frame, n.nx, n.ny, cell, lx, ly, frames[back], 0)
		if back < recentFrames {
			if c > 1 {
				thin(frame, n.nx, n.ny, c, n.recent.nx, n.recent.ny, reduced, nan)
				frame = reduced
			}
			loss := float32(back) * peakLossPerStep
			for i, v := range frame {
				if back < 3 && v > n.repeated.v[i] {
					n.repeated.v[i] = v
				} else if back >= recentFrames/2 && v > earlier[i] {
					earlier[i] = v
				}
				v = max(0, v-loss)
				if old := n.recent.v[i]; old != old || v > old {
					n.recent.v[i] = v
				}
			}
		}
	}
	for i, v := range n.repeated.v {
		n.repeated.v[i] = min(v, earlier[i])
	}
	mo := n.motion
	come := func(back, x, y int) (u, v float32) {
		col, row := (float32(x)+0.5)*float32(cell)-0.5, (float32(y)+0.5)*float32(cell)-0.5
		u, v = lattice(n.du[back-1], n.dv[back-1], mo.Nx, mo.Ny, mo.Cell, col, row)
		return u / float32(cell), v / float32(cell)
	}

	still, moving := newRaster(lx, ly), newRaster(lx, ly)
	seen, wide, tmp := newRaster(lx, ly), newRaster(lx, ly), newRaster(lx, ly)
	for range stillPasses {
		rows(ly, func(y0, y1 int) {
			for y := y0; y < y1; y++ {
				for x := range lx {
					i := y*lx + x
					var sum, weight float32
					if v := frames[0][i]; v > 0 {
						sum, weight = v-still.v[i], 1
					}
					for back := 1; back < count; back++ {
						u, v := come(back, x, y)
						s, w := wetAt(frames[back], still.v, lx, ly, float32(x)-u, float32(y)-v)
						sum += s
						weight += w
					}
					moving.v[i] = 0
					if weight > 0.5 {
						moving.v[i] = sum / weight
					}
				}
			}
		})
		rows(ly, func(y0, y1 int) {
			var left [HistoryFrames]float32
			for y := y0; y < y1; y++ {
				for x := range lx {
					i := y*lx + x
					times := 0
					if v := frames[0][i]; v > 0 && moving.v[i] != 0 {
						left[0], times = v-moving.v[i], 1
					}
					for back := 1; back < count; back++ {
						z := frames[back][i]
						if z == 0 {
							continue
						}
						u, v := come(back, x, y)
						s, w := wetAt(moving.v, nil, lx, ly, float32(x)+u, float32(y)+v)
						if w > 0.5 {
							left[times] = z - s/w
							times++
						}
					}
					still.v[i], seen.v[i] = 0, 0
					if times >= stillTimes {
						still.v[i], seen.v[i] = median(left[:times]), 1
					}
				}
			}
		})
		copy(wide.v, still.v)
		wide.blur(stillScaleKM/(cellKM*float64(cell)), tmp)
		seen.blur(stillScaleKM/(cellKM*float64(cell)), tmp)
		for i, s := range still.v {
			if s != 0 {
				still.v[i] = s - wide.v[i]/(seen.v[i]+1e-3)
			}
		}
	}
	n.still, n.stillCell = still, cell
	return nil
}

func median(v []float32) float32 {
	slices.Sort(v)
	return (v[(len(v)-1)/2] + v[len(v)/2]) / 2
}

func thin(frame []float32, nx, ny, cell, lx, ly int, out []float32, missing float32) {
	rows(ly, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := range lx {
				var sum float32
				var wet, all, gaps int
				for yy := y * cell; yy < min((y+1)*cell, ny); yy++ {
					for _, v := range frame[yy*nx+x*cell : yy*nx+min((x+1)*cell, nx)] {
						all++
						if v != v {
							gaps++
						} else if v >= Threshold {
							sum += v
							wet++
						}
					}
				}
				out[y*lx+x] = 0
				if gaps == all {
					out[y*lx+x] = missing
				} else if 2*wet >= all {
					out[y*lx+x] = sum / float32(wet)
				}
			}
		}
	})
}

func wetAt(z, minus []float32, lx, ly int, x, y float32) (sum, weight float32) {
	if !(x >= 0 && y >= 0 && x <= float32(lx-1) && y <= float32(ly-1)) {
		return 0, 0
	}
	x0, y0 := int(x), int(y)
	x1, y1 := min(x0+1, lx-1), min(y0+1, ly-1)
	fx, fy := x-float32(x0), y-float32(y0)
	for _, c := range [4]struct {
		i int
		w float32
	}{{y0*lx + x0, (1 - fx) * (1 - fy)}, {y0*lx + x1, fx * (1 - fy)}, {y1*lx + x0, (1 - fx) * fy}, {y1*lx + x1, fx * fy}} {
		v := z[c.i]
		if v == 0 {
			continue
		}
		if minus != nil {
			v -= minus[c.i]
		}
		sum += c.w * v
		weight += c.w
	}
	return sum, weight
}

func (n *Nowcast) standingAt(col, row float32) float32 {
	c := float32(n.stillCell)
	return n.still.at((col+0.5)/c-0.5, (row+0.5)/c-0.5)
}

func (n *Nowcast) movingPart(frame, out []float32) {
	nx := n.nx
	rows(n.ny, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x, v := range frame[y*nx : (y+1)*nx] {
				if v >= Threshold {
					v = max(v-n.standingAt(float32(x), float32(y)), Threshold)
				}
				out[y*nx+x] = v
			}
		}
	})
}

func (n *Nowcast) siteIntensity(col, row, value, weight, repeatWeight float32) float32 {
	if value <= peakFree {
		return value
	}
	c := float32(n.recentCell)
	x, y := (col+0.5)/c-0.5, (row+0.5)/c-0.5
	peak := n.recent.at(x, y)
	if peak != peak {
		return value
	}
	damping := 3 * min(1, max(0, 40-value)/8)
	change := min(12, max(-damping, peak-value))
	value += weight * min(1, (value-peakFree)/5) * change

	z := n.repeated.at(x, y)
	if z > coreDBZ && z > value {
		w := repeatWeight * min(1, (value-peakFree)/6) * min(1, (z-coreDBZ)/8)
		value += w * min(14, z-value)
	}
	return value
}
