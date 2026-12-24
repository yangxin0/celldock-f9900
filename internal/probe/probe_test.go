package probe

import (
	"math"
	"testing"
)

func TestFindingABeep(t *testing.T) {
	stereo := channel(Beeps(2, 1000), 2, 0)
	if len(stereo) != rate {
		t.Fatal(len(stereo))
	}
	var at8k []float64
	for i := 0; i < len(stereo); i += 6 {
		at8k = append(at8k, stereo[i])
	}
	if got := strongest(at8k, 1000); got < 0.95 {
		t.Error("a beep isn't found:", got)
	}
	if got := strongest(at8k, 1150); got > 0.1 {
		t.Error("another way's beep is taken for it:", got)
	}
	noise, seed := make([]float64, 8000), uint32(1)
	for i := range noise {
		seed = seed*1664525 + 1013904223
		noise[i] = float64(int32(seed)) / math.MaxInt32 * 3000
	}
	if got := strongest(noise, 1000); got > 0.2 {
		t.Error("noise is taken for a beep:", got)
	}
}
