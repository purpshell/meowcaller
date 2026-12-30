package mlow

// The multiframe envelope carries several complete MLow packets in one RTP payload; it is
// how the real client sends 120 ms. Its indicator is unreachable as a TOC (SID with FEC).
//
// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/61e6064/wacore/src/voip/mlow/multiframe.rs#L16-L128

const maxMultiframes = 18

func isMultiframe(p []byte) bool {
	return len(p) >= 2 && p[0]&0xC0 != 0xC0 && p[0]&0x82 == 0x82
}

// splitMultiframe returns the packets in time order.
func splitMultiframe(p []byte) ([][]byte, bool) {
	count := int(p[1] & 0x3f)
	if count == 0 || count > maxMultiframes {
		return nil, false
	}
	padded, rest := p[1]&0x40 != 0, p[2:]
	padding := 0
	for more := padded; more; {
		if len(rest) == 0 {
			return nil, false
		}
		b := rest[0]
		rest = rest[1:]
		if more = b == 255; more {
			padding += 254
		} else {
			padding += int(b)
		}
	}
	lengths := make([]int, count)
	declared := 0
	for i := range lengths[:count-1] {
		if len(rest) == 0 {
			return nil, false
		}
		n, used := int(rest[0]), 1
		if n >= 252 {
			if len(rest) < 2 {
				return nil, false
			}
			n, used = n+4*int(rest[1]), 2
		}
		rest = rest[used:]
		lengths[i] = n
		declared += n
	}
	lengths[count-1] = len(rest) - padding - declared
	frames := make([][]byte, 0, count)
	for _, n := range lengths {
		if n <= 0 || n > len(rest) {
			return nil, false
		}
		frames = append(frames, rest[:n])
		rest = rest[n:]
	}
	return frames, true
}
