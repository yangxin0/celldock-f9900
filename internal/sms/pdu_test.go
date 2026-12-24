package sms

import (
	"encoding/hex"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestKnownPDU(t *testing.T) {
	// "hellohello" to +46708251358, the standard worked example.
	p, err := Encode("+46 708 251 358", "hellohello", 1)
	if err != nil || len(p) != 1 {
		t.Fatal(p, err)
	}
	if want := "0001000B916407281553F800000AE8329BFD4697D9EC37"; p[0].Hex != want || p[0].Length != 22 {
		t.Fatalf("got  %s %d\nwant %s", p[0].Hex, p[0].Length, want)
	}
}

// decode reads a PDU of ours back.
func decode(t *testing.T, p PDU) (text string, seq, total int) {
	b, err := hex.DecodeString(p.Hex)
	if err != nil || len(b)-1 != p.Length {
		t.Fatalf("length %d, said %d: %v", len(b)-1, p.Length, err)
	}
	b = b[1:]
	joined := b[0]&0x40 != 0
	b = b[2:]
	b = b[2+(int(b[0])+1)/2:]
	coding, n, data := b[1], int(b[2]), b[3:]
	skip := 0
	if joined {
		total, seq, skip = int(data[4]), int(data[5]), 6
	}
	if coding == 8 {
		if n != len(data) || n > 140 {
			t.Fatalf("%d bytes, said %d", len(data), n)
		}
		var u []uint16
		for i := skip; i < len(data); i += 2 {
			u = append(u, uint16(data[i])<<8|uint16(data[i+1]))
		}
		return string(utf16.Decode(u)), seq, total
	}
	if len(data) > 140 || n > 160 {
		t.Fatalf("too long: %d bytes, %d characters", len(data), n)
	}
	if joined {
		skip = 7
	}
	letters, esc := []rune(basic), false
	for i := skip; i < n; i++ {
		bit := i * 7
		v := uint16(data[bit/8]) >> (bit % 8)
		if bit%8 > 1 {
			v |= uint16(data[bit/8+1]) << (8 - bit%8)
		}
		v &= 0x7f
		if v == 0x1b {
			esc = true
			continue
		}
		r := letters[v]
		if esc {
			for k, e := range extended {
				if uint16(e) == v {
					r = k
				}
			}
			esc = false
		}
		text += string(r)
	}
	return text, seq, total
}

func TestTextsComeBackWhole(t *testing.T) {
	for _, c := range []struct {
		text  string
		parts int
	}{
		{"Can we come at 7 instead?", 1},
		{strings.Repeat("a", 160), 1}, {strings.Repeat("a", 161), 2},
		{strings.Repeat("a", 152) + "€" + strings.Repeat("b", 20), 2}, // an extended character never straddles parts
		{"您的本月流量已使用 1.2 GB。", 1},
		{strings.Repeat("好", 70), 1}, {strings.Repeat("好", 71), 2},
		{strings.Repeat("好", 66) + "😀" + strings.Repeat("好", 10), 2},
	} {
		pdus, err := Encode("10000", c.text, 9)
		if err != nil || len(pdus) != c.parts {
			t.Errorf("%.12q: %d parts, want %d: %v", c.text, len(pdus), c.parts, err)
			continue
		}
		got := ""
		for i, p := range pdus {
			s, seq, total := decode(t, p)
			if len(pdus) > 1 && (seq != i+1 || total != len(pdus)) {
				t.Errorf("part %d says %d of %d", i+1, seq, total)
			}
			got += s
		}
		if got != c.text {
			t.Errorf("got %q\nwant %q", got, c.text)
		}
	}
}

func TestRefused(t *testing.T) {
	for _, n := range []string{"", "Lin Wei", "12+3", strings.Repeat("1", 21)} {
		if _, err := Encode(n, "hi", 1); err == nil {
			t.Errorf("%q was taken for a number", n)
		}
	}
	if _, err := Encode("10000", strings.Repeat("好", 700), 1); err == nil {
		t.Error("too long a text was taken")
	}
}
