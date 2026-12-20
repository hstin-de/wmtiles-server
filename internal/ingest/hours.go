package ingest

import (
	"math"

	"github.com/hstin-de/wmtiles-server/internal/model"
	"github.com/hstin-de/wmtiles/accum"
)

func perStep(in model.Field, cur accum.Field, prev *accum.Field) ([]float32, error) {
	out, covers, err := accum.Step(in.Stat.Format(), cur, prev, true)
	if err != nil {
		return nil, err
	}
	if in.Rate {
		sec := float32(covers.Seconds())
		for i := range out {
			out[i] /= sec
		}
	}
	return out, nil
}

type stepField struct {
	idx  int
	hour int
	vals []float32
}

type track struct{ a, b, c *stepField }

const (
	solarShareLimit = 0.95
	solarLeast      = 5
)

func fill(s model.Series, stat model.Stat, before int, a, b, c, d *stepField, sun func(hour int) []float32, emit func(hour int, vals []float32) error) error {
	h := c.hour
	from := before + 1
	if b != nil && stat != model.Max {
		from = b.hour + 1
	}
	if h == 0 {
		from = 0
	}
	n := h - from + 1
	switch {
	case stat == model.Sum:
		part := make([]float32, len(c.vals))
		for i := range part {
			part[i] = c.vals[i] / float32(n)
		}
		for k := from; k <= h; k++ {
			if err := emit(k, part); err != nil {
				return err
			}
		}
		return nil
	case stat == model.Mean && s.Curve == model.Solar && n > 1:
		return solarFill(from, a, b, c, d, sun, emit)
	case stat == model.Mean || stat == model.Max:
		for k := from; k <= h; k++ {
			if err := emit(k, c.vals); err != nil {
				return err
			}
		}
		return nil
	}
	if b != nil {
		for k := from; k < h; k++ {
			if err := emit(k, between(s, a, b, c, d, k)); err != nil {
				return err
			}
		}
	}
	return emit(h, c.vals)
}

func between(s model.Series, a, b, c, d *stepField, k int) []float32 {
	span := float64(c.hour - b.hour)
	f := float64(k-b.hour) / span
	out := make([]float32, len(c.vals))
	if s.Curve != model.Smooth {
		for i := range out {
			out[i] = float32(float64(b.vals[i])*(1-f) + float64(c.vals[i])*f)
		}
		return out
	}
	f2, f3 := f*f, f*f*f
	h00, h10, h01, h11 := 2*f3-3*f2+1, f3-2*f2+f, -2*f3+3*f2, f3-f2
	lo, hi := s.Range[0], s.Range[1]
	bounded := lo != 0 || hi != 0
	for i := range out {
		B, C := float64(b.vals[i]), float64(c.vals[i])
		slopeB := (C - B) / (2 * span)
		if a != nil && !math.IsNaN(float64(a.vals[i])) {
			slopeB = (C - float64(a.vals[i])) / float64(c.hour-a.hour)
		}
		slopeC := (C - B) / (2 * span)
		if d != nil && !math.IsNaN(float64(d.vals[i])) {
			slopeC = (float64(d.vals[i]) - B) / float64(d.hour-b.hour)
		}
		v := h00*B + h10*span*slopeB + h01*C + h11*span*slopeC
		if bounded {
			v = min(max(v, lo), hi)
		}
		out[i] = float32(v)
	}
	return out
}

func solarFill(from int, a, b, c, d *stepField, sun func(hour int) []float32, emit func(hour int, vals []float32) error) error {
	h := c.hour
	n := h - from + 1
	cells := len(c.vals)
	mean := func(after, to int) []float32 {
		out := make([]float32, cells)
		for k := after + 1; k <= to; k++ {
			for i, x := range sun(k) {
				out[i] += x
			}
		}
		for i := range out {
			out[i] /= float32(to - after)
		}
		return out
	}
	topC := mean(from-1, h)
	var topB, topD []float32
	if b != nil {
		start := b.hour - n
		if a != nil {
			start = a.hour
		}
		topB = mean(start, b.hour)
	}
	if d != nil {
		topD = mean(h, d.hour)
	}

	hours := make([][]float32, n)
	for k := range hours {
		hours[k] = make([]float32, cells)
	}
	for i := range cells {
		C := c.vals[i]
		if math.IsNaN(float64(C)) {
			for k := range hours {
				hours[k][i] = C
			}
			continue
		}
		kc := math.NaN()
		if topC[i] > solarLeast && C > 0 {
			kc = min(float64(C/topC[i]), solarShareLimit)
		}
		kb, kd := kc, kc
		if b != nil && !math.IsNaN(float64(b.vals[i])) && topB[i] > solarLeast {
			kb = min(float64(b.vals[i]/topB[i]), solarShareLimit)
		}
		if d != nil && !math.IsNaN(float64(d.vals[i])) && topD[i] > solarLeast {
			kd = min(float64(d.vals[i]/topD[i]), solarShareLimit)
		}
		if math.IsNaN(kb) && math.IsNaN(kc) && math.IsNaN(kd) {
			if C > 0 && topC[i] > 0 {
				for k := range hours {
					hours[k][i] = C * sun(from + k)[i] / topC[i]
				}
			}
			continue
		}
		if math.IsNaN(kc) {
			kc = kb
			if math.IsNaN(kc) {
				kc = kd
			}
		}
		if math.IsNaN(kb) {
			kb = kc
		}
		if math.IsNaN(kd) {
			kd = kc
		}
		var sum float64
		for k := range hours {
			f := float64(k+1) / float64(n)
			kt := (1-f)*(1-f)*(kb+kc)/2 + 2*(1-f)*f*kc + f*f*(kc+kd)/2
			x := max(kt, 0) * float64(sun(from + k)[i])
			hours[k][i] = float32(x)
			sum += x
		}
		scale := 1.0
		if C > solarLeast {
			scale = 0
			if sum > solarLeast {
				scale = float64(C) * float64(n) / sum
			}
		}
		for k := range hours {
			hours[k][i] = float32(float64(hours[k][i]) * scale)
		}
	}
	for k := range hours {
		if err := emit(from+k, hours[k]); err != nil {
			return err
		}
	}
	return nil
}
