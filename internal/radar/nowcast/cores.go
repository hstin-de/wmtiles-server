package nowcast

func echoStats(frame []float32) (wet int, weight float64) {
	var rain, strong int
	for _, v := range frame {
		if v >= Threshold {
			wet++
		}
		if v >= 20 {
			rain++
		}
		if v >= 40 {
			strong++
		}
	}
	fraction := float64(strong) / float64(max(1, rain))
	return wet, min(1.0, max(0.0, (fraction-0.01)/0.04))
}

func (n *Nowcast) coreTrend(previous []float32, stride int, cellKM float64) {
	cell := max(1, int(1/cellKM+0.5))
	r := newRaster((n.nx+cell-1)/cell, (n.ny+cell-1)/cell)
	scale := 1 / float32(20*cell*cell)
	rows(r.ny, func(y0, y1 int) {
		for y := y0 * cell; y < min(y1*cell, n.ny); y++ {
			row := r.v[(y/cell)*r.nx:][:r.nx]
			old := previous[y*stride:][:n.nx]
			for x, v := range n.newest[y*n.nx:][:n.nx] {
				p := old[x]
				if v != v || p != p || (v <= 15 && p <= 15) {
					continue
				}
				a, b := max(0, v-15), max(0, p-15)
				row[x/cell] += (a*a - b*b) * scale
			}
		}
	})
	r.blur(7/(cellKM*float64(cell)), newRaster(r.nx, r.ny))
	n.cores, n.coreCell = r, cell
}

func (n *Nowcast) coreChange(x, y int) float32 {
	if n.coreCell == 1 {
		return n.cores.v[y*n.nx+x]
	}
	step := float32(n.coreCell)
	return n.cores.at((float32(x)+0.5)/step-0.5, (float32(y)+0.5)/step-0.5)
}
