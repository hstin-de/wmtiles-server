package source

import (
	"fmt"
	"testing"
)

func TestTarHeader(t *testing.T) {
	header := func(name string, size int64, kind byte) []byte {
		h := make([]byte, 512)
		copy(h, name)
		copy(h[124:], fmt.Sprintf("%011o", size))
		h[156] = kind
		return h
	}
	name, size, end, err := tarHeader(header("HA43_N20_202612110900_00100_GB", 15879312, '0'))
	if err != nil || end || name != "HA43_N20_202612110900_00100_GB" || size != 15879312 {
		t.Errorf("file: %q, %d, %v, %v", name, size, end, err)
	}
	name, size, end, err = tarHeader(header("././@PaxHeader", 28, 'x'))
	if err != nil || end || name != "" || size != 28 {
		t.Errorf("pax header: %q, %d, %v, %v", name, size, end, err)
	}
	if _, _, end, err := tarHeader(make([]byte, 512)); err != nil || !end {
		t.Errorf("end of the tar: %v, %v", end, err)
	}
	if _, _, _, err := tarHeader(make([]byte, 100)); err == nil {
		t.Error("a short header was taken")
	}
}

func TestGrib1Messages(t *testing.T) {
	message := func(param, levelType, level, tri byte, body int) []byte {
		n := 8 + 28 + body
		m := make([]byte, n)
		copy(m, "GRIB")
		m[4], m[5], m[6], m[7] = byte(n>>16), byte(n>>8), byte(n), 1
		pds := m[8:]
		pds[8], pds[9], pds[11], pds[20] = param, levelType, level, tri
		return m
	}
	data := append(message(11, 105, 2, 0, 10), message(61, 105, 0, 4, 500)...)
	data = append(data, message(181, 105, 0, 0, 7)...)
	data = append(data, message(181, 105, 0, 4, 9)...)
	msgs, err := grib1Messages(data)
	if err != nil || len(msgs) != 4 {
		t.Fatalf("%d messages, %v", len(msgs), err)
	}
	if n := len(msgs[[4]int{61, 105, 0, 4}]); n != 8+28+500 {
		t.Errorf("the sum of precipitation has %d bytes", n)
	}
	if len(msgs[[4]int{181, 105, 0, 0}]) == len(msgs[[4]int{181, 105, 0, 4}]) {
		t.Error("the rate of rain was taken for its sum")
	}
	if _, err := grib1Messages(data[:len(data)-3]); err == nil {
		t.Error("a cut off file was taken")
	}
}
