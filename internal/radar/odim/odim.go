package odim

/*
#cgo pkg-config: hdf5
#include "h5.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"sync"
	"time"
	"unsafe"
)

type Composite struct {
	Time           time.Time
	End            time.Time
	Nx, Ny         int
	ProjDef        string
	XScale, YScale float64
	LLLon, LLLat   float64

	Quantity     string
	Gain, Offset float64
	NoData       float64
	Undetect     float64
	HasUndetect  bool
	Raw          []float32
}

var lib sync.Mutex

func Read(file []byte, raw []float32) (*Composite, error) {
	if len(file) == 0 {
		return nil, errors.New("odim: empty file")
	}
	lib.Lock()
	defer lib.Unlock()
	fid := C.radar_h5_open(unsafe.Pointer(&file[0]), C.size_t(len(file)))
	if fid < 0 {
		return nil, errors.New("odim: not an HDF5 file")
	}
	defer C.radar_h5_close(fid)
	f := h5(fid)

	c := &Composite{}
	var err error
	need := func(v float64, e error) float64 {
		err = errors.Join(err, e)
		return v
	}
	if c.ProjDef, err = f.str("/where", "projdef"); err != nil {
		return nil, err
	}
	c.XScale, c.YScale = need(f.num("/where", "xscale")), need(f.num("/where", "yscale"))
	c.LLLon, c.LLLat = need(f.num("/where", "LL_lon")), need(f.num("/where", "LL_lat"))
	c.Gain, c.Offset = need(f.num("/dataset1/data1/what", "gain")), need(f.num("/dataset1/data1/what", "offset"))
	c.NoData = need(f.num("/dataset1/data1/what", "nodata"))
	if err != nil {
		return nil, err
	}
	if v, e := f.num("/dataset1/data1/what", "undetect"); e == nil {
		c.Undetect, c.HasUndetect = v, true
	}
	c.Quantity, _ = f.str("/dataset1/data1/what", "quantity")
	if c.Time, err = f.time("/what", "date", "time"); err != nil {
		return nil, err
	}
	if c.End, err = f.time("/dataset1/what", "enddate", "endtime"); err != nil {
		c.End = c.Time
	}

	const data = "/dataset1/data1/data"
	if c.Ny, c.Nx, err = f.shape(data); err != nil {
		return nil, err
	}
	if c.Raw, err = f.read(data, c.Nx*c.Ny, raw); err != nil {
		return nil, err
	}
	return c, nil
}

type h5 C.int64_t

func (f h5) num(obj, name string) (float64, error) {
	o, n := C.CString(obj), C.CString(name)
	defer C.free(unsafe.Pointer(o))
	defer C.free(unsafe.Pointer(n))
	var v C.double
	if C.radar_h5_attr_f64(C.int64_t(f), o, n, &v) != 0 {
		return 0, fmt.Errorf("odim: no %s/%s", obj, name)
	}
	return float64(v), nil
}

func (f h5) str(obj, name string) (string, error) {
	o, n := C.CString(obj), C.CString(name)
	defer C.free(unsafe.Pointer(o))
	defer C.free(unsafe.Pointer(n))
	var buf [512]C.char
	if C.radar_h5_attr_str(C.int64_t(f), o, n, &buf[0], C.size_t(len(buf))) != 0 {
		return "", fmt.Errorf("odim: no %s/%s", obj, name)
	}
	return C.GoString(&buf[0]), nil
}

func (f h5) time(obj, date, clock string) (time.Time, error) {
	d, err := f.str(obj, date)
	if err != nil {
		return time.Time{}, err
	}
	c, err := f.str(obj, clock)
	if err != nil {
		return time.Time{}, err
	}
	t, err := time.Parse("20060102150405", d+c)
	if err != nil {
		return time.Time{}, fmt.Errorf("odim: %s: %w", obj, err)
	}
	return t, nil
}

func (f h5) shape(path string) (rows, cols int, err error) {
	p := C.CString(path)
	defer C.free(unsafe.Pointer(p))
	var r, c C.int64_t
	if C.radar_h5_shape(C.int64_t(f), p, &r, &c) != 0 || r <= 0 || c <= 0 || r > 1<<15 || c > 1<<15 {
		return 0, 0, fmt.Errorf("odim: %s is not a grid", path)
	}
	return int(r), int(c), nil
}

func (f h5) read(path string, n int, buf []float32) ([]float32, error) {
	if cap(buf) < n {
		buf = make([]float32, n)
	}
	buf = buf[:n]
	p := C.CString(path)
	defer C.free(unsafe.Pointer(p))
	if C.radar_h5_read_f32(C.int64_t(f), p, (*C.float)(unsafe.Pointer(&buf[0]))) != 0 {
		return nil, fmt.Errorf("odim: reading %s failed", path)
	}
	return buf, nil
}
