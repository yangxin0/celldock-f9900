// Package sms writes outgoing texts as the PDUs a modem sends.
package sms

import (
	"encoding/hex"
	"errors"
	"strings"
	"unicode/utf16"
)

// PDU is one part of a text: Hex is what AT+CMGS takes after its prompt,
// Length the number it is given.
type PDU struct {
	Hex    string
	Length int
}

const basic = "@£$¥èéùìòÇ\nØø\rÅåΔ_ΦΓΛΩΠΨΣΘΞ\x1bÆæßÉ !\"#¤%&'()*+,-./0123456789:;<=>?¡ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÑÜ§¿abcdefghijklmnopqrstuvwxyzäöñüà"

var gsm, extended = func() (map[rune]byte, map[rune]byte) {
	m := map[rune]byte{}
	i := byte(0)
	for _, r := range basic {
		if r != 0x1b {
			m[r] = i
		}
		i++
	}
	return m, map[rune]byte{'\f': 0x0a, '^': 0x14, '{': 0x28, '}': 0x29, '\\': 0x2f, '[': 0x3c, '~': 0x3d, ']': 0x3e, '|': 0x40, '€': 0x65}
}()

// Encode splits text into as many parts as it needs. ref tells the parts of
// one text from another's.
func Encode(number, text string, ref byte) ([]PDU, error) {
	to, err := address(number)
	if err != nil {
		return nil, err
	}
	if text == "" {
		return nil, errors.New("the message is empty")
	}
	units, wide := septets(text)
	one, each := 160, 153
	if wide {
		units, one, each = ucs2(text), 70, 67
	}
	var parts [][]([]uint16)
	if size(units) <= one {
		parts = [][]([]uint16){units}
	} else {
		var part [][]uint16
		n := 0
		for _, u := range units {
			if n+len(u) > each {
				parts, part, n = append(parts, part), nil, 0
			}
			part, n = append(part, u), n+len(u)
		}
		parts = append(parts, part)
	}
	if len(parts) > 10 {
		return nil, errors.New("the message is too long")
	}
	pdus := make([]PDU, 0, len(parts))
	for i, part := range parts {
		var header []byte
		first := byte(0x01) // SMS-SUBMIT
		if len(parts) > 1 {
			first |= 0x40
			header = []byte{5, 0, 3, ref, byte(len(parts)), byte(i + 1)}
		}
		var flat []uint16
		for _, u := range part {
			flat = append(flat, u...)
		}
		coding, length := byte(0), 0
		var data []byte
		if wide {
			coding = 8
			data = append(data, header...)
			for _, u := range flat {
				data = append(data, byte(u>>8), byte(u))
			}
			length = len(data)
		} else {
			skip := (len(header)*8 + 6) / 7
			length = skip + len(flat)
			data = pack(flat, header, skip)
		}
		body := append([]byte{first, 0}, to...)
		body = append(body, 0, coding, byte(length))
		body = append(body, data...)
		pdus = append(pdus, PDU{Hex: strings.ToUpper("00" + hex.EncodeToString(body)), Length: len(body)})
	}
	return pdus, nil
}

func size(units [][]uint16) (n int) {
	for _, u := range units {
		n += len(u)
	}
	return n
}

// septets are the characters in the GSM alphabet; wide if one isn't in it.
func septets(text string) (units [][]uint16, wide bool) {
	for _, r := range text {
		if b, ok := gsm[r]; ok {
			units = append(units, []uint16{uint16(b)})
		} else if b, ok := extended[r]; ok {
			units = append(units, []uint16{0x1b, uint16(b)})
		} else {
			return nil, true
		}
	}
	return units, false
}

func ucs2(text string) (units [][]uint16) {
	for _, r := range text {
		units = append(units, utf16.Encode([]rune{r}))
	}
	return units
}

// pack writes 7-bit characters after header, from septet skip on.
func pack(septets []uint16, header []byte, skip int) []byte {
	out := make([]byte, ((skip+len(septets))*7+7)/8)
	copy(out, header)
	for i, s := range septets {
		bit := (skip + i) * 7
		out[bit/8] |= byte(s << (bit % 8))
		if bit%8 > 1 {
			out[bit/8+1] |= byte(s >> (8 - bit%8))
		}
	}
	return out
}

func address(number string) ([]byte, error) {
	digits := Digits(number)
	kind := byte(0x81)
	if strings.HasPrefix(digits, "+") {
		kind, digits = 0x91, digits[1:]
	}
	if digits == "" || len(digits) > 20 || strings.Contains(digits, "+") {
		return nil, errors.New("this is not a phone number")
	}
	out := []byte{byte(len(digits)), kind}
	for i := 0; i < len(digits); i += 2 {
		high := byte(0xf)
		if i+1 < len(digits) {
			high = nibble(digits[i+1])
		}
		out = append(out, high<<4|nibble(digits[i]))
	}
	return out, nil
}

func nibble(c byte) byte {
	switch c {
	case '*':
		return 0xa
	case '#':
		return 0xb
	}
	return c - '0'
}

// Digits is number without the spaces and dashes people write; "" if
// anything else is in it.
func Digits(number string) string {
	var b strings.Builder
	for i, r := range strings.TrimSpace(number) {
		switch {
		case r >= '0' && r <= '9', r == '*', r == '#', r == '+' && i == 0:
			b.WriteRune(r)
		case r == ' ', r == '-', r == '(', r == ')', r == '.':
		default:
			return ""
		}
	}
	return b.String()
}
