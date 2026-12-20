package solar

import (
	"math"
	"time"
)

const Constant = 1367.7

var riseSine = math.Sin(-0.833 * math.Pi / 180)

func rad(deg float64) float64 { return deg * math.Pi / 180 }

func position(t time.Time) (declination, eqTime, distance float64) {
	n := float64(t.Unix())/86400 + 2440587.5 - 2451545
	mean := math.Mod(280.460+0.9856474*n, 360)
	anomaly := rad(357.528 + 0.9856003*n)
	ecliptic := rad(mean + 1.915*math.Sin(anomaly) + 0.020*math.Sin(2*anomaly))
	tilt := rad(23.439 - 0.0000004*n)
	declination = math.Asin(math.Sin(tilt)*math.Sin(ecliptic)) * 180 / math.Pi
	ascension := math.Atan2(math.Cos(tilt)*math.Sin(ecliptic), math.Cos(ecliptic)) * 180 / math.Pi
	eqTime = (math.Mod(mean-ascension+540, 360) - 180) / 15
	distance = 1.00014 - 0.01671*math.Cos(anomaly) - 0.00014*math.Cos(2*anomaly)
	return declination, eqTime, distance
}

type Hour struct {
	t1, p1, p10        float64
	distance           float64
	angle, declination float64
}

func HourBefore(t time.Time) Hour {
	dec, eq, dist := position(t)
	t = t.UTC()
	ut := float64(t.Hour()) + float64(t.Minute())/60 + float64(t.Second())/3600
	return Hour{
		t1: rad(90 - dec), p1: rad(-15 * (ut - 12 + eq)), p10: rad(-15 * (ut - 1 - 12 + eq)),
		distance: dist, angle: rad(15 * (ut - 12 + eq)), declination: rad(dec),
	}
}

type Row struct {
	h              Hour
	sin, cos       float64
	night, allDay  bool
	halfDay        float64
	sinLat, cosLat float64
}

func (h Hour) Row(lat float64) Row {
	t0 := rad(90 - lat)
	r := Row{h: h, sin: math.Sin(t0) * math.Sin(h.t1), cos: math.Cos(t0) * math.Cos(h.t1), sinLat: math.Sin(rad(lat)), cosLat: math.Cos(rad(lat))}
	switch arg := -r.cos / r.sin; {
	case arg > 1 || math.IsNaN(arg):
		r.night = true
	case arg < -1:
		r.allDay, r.halfDay = true, math.Pi
	default:
		r.halfDay = math.Acos(arg)
	}
	return r
}

func (r Row) daylight(lon, cutoff float64) (integral, span float64) {
	if r.night {
		return 0, 0
	}
	h := r.h
	p0 := rad(lon)
	p0 -= 2 * math.Pi * math.Round((p0-h.p1)/(2*math.Pi))
	half := r.halfDay - cutoff
	if r.allDay {
		half = math.Pi
	}
	sunrise, sunset := p0+half, p0-half
	if h.p10 < sunset || h.p1 > sunrise {
		return 0, 0
	}
	a, b := min(sunrise, h.p10), max(sunset, h.p1)
	left := r.sin*math.Sin(a-p0) + a*r.cos
	right := r.sin*math.Sin(b-p0) + b*r.cos
	return left - right, a - b
}

func (r Row) Terrestrial(lon float64) float32 {
	integral, _ := r.daylight(lon, 0)
	return float32(max(integral/(r.h.p10-r.h.p1), 0) / (r.h.distance * r.h.distance) * Constant)
}

func (r Row) IsDay(lon float64) bool {
	return r.sinLat*math.Sin(r.h.declination)+r.cosLat*math.Cos(r.h.declination)*math.Cos(r.h.angle+rad(lon)) > riseSine
}

func (r Row) DirectNormal(lon float64, direct float32) float32 {
	if direct != direct {
		return direct
	}
	if direct <= 0 {
		return 0
	}
	const cutoff = 3 * math.Pi / 180
	integral, span := r.daylight(lon, cutoff)
	if span == 0 {
		return 0
	}
	return float32(float64(direct) / max(integral/max(span, 0.001), math.Sin(cutoff)))
}

func (r Row) Sunshine(lon float64, direct float32) float32 {
	if direct != direct {
		return direct
	}
	if direct <= 0 {
		return 0
	}
	integral, span := r.daylight(lon, 0)
	if span == 0 {
		return 0
	}
	seconds := 3600 * math.Abs(span/(r.h.p10-r.h.p1))
	normal := float64(direct)
	if elevation := integral / max(span, 0.001); elevation > 0.0001 {
		normal /= elevation
	}
	return float32(min(max(normal-60, 0)/120*seconds, seconds))
}
