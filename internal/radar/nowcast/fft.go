package nowcast

/*
#cgo pkg-config: fftw3f
#cgo LDFLAGS: -lfftw3f_threads
#include <fftw3.h>

static fftwf_plan make_plan(int ny, int nx, int forward) {
    fftwf_complex *buf = fftwf_alloc_complex((size_t)ny * (nx / 2 + 1));
    fftwf_plan p = forward
        ? fftwf_plan_dft_r2c_2d(ny, nx, (float *)buf, buf, FFTW_ESTIMATE)
        : fftwf_plan_dft_c2r_2d(ny, nx, buf, (float *)buf, FFTW_ESTIMATE);
    fftwf_free(buf);
    return p;
}
*/
import "C"

import (
	"runtime"
	"sync"
	"unsafe"
)

type fft struct {
	nx, ny           int
	forward, inverse C.fftwf_plan
}

var (
	planner sync.Mutex
	plans   = map[[2]int]*fft{}
)

func plan(nx, ny int) *fft {
	planner.Lock()
	defer planner.Unlock()
	if p := plans[[2]int{nx, ny}]; p != nil {
		return p
	}
	p := &fft{nx: nx, ny: ny}
	if len(plans) == 0 && C.fftwf_init_threads() == 0 {
		panic("FFTW thread initialization failed")
	}
	threads := 1
	if nx*ny >= 1<<20 {
		threads = min(6, runtime.GOMAXPROCS(0))
	}
	C.fftwf_plan_with_nthreads(C.int(threads))
	p.forward = C.make_plan(C.int(ny), C.int(nx), 1)
	C.fftwf_plan_with_nthreads(C.int(min(threads, 3)))
	p.inverse = C.make_plan(C.int(ny), C.int(nx), 0)
	plans[[2]int{nx, ny}] = p
	return p
}

func (p *fft) stride() int { return 2 * (p.nx/2 + 1) }
func (p *fft) bins() int   { return p.ny * (p.nx/2 + 1) }

func realView(s []complex64) []float32 {
	return unsafe.Slice((*float32)(unsafe.Pointer(&s[0])), 2*len(s))
}

func (p *fft) spectrum(buf []complex64) {
	ptr := unsafe.Pointer(&buf[0])
	C.fftwf_execute_dft_r2c(p.forward, (*C.float)(ptr), (*C.fftwf_complex)(ptr))
}

func (p *fft) field(buf []complex64) []float32 {
	ptr := unsafe.Pointer(&buf[0])
	C.fftwf_execute_dft_c2r(p.inverse, (*C.fftwf_complex)(ptr), (*C.float)(ptr))
	return realView(buf)
}

func allocComplex(n int) []complex64 {
	return unsafe.Slice((*complex64)(unsafe.Pointer(C.fftwf_alloc_complex(C.size_t(n)))), n)
}

func freeComplex(b []complex64) {
	if b != nil {
		C.fftwf_free(unsafe.Pointer(&b[0]))
	}
}

func smooth(n int) int {
	for ; ; n++ {
		m := n
		for _, p := range [...]int{2, 3, 5, 7} {
			for m%p == 0 {
				m /= p
			}
		}
		if m == 1 {
			return n
		}
	}
}
