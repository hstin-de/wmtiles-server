package tiff

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

type Image struct {
	Nx, Ny      int
	West, North float64
	DX, DY      float64
	Geo         map[uint16]float64
	Data        []float32
}

const (
	tagWidth        = 256
	tagHeight       = 257
	tagBits         = 258
	tagCompression  = 259
	tagStripOffsets = 273
	tagSamples      = 277
	tagRowsPerStrip = 278
	tagStripBytes   = 279
	tagPredictor    = 317
	tagTileWidth    = 322
	tagSampleFormat = 339
	tagPixelScale   = 33550
	tagTiepoint     = 33922
	tagGeoKeys      = 34735
	tagGeoDoubles   = 34736
)

type entry struct {
	kind  uint16
	count uint32
	value []byte
}

type file struct {
	b     []byte
	order binary.ByteOrder
	tags  map[uint16]entry
}

var sizes = map[uint16]int{1: 1, 2: 1, 3: 2, 4: 4, 5: 8, 6: 1, 7: 1, 8: 2, 9: 4, 10: 8, 11: 4, 12: 8}

func (f *file) numbers(tag uint16) ([]float64, error) {
	e, ok := f.tags[tag]
	if !ok {
		return nil, fmt.Errorf("tiff: no tag %d", tag)
	}
	size := sizes[e.kind]
	if size == 0 || e.kind == 5 || e.kind == 10 {
		return nil, fmt.Errorf("tiff: tag %d has type %d", tag, e.kind)
	}
	n := int(e.count)
	raw := e.value
	if n*size > 4 {
		off := int(f.order.Uint32(e.value))
		if off < 0 || off+n*size > len(f.b) {
			return nil, fmt.Errorf("tiff: tag %d lies outside the file", tag)
		}
		raw = f.b[off:]
	}
	out := make([]float64, n)
	for i := range out {
		v := raw[i*size:]
		switch e.kind {
		case 3, 8:
			out[i] = float64(f.order.Uint16(v))
		case 4, 9:
			out[i] = float64(f.order.Uint32(v))
		case 11:
			out[i] = float64(math.Float32frombits(f.order.Uint32(v)))
		case 12:
			out[i] = math.Float64frombits(f.order.Uint64(v))
		default:
			out[i] = float64(v[0])
		}
	}
	return out, nil
}

func (f *file) number(tag uint16, fallback float64) float64 {
	v, err := f.numbers(tag)
	if err != nil || len(v) == 0 {
		return fallback
	}
	return v[0]
}

func (f *file) geoKeys() map[uint16]float64 {
	keys := map[uint16]float64{}
	dir, err := f.numbers(tagGeoKeys)
	if err != nil {
		return keys
	}
	doubles, _ := f.numbers(tagGeoDoubles)
	for i := 4; i+3 < len(dir); i += 4 {
		id, where, at := uint16(dir[i]), int(dir[i+1]), int(dir[i+3])
		switch {
		case where == 0:
			keys[id] = dir[i+3]
		case where == tagGeoDoubles && at < len(doubles):
			keys[id] = doubles[at]
		}
	}
	return keys
}

