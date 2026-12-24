package callaudio

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestMuLaw(t *testing.T) {
	if b := EncodeMuLaw([]int16{0, 32767, -32768}); b[0] != 0xff || b[1] != 0x80 || b[2] != 0x00 {
		t.Fatalf("% x", b)
	}
	for _, s := range []int16{0, 100, -100, 1000, -5000, 20000, -32000} {
		got := DecodeMuLaw(EncodeMuLaw([]int16{s}))[0]
		if d := int(got) - int(s); d > 1100 || d < -1100 || (s < 2000 && s > -2000 && (d > 40 || d < -40)) {
			t.Errorf("%d came back as %d", s, got)
		}
	}
}

func TestRecordingIsReadableBeforeItIsClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.wav")
	r, err := Record(path)
	if err != nil {
		t.Fatal(err)
	}
	them, us := make([]int16, Block), make([]int16, Block)
	for i := range them {
		them[i], us[i] = 30000, 10000
	}
	for range 300 { // 6 s
		if err := r.Add(them, us); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := os.ReadFile(path)
	if n := binary.LittleEndian.Uint32(data[40:]); n != Rate*4*5 {
		t.Fatalf("the header says %d", n)
	}
	if err := r.Close(); err != nil || r.Seconds() != 6 {
		t.Fatal(err, r.Seconds())
	}
	mono, err := Mono(path)
	if err != nil || len(mono) != 44+Rate*2*6 || int16(binary.LittleEndian.Uint16(mono[44:])) != 32767 {
		t.Fatal(len(mono), err)
	}
}

func TestNotReadyUntilATestCallSaysSo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audio.json")
	a := ALSA{path}
	if !errors.Is(a.Ready(), ErrNotSetUp) {
		t.Fatal(a.Ready())
	}
	_ = os.WriteFile(path, []byte(`{"ready":false,"playback":"hw:0,0"}`), 0o600)
	if !errors.Is(a.Ready(), ErrNotSetUp) {
		t.Fatal(a.Ready())
	}
	_ = os.WriteFile(path, []byte(`{"ready":true,"playback":"hw:0,0"}`), 0o600)
	if a.Ready() != nil {
		t.Fatal(a.Ready())
	}
}
