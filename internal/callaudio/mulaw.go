package callaudio

// G.711 μ-law, which GPT speaks and hears on a call.

func EncodeMuLaw(in []int16) []byte {
	out := make([]byte, len(in))
	for i, s := range in {
		v, sign := int32(s), byte(0)
		if v < 0 {
			v, sign = -v, 0x80
		}
		v = min(v, 32635) + 132
		exp := byte(7)
		for mask := int32(0x4000); exp > 0 && v&mask == 0; mask >>= 1 {
			exp--
		}
		out[i] = ^(sign | exp<<4 | byte(v>>(exp+3))&0x0f)
	}
	return out
}

func DecodeMuLaw(in []byte) []int16 {
	out := make([]int16, len(in))
	for i, b := range in {
		b = ^b
		v := (int32(b&0x0f)<<3+132)<<(b>>4&7) - 132
		if b&0x80 != 0 {
			v = -v
		}
		out[i] = int16(v)
	}
	return out
}
