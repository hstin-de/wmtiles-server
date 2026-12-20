package area

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sync"
)

const Transition = 40.0

const kmPerDegree = 111.195

//go:embed countries.json.gz
var countriesGz []byte

var countries = sync.OnceValue(func() map[string][][]float64 {
	zr, err := gzip.NewReader(bytes.NewReader(countriesGz))
	if err != nil {
		panic(err)
	}
	var out map[string][][]float64
	if err := json.NewDecoder(zr).Decode(&out); err != nil {
		panic(err)
	}
	return out
})

type Area struct {
	name  string
	rings [][]float64
}

func Countries(codes ...string) *Area {
	a := &Area{name: fmt.Sprint(codes)}
	for _, c := range codes {
		rings, ok := countries()[c]
		if !ok {
			panic(fmt.Sprintf("area: no country %s", c))
		}
		a.rings = append(a.rings, rings...)
	}
	return a
}

func (a *Area) String() string { return a.name }

func Borders() [][]float64 {
	var out [][]float64
	for _, rings := range countries() {
		out = append(out, rings...)
	}
	return out
}

func (a *Area) Weights(nx, ny int, lat0, lon0, dx, dy float64) []float32 {
	far := float32(math.Inf(1))
	dist := make([]float32, nx*ny)
	for i := range dist {
		dist[i] = far
	}
	inside := make([]bool, nx*ny)
	crossings := make([][]float64, ny)
	west, east := min(lon0, lon0+float64(nx-1)*dx), max(lon0, lon0+float64(nx-1)*dx)
	const reach = 10.0
	for _, turn := range [3]float64{-360, 0, 360} {
		for _, ring := range a.rings {
			for i := 0; i+3 < len(ring); i += 2 {
				plon, plat, qlon, qlat := ring[i]+turn, ring[i+1], ring[i+2]+turn, ring[i+3]
				if max(plon, qlon) < west-reach || min(plon, qlon) > east+reach {
					continue
				}
				px, py := (plon-lon0)/dx, (plat-lat0)/dy
				qx, qy := (qlon-lon0)/dx, (qlat-lat0)/dy
				for y := max(int(math.Ceil(min(py, qy))), 0); y < min(int(math.Ceil(max(py, qy))), ny); y++ {
					crossings[y] = append(crossings[y], px+(float64(y)-py)/(qy-py)*(qx-px))
				}
				nearEdge(dist, nx, ny, lat0, lon0, dx, dy, plon, plat, qlon, qlat)
			}
		}
		for y, xs := range crossings {
			slices.Sort(xs)
			for i := 0; i+1 < len(xs); i += 2 {
				for x := max(int(math.Ceil(xs[i])), 0); x <= min(int(math.Floor(xs[i+1])), nx-1); x++ {
					inside[y*nx+x] = true
				}
			}
			crossings[y] = xs[:0]
		}
	}
	out := make([]float32, nx*ny)
	for i, d := range dist {
		switch {
		case inside[i]:
			out[i] = 1
		case d < Transition:
			out[i] = float32(1 - Smooth(float64(d)/Transition))
		}
	}
	return out
}

func Smooth(t float64) float64 {
	t = min(max(t, 0), 1)
	return t * t * (3 - 2*t)
}

func nearEdge(dist []float32, nx, ny int, lat0, lon0, dx, dy, plon, plat, qlon, qlat float64) {
	rows := Transition / kmPerDegree
	ya, yb := (min(plat, qlat)-rows-lat0)/dy, (max(plat, qlat)+rows-lat0)/dy
	for y := max(int(math.Ceil(min(ya, yb))), 0); y <= min(int(math.Floor(max(ya, yb))), ny-1); y++ {
		lat := lat0 + float64(y)*dy
		width := kmPerDegree * max(math.Cos(lat*math.Pi/180), 0.01)
		cols := Transition / width
		xa, xb := (min(plon, qlon)-cols-lon0)/dx, (max(plon, qlon)+cols-lon0)/dx
		py, qy := (plat-lat)*kmPerDegree, (qlat-lat)*kmPerDegree
		for x := max(int(math.Ceil(min(xa, xb))), 0); x <= min(int(math.Floor(max(xa, xb))), nx-1); x++ {
			lon := lon0 + float64(x)*dx
			px, qx := (plon-lon)*width, (qlon-lon)*width
			t := 0.0
			if l := (qx-px)*(qx-px) + (qy-py)*(qy-py); l > 0 {
				t = min(max(-(px*(qx-px)+py*(qy-py))/l, 0), 1)
			}
			if d := float32(math.Hypot(px+t*(qx-px), py+t*(qy-py))); d < dist[y*nx+x] {
				dist[y*nx+x] = d
			}
		}
	}
}
