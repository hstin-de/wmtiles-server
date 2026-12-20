package nowcast

import "math"

type Mapping struct {
	Nx, Ny   int
	Every    int
	Lx, Ly   int
	Col, Row []float32
}

func NewMapping(nx, ny int, position func(x, y int) (col, row float64)) *Mapping {
	const every = 8
	m := &Mapping{Nx: nx, Ny: ny, Every: every, Lx: (nx+every-2)/every + 2, Ly: (ny+every-2)/every + 2}
	m.Col, m.Row = make([]float32, m.Lx*m.Ly), make([]float32, m.Lx*m.Ly)
	rows(m.Ly, func(y0, y1 int) {
		for j := y0; j < y1; j++ {
			for i := range m.Lx {
				c, r := position(i*every, j*every)
				m.Col[j*m.Lx+i], m.Row[j*m.Lx+i] = float32(c), float32(r)
			}
		}
	})
	return m
}

func Identity(nx, ny int) *Mapping {
	return NewMapping(nx, ny, func(x, y int) (float64, float64) { return float64(x), float64(y) })
}

func (m *Mapping) between(lattice []float32, y int, dst []float32) {
	j := y / m.Every
	fy := float32(y-j*m.Every) / float32(m.Every)
	a, b := lattice[j*m.Lx:(j+1)*m.Lx], lattice[(j+1)*m.Lx:(j+2)*m.Lx]
	step := 1 / float32(m.Every)
	for i := 0; i*m.Every < len(dst); i++ {
		left := a[i] + (b[i]-a[i])*fy
		slope := (a[i+1] + (b[i+1]-a[i+1])*fy - left) * step
		seg := dst[i*m.Every : min((i+1)*m.Every, len(dst))]
		for k := range seg {
			seg[k] = left + slope*float32(k)
		}
	}
}

var nan = float32(math.NaN())

func Warp(frame []float32, nx, ny int, m *Mapping, out []float32) {
	rows(m.Ny, func(y0, y1 int) {
		col, row := make([]float32, m.Nx), make([]float32, m.Nx)
		for y := y0; y < y1; y++ {
			m.between(m.Col, y, col)
			m.between(m.Row, y, row)
			dst := out[y*m.Nx : (y+1)*m.Nx]
			for x := range dst {
				dst[x] = sample(frame, nx, ny, col[x], row[x])
			}
		}
	})
}

func sample(frame []float32, nx, ny int, c, r float32) float32 {
	if !(c > -0.5 && r > -0.5 && c < float32(nx)-0.5 && r < float32(ny)-0.5) {
		return nan
	}
	c, r = max(c, 0), max(r, 0)
	x0, y0 := int(c), int(r)
	x1, y1 := min(x0+1, nx-1), min(y0+1, ny-1)
	fx, fy := c-float32(x0), r-float32(y0)
	a, b := frame[y0*nx+x0], frame[y0*nx+x1]
	p, q := frame[y1*nx+x0], frame[y1*nx+x1]
	if a == a && b == b && p == p && q == q {
		return (a+(b-a)*fx)*(1-fy) + (p+(q-p)*fx)*fy
	}
	if fx >= 0.5 {
		a, p = b, q
	}
	if fy >= 0.5 {
		a = p
	}
	return a
}

func weights(f float32) (a, b, c, d float32) {
	return ((-f+2)*f - 1) * f / 2, ((3*f-5)*f*f + 2) / 2, ((-3*f+4)*f + 1) * f / 2, (f - 1) * f * f / 2
}

func cubic(field []float32, stride, cx, cy int, fx, fy float32) float32 {
	v00, v01 := field[cy*stride+cx], field[cy*stride+cx+1]
	v10, v11 := field[(cy+1)*stride+cx], field[(cy+1)*stride+cx+1]
	if v00 == v01 && v00 == v10 && v00 == v11 {
		top, bottom := field[(cy-1)*stride+cx-1:][:4], field[(cy+2)*stride+cx-1:][:4]
		ring := top[0] + top[1] + top[2] + top[3] + bottom[0] + bottom[1] + bottom[2] + bottom[3]
		ring += field[cy*stride+cx-1] + field[cy*stride+cx+2]
		ring += field[(cy+1)*stride+cx-1] + field[(cy+1)*stride+cx+2]
		if ring != ring {
			return nan
		}
		return v00
	}
	a, b, c, d := weights(fx)
	p, q, r, s := weights(fy)
	row := func(y int) float32 {
		v := field[y*stride+cx-1 : y*stride+cx+3]
		return a*v[0] + b*v[1] + c*v[2] + d*v[3]
	}
	lo, hi := min(v00, v01, v10, v11), max(v00, v01, v10, v11)
	return min(max(p*row(cy-1)+q*row(cy)+r*row(cy+1)+s*row(cy+2), lo), hi)
}

