package meowcaller

// lateAudioFilter drops audio RTP that arrives after a newer packet of the same
// stream. The relay DataChannel is unordered, so a late packet can follow a newer
// one; decoding it would run the stateful decoder backwards and reset the playout
// buffer, which treats a backward timestamp as a stream restart. Duplicates are
// dropped the same way.
type lateAudioFilter struct {
	highest map[uint32]uint16
}

func newLateAudioFilter() *lateAudioFilter {
	return &lateAudioFilter{highest: map[uint32]uint16{}}
}

// late reports whether seq is not newer than the newest accepted packet of ssrc.
func (f *lateAudioFilter) late(ssrc uint32, seq uint16) bool {
	highest, ok := f.highest[ssrc]
	return ok && int16(seq-highest) <= 0
}

// accept records an authenticated packet as the newest of its stream when it is.
func (f *lateAudioFilter) accept(ssrc uint32, seq uint16) {
	if highest, ok := f.highest[ssrc]; !ok || int16(seq-highest) > 0 {
		f.highest[ssrc] = seq
	}
}
