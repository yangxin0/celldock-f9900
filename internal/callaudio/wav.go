// Package callaudio carries the sound of a call: 8000 samples a second,
// 16 bits, in blocks of 20 ms.
package callaudio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
)

const (
	Rate  = 8000
	Block = Rate / 50
)

// Recorder writes a WAV file with them on the left and this side on the
// right. Its header is kept right as it grows, so that a crash loses nothing.
type Recorder struct {
	f     *os.File
	bytes uint32
	since uint32
}

func Record(path string) (*Recorder, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	r := &Recorder{f: f}
	if _, err := f.Write(header(2, 0)); err != nil {
		f.Close()
		return nil, err
	}
	return r, nil
}

func (r *Recorder) Add(them, us []int16) error {
	b := make([]byte, 0, len(them)*4)
	for i := range them {
		var u int16
		if i < len(us) {
			u = us[i]
		}
		b = binary.LittleEndian.AppendUint16(b, uint16(them[i]))
		b = binary.LittleEndian.AppendUint16(b, uint16(u))
	}
	if _, err := r.f.Write(b); err != nil {
		return err
	}
	r.bytes += uint32(len(b))
	if r.bytes-r.since >= Rate*4*5 {
		r.since = r.bytes
		return r.sizes()
	}
	return nil
}

func (r *Recorder) sizes() error {
	_, err := r.f.WriteAt(header(2, r.bytes), 0)
	return err
}

// Seconds is how much was recorded.
func (r *Recorder) Seconds() float64 { return float64(r.bytes) / (Rate * 4) }

func (r *Recorder) Close() error {
	err := r.sizes()
	if e := r.f.Close(); err == nil {
		err = e
	}
	return err
}

func header(channels int, size uint32) []byte {
	b := append([]byte("RIFF"), 0, 0, 0, 0)
	binary.LittleEndian.PutUint32(b[4:], 36+size)
	b = append(b, "WAVEfmt "...)
	b = binary.LittleEndian.AppendUint32(b, 16)
	b = binary.LittleEndian.AppendUint16(b, 1)
	b = binary.LittleEndian.AppendUint16(b, uint16(channels))
	b = binary.LittleEndian.AppendUint32(b, Rate)
	b = binary.LittleEndian.AppendUint32(b, uint32(Rate*2*channels))
	b = binary.LittleEndian.AppendUint16(b, uint16(2*channels))
	b = binary.LittleEndian.AppendUint16(b, 16)
	b = append(b, "data"...)
	return binary.LittleEndian.AppendUint32(b, size)
}

// Mono reads a recording and mixes its sides, for listening: a caller in
// one ear only is hard to follow.
func Mono(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) < 44 || !bytes.Equal(data[:4], []byte("RIFF")) {
		return nil, errors.New("this is not a recording")
	}
	data = data[44:]
	n := len(data) / 4
	out := append(make([]byte, 0, 44+n*2), header(1, uint32(n*2))...)
	for i := range n {
		l := int16(binary.LittleEndian.Uint16(data[i*4:]))
		r := int16(binary.LittleEndian.Uint16(data[i*4+2:]))
		out = binary.LittleEndian.AppendUint16(out, uint16(Mix(l, r)))
	}
	return out, nil
}

// Mix adds two samples without wrapping round.
func Mix(a, b int16) int16 { return int16(min(max(int32(a)+int32(b), -32768), 32767)) }
