package places

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
)

func readTile(path string) (w, h int, vals []float32, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, nil, err
	}
	if len(b) < 8 || string(b[:4]) != "II*\x00" {
		return 0, 0, nil, fmt.Errorf("%s: no little-endian TIFF", path)
	}
	le := binary.LittleEndian
	ifd := int(le.Uint32(b[4:]))
	if ifd+2 > len(b) {
		return 0, 0, nil, fmt.Errorf("%s: truncated", path)
	}
	tags := map[uint16][]uint32{}
	for i := range int(le.Uint16(b[ifd:])) {
		e := ifd + 2 + 12*i
		if e+12 > len(b) {
			return 0, 0, nil, fmt.Errorf("%s: truncated", path)
		}
		tag, typ, n := le.Uint16(b[e:]), le.Uint16(b[e+2:]), int(le.Uint32(b[e+4:]))
		size := map[uint16]int{3: 2, 4: 4}[typ]
		if size == 0 {
			continue
		}
		at := e + 8
		if n*size > 4 {
			at = int(le.Uint32(b[e+8:]))
		}
		if at+n*size > len(b) {
			return 0, 0, nil, fmt.Errorf("%s: tag %d truncated", path, tag)
		}
		v := make([]uint32, n)
		for k := range v {
			if size == 2 {
				v[k] = uint32(le.Uint16(b[at+2*k:]))
			} else {
				v[k] = le.Uint32(b[at+4*k:])
			}
		}
		tags[tag] = v
	}
	one := func(tag uint16) int {
		if len(tags[tag]) == 0 {
			return 0
		}
		return int(tags[tag][0])
	}
	if one(258) != 32 || one(259) != 8 || one(317) != 3 || one(339) != 3 || one(322) == 0 {
		return 0, 0, nil, fmt.Errorf("%s: not a deflated tiled float32 image with the floating point predictor", path)
	}
	w, h = one(256), one(257)
	tw, th := one(322), one(323)
	offs, lens := tags[324], tags[325]
	across := (w + tw - 1) / tw
	if len(offs) < across*((h+th-1)/th) || len(lens) != len(offs) {
		return 0, 0, nil, fmt.Errorf("%s: tile offsets missing", path)
	}
	vals = make([]float32, w*h)
	raw := make([]byte, tw*th*4)
	for t := range across * ((h + th - 1) / th) {
		o, n := int(offs[t]), int(lens[t])
		if o+n > len(b) {
			return 0, 0, nil, fmt.Errorf("%s: tile %d truncated", path, t)
		}
		z, err := zlib.NewReader(bytes.NewReader(b[o : o+n]))
		if err != nil {
			return 0, 0, nil, fmt.Errorf("%s: tile %d: %w", path, t, err)
		}
		if _, err := io.ReadFull(z, raw); err != nil {
			return 0, 0, nil, fmt.Errorf("%s: tile %d: %w", path, t, err)
		}
		x0, y0 := (t%across)*tw, (t/across)*th
		for r := range min(th, h-y0) {
			row := raw[r*tw*4 : (r+1)*tw*4]
			for i := 1; i < len(row); i++ {
				row[i] += row[i-1]
			}
			for c := range min(tw, w-x0) {
				bits := uint32(row[c])<<24 | uint32(row[tw+c])<<16 | uint32(row[2*tw+c])<<8 | uint32(row[3*tw+c])
				vals[(y0+r)*w+x0+c] = math.Float32frombits(bits)
			}
		}
	}
	return w, h, vals, nil
}