func (n *Nowcast) render(steps int, field []float32, stride int, m *Mapping, out []float32) {
	nx, ny := n.nx, n.ny
	coverage := n.peak
	if coverage == nil {
		coverage = n.newest
	}
	var du, dv []float32
	if steps > 0 {
		du, dv = make([]float32, len(m.Col)), make([]float32, len(m.Col))
		mo := n.motion
		for i := range du {
			du[i], dv[i] = lattice(n.du[steps-1], n.dv[steps-1], mo.Nx, mo.Ny, mo.Cell, m.Col[i], m.Row[i])
		}
	}
	repeatWeight := min(1, float32(steps)/recentFrames)
	weight := min(0.55, float32(steps)/16) * float32(1-n.coreWeight)
	right, bottom := float32(nx)-0.5, float32(ny)-0.5
	rows(m.Ny, func(y0, y1 int) {
		col, row := make([]float32, m.Nx), make([]float32, m.Nx)
		u, v := make([]float32, m.Nx), make([]float32, m.Nx)
		for y := y0; y < y1; y++ {
			m.between(m.Col, y, col)
			m.between(m.Row, y, row)
			if du != nil {
				m.between(du, y, u)
				m.between(dv, y, v)
			}
			dst := out[y*m.Nx : (y+1)*m.Nx]
			for x := range dst {
				c, r := col[x], row[x]
				if !(c > -0.5 && r > -0.5 && c < right && r < bottom) {
					dst[x] = nan
					continue
				}
				at, down := c, r
				c, r = c-u[x], r-v[x]
				if !(c > -0.5 && r > -0.5 && c < right && r < bottom) {
					dst[x] = nan
					continue
				}
				if w := coverage[int(r+0.5)*nx+int(c+0.5)]; w != w {
					dst[x] = nan
					continue
				}
				c, r = max(c, 0), max(r, 0)
				cx, cy := int(c), int(r)
				x1, y1 := min(cx+1, nx-1), min(cy+1, ny-1)
				fx, fy := c-float32(cx), r-float32(cy)
				var value float32
				if cx >= 1 && cy >= 1 && cx < nx-2 && cy < ny-2 {
					value = cubic(field, stride, cx, cy, fx, fy)
				} else {
					a, b := field[cy*stride+cx], field[cy*stride+x1]
					p, q := field[y1*stride+cx], field[y1*stride+x1]
					value = (a+(b-a)*fx)*(1-fy) + (p+(q-p)*fx)*fy
				}
				if value != value {
					value = field[int(r+0.5)*stride+int(c+0.5)]
				}
				if n.still != nil && value > 0 {
					stay := min(float32(steps)/stillHandover, 1)
					value += (stay*n.standingAt(at, down) + (1-stay)*n.standingAt(c, r)) * min(value/Threshold, 1)
					value = n.siteIntensity(at, down, value, weight, repeatWeight)
				}
				dst[x] = value
			}
		}
	})
}

func lattice(us, vs []float32, lx, ly, cell int, col, row float32) (u, v float32) {
	x := (col+0.5)/float32(cell) - 0.5
	y := (row+0.5)/float32(cell) - 0.5
	x = min(max(x, 0), float32(lx-1))
	y = min(max(y, 0), float32(ly-1))
	x0, y0 := int(x), int(y)
	x1, y1 := min(x0+1, lx-1), min(y0+1, ly-1)
	fx, fy := x-float32(x0), y-float32(y0)
	i00, i01, i10, i11 := y0*lx+x0, y0*lx+x1, y1*lx+x0, y1*lx+x1
	u = (us[i00]+(us[i01]-us[i00])*fx)*(1-fy) + (us[i10]+(us[i11]-us[i10])*fx)*fy
	v = (vs[i00]+(vs[i01]-vs[i00])*fx)*(1-fy) + (vs[i10]+(vs[i11]-vs[i10])*fx)*fy
	return u, v
}

type Flow struct {
	m    *Motion
	u, v []float32
}

func (m *Motion) Flow(lead int) *Flow {
	n := m.Nx * m.Ny
	f := &Flow{m: m, u: make([]float32, n), v: make([]float32, n)}
	w := min(float32(lead)/handover, 1)
	w = w * w * (3 - 2*w)
	for i := range f.u {
		f.u[i] = m.U[i] + w*(m.WideU[i]-m.U[i])
		f.v[i] = m.V[i] + w*(m.WideV[i]-m.V[i])
	}
	return f
}

func (f *Flow) At(col, row float32) (u, v float32) {
	return lattice(f.u, f.v, f.m.Nx, f.m.Ny, f.m.Cell, col, row)
}

func displacements(m *Motion, steps int) (du, dv [][]float32) {
	n := m.Nx * m.Ny
	du, dv = make([][]float32, steps), make([][]float32, steps)
	cell := float32(m.Cell)
	for k := range steps {
		f := m.Flow(k)
		us, vs := f.u, f.v
		du[k], dv[k] = make([]float32, n), make([]float32, n)
		for y := range m.Ny {
			for x := range m.Nx {
				i := y*m.Nx + x
				col, row := (float32(x)+0.5)*cell-0.5, (float32(y)+0.5)*cell-0.5
				var pu, pv float32
				if k > 0 {
					pu, pv = du[k-1][i], dv[k-1][i]
				}
				const upstream = 1.5
				u, v := lattice(us, vs, m.Nx, m.Ny, m.Cell, col-pu*upstream, row-pv*upstream)
				du[k][i], dv[k][i] = pu+u, pv+v
			}
		}
	}
	return du, dv
}

func (m *Motion) Move(frame []float32, nx, ny, steps int, out []float32) {
	du, dv := displacements(m, steps)
	u, v := du[steps-1], dv[steps-1]
	rows(ny, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := range nx {
				dx, dy := lattice(u, v, m.Nx, m.Ny, m.Cell, float32(x), float32(y))
				out[y*nx+x] = sample(frame, nx, ny, float32(x)-dx, float32(y)-dy)
			}
		}
	})
}
