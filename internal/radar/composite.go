package radar

import "github.com/hstin-de/wmtiles-server/internal/radar/nowcast"

func merge(dst, fill []float32) {
	for i, f := range fill {
		if f != f {
			continue
		}
		if d := dst[i]; d != d || f > d {
			dst[i] = f
		}
	}
}

func rim(dbz []float32, nx, ny, cells int) []float32 {
	height := min(ny, cells+1)
	seen := make([]byte, nx*height)
	columns := make([]int, nx)
	add := func(row []float32) {
		for x, v := range row {
			if v == v {
				columns[x]++
			}
		}
	}
	for y := 0; y < min(ny, cells); y++ {
		add(dbz[y*nx : (y+1)*nx])
	}
	side := float32(2*cells + 1)
	for y := range ny {
		if y+cells < ny {
			add(dbz[(y+cells)*nx : (y+cells+1)*nx])
		}
		row := dbz[y*nx : (y+1)*nx]
		old := seen[(y%height)*nx:][:nx]
		for x, v := range row {
			columns[x] -= int(old[x])
			old[x] = 0
			if v == v {
				old[x] = 1
			}
		}
		covered := 0
		for _, n := range columns[:min(cells, nx)] {
			covered += n
		}
		for x := range row {
			if x+cells < nx {
				covered += columns[x+cells]
			}
			if x > cells {
				covered -= columns[x-cells-1]
			}
			row[x] = min(max(2*float32(covered)/(side*side)-1, 0), 1)
		}
	}
	return dbz
}

func Despeckle(dbz []float32, nx, ny int) {
	wet := func(v float32) bool { return v >= nowcast.Threshold }
	var alone []int
	for y := 1; y < ny-1; y++ {
		row := dbz[y*nx : (y+1)*nx]
		for x := 1; x < nx-1; x++ {
			if !wet(row[x]) {
				continue
			}
			i := y*nx + x
			n := 0
			for _, j := range [8]int{i - nx - 1, i - nx, i - nx + 1, i - 1, i + 1, i + nx - 1, i + nx, i + nx + 1} {
				if wet(dbz[j]) {
					n++
				}
			}
			if n <= 1 {
				alone = append(alone, i)
			}
		}
	}
	for _, i := range alone {
		dbz[i] = NoEcho
	}
}
