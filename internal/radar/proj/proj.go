package proj

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

type Proj interface {
	Forward(lon, lat float64) (x, y float64)
	Inverse(x, y float64) (lon, lat float64)
}

const rad = math.Pi / 180

func Parse(def string) (Proj, error) {
	p := map[string]string{}
	for f := range strings.FieldsSeq(def) {
		k, v, _ := strings.Cut(strings.TrimPrefix(f, "+"), "=")
		p[k] = v
	}
	num := func(key string, fallback float64) (float64, error) {
		s, ok := p[key]
		if !ok {
			return fallback, nil
		}
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0, fmt.Errorf("proj: %s=%q", key, s)
		}
		return v, nil
	}
	var firstErr error
	get := func(key string, fallback float64) float64 {
		v, err := num(key, fallback)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		return v
	}

	a, f := 6378137.0, 1/298.257223563
	switch ell := p["ellps"]; ell {
	case "", "WGS84":
	case "GRS80":
		f = 1 / 298.257222101
	case "sphere":
		a, f = 6370997, 0
	default:
		return nil, fmt.Errorf("proj: ellipsoid %q", ell)
	}
	a = get("a", a)
	if _, ok := p["b"]; ok {
		f = (a - get("b", a)) / a
	}
	if _, ok := p["rf"]; ok {
		f = 1 / get("rf", 0)
	}
	if _, ok := p["R"]; ok {
		a, f = get("R", a), 0
	}
	if u, ok := p["units"]; ok && u != "m" {
		return nil, fmt.Errorf("proj: units %q", u)
	}
	lat0, lon0 := get("lat_0", 0), get("lon_0", 0)
	x0, y0 := get("x_0", 0), get("y_0", 0)
	k0 := get("k_0", get("k", 1))
	latTS := get("lat_ts", 90)
	if firstErr != nil {
		return nil, firstErr
	}

	switch name := p["proj"]; name {
	case "stere":
		if lat0 != 90 {
			return nil, fmt.Errorf("proj: stere with lat_0=%g, only the north polar aspect is there", lat0)
		}
		return Stereographic(a, f, latTS, lon0, x0, y0), nil
	case "laea":
		return LambertEqualArea(a, f, lat0, lon0, x0, y0), nil
	case "tmerc":
		return TransverseMercator(a, f, lat0, lon0, k0, x0, y0), nil
	default:
		return nil, fmt.Errorf("proj: projection %q", name)
	}
}

type stere struct {
	a, e, lon0, x0, y0 float64
	scale              float64
}

func Stereographic(a, f, latTS, lon0, x0, y0 float64) Proj {
	e := math.Sqrt(f * (2 - f))
	p := &stere{a: a, e: e, lon0: lon0 * rad, x0: x0, y0: y0}
	if latTS == 90 {
		p.scale = 2 * a / math.Sqrt(math.Pow(1+e, 1+e)*math.Pow(1-e, 1-e))
	} else {
		s := math.Sin(latTS * rad)
		p.scale = a * math.Cos(latTS*rad) / math.Sqrt(1-e*e*s*s) / p.t(latTS*rad)
	}
	return p
}

func (p *stere) t(phi float64) float64 {
	es := p.e * math.Sin(phi)
	return math.Tan(math.Pi/4-phi/2) / math.Pow((1-es)/(1+es), p.e/2)
}

func (p *stere) Forward(lon, lat float64) (x, y float64) {
	rho := p.scale * p.t(lat*rad)
	s, c := math.Sincos(lon*rad - p.lon0)
	return p.x0 + rho*s, p.y0 - rho*c
}

func (p *stere) Inverse(x, y float64) (lon, lat float64) {
	x, y = x-p.x0, y-p.y0
	t := math.Hypot(x, y) / p.scale
	phi := math.Pi/2 - 2*math.Atan(t)
	for range 8 {
		es := p.e * math.Sin(phi)
		next := math.Pi/2 - 2*math.Atan(t*math.Pow((1-es)/(1+es), p.e/2))
		if math.Abs(next-phi) < 1e-13 {
			phi = next
			break
		}
		phi = next
	}
	return (p.lon0 + math.Atan2(x, -y)) / rad, phi / rad
}

type laea struct {
	e, lon0, x0, y0 float64
	qp, rq, d       float64
	sinB1, cosB1    float64
	c2, c4, c6      float64
}

func LambertEqualArea(a, f, lat0, lon0, x0, y0 float64) Proj {
	e2 := f * (2 - f)
	e := math.Sqrt(e2)
	p := &laea{e: e, lon0: lon0 * rad, x0: x0, y0: y0}
	p.qp = p.q(math.Pi / 2)
	p.rq = a * math.Sqrt(p.qp/2)
	phi1 := lat0 * rad
	b1 := math.Asin(p.q(phi1) / p.qp)
	p.sinB1, p.cosB1 = math.Sincos(b1)
	s := math.Sin(phi1)
	p.d = a * math.Cos(phi1) / math.Sqrt(1-e2*s*s) / (p.rq * p.cosB1)
	e4, e6 := e2*e2, e2*e2*e2
	p.c2 = e2/3 + 31*e4/180 + 517*e6/5040
	p.c4 = 23*e4/360 + 251*e6/3780
	p.c6 = 761 * e6 / 45360
	return p
}

