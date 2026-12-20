package radar

import (
	"bytes"
	"fmt"
	"slices"
	"unsafe"

	"github.com/DataDog/zstd"
)

func rasterBytes(v []float32) []byte {
	return unsafe.Slice((*byte)(unsafe.Pointer(unsafe.SliceData(v))), 4*len(v))
}

func compress(v []float32) []byte {
	if len(v) < 65536 {
		return nil
	}
	raw := rasterBytes(v)
	var buf bytes.Buffer
	w := zstd.NewWriterLevel(&buf, 1)
	for chunk := range slices.Chunk(raw, 1<<20) {
		if _, err := w.Write(chunk); err != nil {
			w.Close()
			return nil
		}
	}
	if w.Close() != nil || buf.Len() >= len(raw) {
		return nil
	}
	return bytes.Clone(buf.Bytes())
}

func (c *composite) pack() {
	if c.dbz != nil {
		if c.packed == nil {
			c.packed = compress(c.dbz)
		}
		if c.packed != nil {
			c.dbz = nil
		}
	}
	if c.source != nil {
		if c.packedSource == nil {
			c.packedSource = compress(c.source)
		}
		if c.packedSource != nil {
			c.source = nil
		}
	}
}

func decompress(v []float32, packed []byte) ([]float32, error) {
	if len(packed) == 0 || len(v) == 0 {
		return nil, fmt.Errorf("empty radar history or destination")
	}
	dst := rasterBytes(v)
	n, err := zstd.DecompressInto(dst, packed)
	if err != nil {
		return nil, fmt.Errorf("read radar history: %w", err)
	}
	if n != len(dst) {
		return nil, fmt.Errorf("history: got %d bytes for %d cells", n, len(v))
	}
	return v, nil
}

func (c *composite) restore(cells int) error {
	if c.dbz == nil {
		var err error
		c.dbz, err = decompress(make([]float32, cells), c.packed)
		return err
	}
	return nil
}
