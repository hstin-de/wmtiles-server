package nowcast

import (
	"math/rand/v2"
	"testing"
)

func TestLeadKeepsRainEdges(t *testing.T) {
	const nx, ny, steps = 320, 256, 12
	r := rand.New(rand.NewPCG(13, 17))
	storms := newStorms(14, nx, ny, 2, 1)
	for i := range storms.size {
		storms.size[i] = 24
		storms.peak[i] = 29
	}
	texture := make([]float32, nx*ny)
	for i := range texture {
		texture[i] = 8 * (r.Float32() - 0.5)
	}
	var frames [][]float32
	for k := -3; k <= 0; k++ {
		f := storms.frame(nx, ny, float64(k))
		for y := 0; y < ny+k; y++ {
			for x := 0; x < nx+2*k; x++ {
				i := y*nx + x
				if f[i] >= 10 {
					f[i] += texture[i-k*(nx+2)] + 4*(r.Float32()-0.5)
				}
			}
		}
		frames = append(frames, f)
	}
	n := fromFrames(frames, nx, ny, 1, steps, nil)
	defer n.Close()
	out := make([]float32, nx*ny)
	n.Lead(steps, Identity(nx, ny), out)
	start := frames[len(frames)-1]
	var hits, edges int
	for y := 1; y < ny-steps; y++ {
		for x := 1; x < nx-2*steps; x++ {
			i := y*nx + x
			j := i + steps*(nx+2)
			for _, delta := range [...]int{1, nx} {
				if (start[i] >= 20) == (start[i-delta] >= 20) {
					continue
				}
				edges++
				if (out[j] >= 20) == (start[i] >= 20) && (out[j-delta] >= 20) == (start[i-delta] >= 20) {
					hits++
				}
			}
		}
	}
	if edges == 0 || hits*5 < edges {
		t.Errorf("only %d of %d translated rain edges after one hour", hits, edges)
	}
}