func (p *laea) q(phi float64) float64 {
	s := math.Sin(phi)
	if p.e == 0 {
		return 2 * s
	}
	es := p.e * s
	return (1 - p.e*p.e) * (s/(1-es*es) - math.Log((1-es)/(1+es))/(2*p.e))
}

func (p *laea) Forward(lon, lat float64) (x, y float64) {
	sinB := p.q(lat*rad) / p.qp
	cosB := math.Sqrt(1 - sinB*sinB)
	sinL, cosL := math.Sincos(lon*rad - p.lon0)
	b := p.rq * math.Sqrt(2/(1+p.sinB1*sinB+p.cosB1*cosB*cosL))
	return p.x0 + b*p.d*cosB*sinL, p.y0 + b/p.d*(p.cosB1*sinB-p.sinB1*cosB*cosL)
}

func (p *laea) Inverse(x, y float64) (lon, lat float64) {
	x, y = (x-p.x0)/p.d, (y-p.y0)*p.d
	rho := math.Hypot(x, y)
	if rho < 1e-9 {
		beta := math.Asin(p.sinB1)
		return p.lon0 / rad, p.geodetic(beta) / rad
	}
	sinC, cosC := math.Sincos(2 * math.Asin(rho/(2*p.rq)))
	beta := math.Asin(cosC*p.sinB1 + y*sinC*p.cosB1/rho)
	lam := p.lon0 + math.Atan2(x*sinC, rho*p.cosB1*cosC-y*p.sinB1*sinC)
	return lam / rad, p.geodetic(beta) / rad
}

func (p *laea) geodetic(beta float64) float64 {
	return beta + p.c2*math.Sin(2*beta) + p.c4*math.Sin(4*beta) + p.c6*math.Sin(6*beta)
}

type tmerc struct {
	lon0, x0, y0 float64
	ka           float64
	cn           float64
	alpha        [3]float64
	beta         [3]float64
	delta        [3]float64
	northing0    float64
}

func TransverseMercator(a, f, lat0, lon0, k0, x0, y0 float64) Proj {
	n := f / (2 - f)
	n2, n3 := n*n, n*n*n
	p := &tmerc{lon0: lon0 * rad, x0: x0, y0: y0}
	p.ka = k0 * a / (1 + n) * (1 + n2/4 + n2*n2/64)
	p.cn = 2 * math.Sqrt(n) / (1 + n)
	p.alpha = [3]float64{n/2 - 2*n2/3 + 5*n3/16, 13*n2/48 - 3*n3/5, 61 * n3 / 240}
	p.beta = [3]float64{n/2 - 2*n2/3 + 37*n3/96, n2/48 + n3/15, 17 * n3 / 480}
	p.delta = [3]float64{2*n - 2*n2/3 - 2*n3, 7*n2/3 - 8*n3/5, 56 * n3 / 15}
	_, p.northing0 = p.plane(0, lat0*rad)
	return p
}

func (p *tmerc) plane(dlon, phi float64) (e, n float64) {
	s := math.Sin(phi)
	t := math.Sinh(math.Atanh(s) - p.cn*math.Atanh(p.cn*s))
	xi := math.Atan2(t, math.Cos(dlon))
	eta := math.Atanh(math.Sin(dlon) / math.Sqrt(1+t*t))
	e, n = eta, xi
	for j, al := range p.alpha {
		k := float64(2 * (j + 1))
		e += al * math.Cos(k*xi) * math.Sinh(k*eta)
		n += al * math.Sin(k*xi) * math.Cosh(k*eta)
	}
	return p.ka * e, p.ka * n
}

func (p *tmerc) Forward(lon, lat float64) (x, y float64) {
	e, n := p.plane(lon*rad-p.lon0, lat*rad)
	return p.x0 + e, p.y0 + n - p.northing0
}

func (p *tmerc) Inverse(x, y float64) (lon, lat float64) {
	xi := (y - p.y0 + p.northing0) / p.ka
	eta := (x - p.x0) / p.ka
	xi1, eta1 := xi, eta
	for j, b := range p.beta {
		k := float64(2 * (j + 1))
		xi1 -= b * math.Sin(k*xi) * math.Cosh(k*eta)
		eta1 -= b * math.Cos(k*xi) * math.Sinh(k*eta)
	}
	chi := math.Asin(math.Sin(xi1) / math.Cosh(eta1))
	phi := chi
	for j, d := range p.delta {
		phi += d * math.Sin(float64(2*(j+1))*chi)
	}
	return (p.lon0 + math.Atan2(math.Sinh(eta1), math.Cos(xi1))) / rad, phi / rad
}