func Decode(b []byte) (*Image, error) {
	if len(b) < 8 {
		return nil, errors.New("tiff: file too short")
	}
	f := &file{b: b, tags: map[uint16]entry{}}
	switch string(b[:2]) {
	case "II":
		f.order = binary.LittleEndian
	case "MM":
		f.order = binary.BigEndian
	default:
		return nil, errors.New("tiff: not a TIFF file")
	}
	if f.order.Uint16(b[2:]) != 42 {
		return nil, errors.New("tiff: not a classic TIFF file")
	}
	dir := int(f.order.Uint32(b[4:]))
	if dir < 8 || dir+2 > len(b) {
		return nil, errors.New("tiff: directory outside the file")
	}
	n := int(f.order.Uint16(b[dir:]))
	if dir+2+n*12 > len(b) {
		return nil, errors.New("tiff: directory outside the file")
	}
	for i := range n {
		e := b[dir+2+i*12:]
		f.tags[f.order.Uint16(e)] = entry{kind: f.order.Uint16(e[2:]), count: f.order.Uint32(e[4:]), value: e[8:12]}
	}

	if _, tiled := f.tags[tagTileWidth]; tiled {
		return nil, errors.New("tiff: tiles are not read, only strips")
	}
	if f.number(tagBits, 1) != 32 || f.number(tagSampleFormat, 1) != 3 || f.number(tagSamples, 1) != 1 {
		return nil, errors.New("tiff: not one band of float32")
	}
	if f.number(tagPredictor, 1) != 1 {
		return nil, errors.New("tiff: a predictor is not read")
	}
	img := &Image{Nx: int(f.number(tagWidth, 0)), Ny: int(f.number(tagHeight, 0))}
	if img.Nx <= 0 || img.Ny <= 0 || img.Nx > 1<<15 || img.Ny > 1<<15 {
		return nil, errors.New("tiff: no size")
	}
	scale, err := f.numbers(tagPixelScale)
	if err != nil || len(scale) < 2 {
		return nil, errors.New("tiff: no pixel scale, the file has no georeference")
	}
	tie, err := f.numbers(tagTiepoint)
	if err != nil || len(tie) < 6 {
		return nil, errors.New("tiff: no tiepoint, the file has no georeference")
	}
	img.DX, img.DY = scale[0], scale[1]
	img.West, img.North = tie[3]-tie[0]*scale[0], tie[4]+tie[1]*scale[1]
	img.Geo = f.geoKeys()

	offsets, err := f.numbers(tagStripOffsets)
	if err != nil {
		return nil, err
	}
	counts, err := f.numbers(tagStripBytes)
	if err != nil {
		return nil, err
	}
	rows := int(min(f.number(tagRowsPerStrip, float64(img.Ny)), float64(img.Ny)))
	if rows <= 0 || len(offsets) != len(counts) || len(offsets) != (img.Ny+rows-1)/rows {
		return nil, errors.New("tiff: strips do not cover the image")
	}
	compression := int(f.number(tagCompression, 1))
	img.Data = make([]float32, img.Nx*img.Ny)
	buf := make([]byte, rows*img.Nx*4)
	for i := range offsets {
		off, cnt := int(offsets[i]), int(counts[i])
		if off < 0 || cnt < 0 || off+cnt > len(b) {
			return nil, errors.New("tiff: strip outside the file")
		}
		first := i * rows
		want := min(rows, img.Ny-first) * img.Nx * 4
		raw := b[off : off+cnt]
		switch compression {
		case 1:
		case 5:
			if raw, err = unlzw(buf[:0], raw, want); err != nil {
				return nil, err
			}
		case 8, 32946:
			zr, err := zlib.NewReader(bytes.NewReader(raw))
			if err != nil {
				return nil, fmt.Errorf("tiff: %w", err)
			}
			if _, err = io.ReadFull(zr, buf[:want]); err != nil {
				return nil, fmt.Errorf("tiff: %w", err)
			}
			raw = buf[:want]
		default:
			return nil, fmt.Errorf("tiff: compression %d is not read", compression)
		}
		if len(raw) < want {
			return nil, errors.New("tiff: strip too short")
		}
		dst := img.Data[first*img.Nx:]
		for k := 0; k < want/4; k++ {
			dst[k] = math.Float32frombits(f.order.Uint32(raw[k*4:]))
		}
	}
	return img, nil
}

func unlzw(dst, src []byte, want int) ([]byte, error) {
	const clear, end, first = 256, 257, 258
	var prefix [4096]uint16
	var suffix, head [4096]byte
	var length [4096]uint16
	for i := range 256 {
		suffix[i], head[i], length[i] = byte(i), byte(i), 1
	}
	next, width := first, uint(9)
	prev := -1
	var bits uint32
	var have uint
	pos := 0
	for len(dst) < want {
		for have < width {
			if pos >= len(src) {
				return nil, errors.New("tiff: LZW data ends early")
			}
			bits = bits<<8 | uint32(src[pos])
			pos++
			have += 8
		}
		code := int(bits >> (have - width) & (1<<width - 1))
		have -= width
		if code == end {
			break
		}
		if code == clear {
			next, width, prev = first, 9, -1
			continue
		}
		if prev >= 0 && next < 4096 {
			prefix[next] = uint16(prev)
			length[next] = length[prev] + 1
			head[next] = head[prev]
			if code == next {
				suffix[next] = head[prev]
			} else if code < next {
				suffix[next] = head[code]
			}
			next++
		}
		if code >= next {
			return nil, errors.New("tiff: LZW code out of order")
		}
		n := int(length[code])
		start := len(dst)
		if start+n > cap(dst) {
			return nil, errors.New("tiff: LZW strip too long")
		}
		dst = dst[:start+n]
		for c, k := code, start+n-1; k >= start; k-- {
			dst[k] = suffix[c]
			c = int(prefix[c])
		}
		prev = code
		if next+1 >= 1<<width && width < 12 {
			width++
		}
	}
	if len(dst) < want {
		return nil, errors.New("tiff: LZW strip too short")
	}
	return dst[:want], nil
}
