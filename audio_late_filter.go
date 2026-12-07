package meowcaller

// lateAudioFilter drops audio RTP that arrives after a newer packet of the same
// stream. The relay DataChannel is unordered, so a late packet can follow a newer
// one; decoding it would run the stateful decoder backwards and reset the playout
// buffer, which treats a backward timestamp as a stream restart. Duplicates are
// dropped the same way. A packet more than lateAudioWindow behind the newest is
// not late but a restarted stream, and is taken as its new start.
type lateAudioFilter struct {
	highest map[uint32]uint16
}

// lateAudioWindow is how far behind the newest packet, in sequence numbers, a
// packet is still read as late: about 15 s of 60 ms frames, far beyond any
// reordering on the relay path.
const lateAudioWindow = 256

func newLateAudioFilter() *lateAudioFilter {
	return &lateAudioFilter{highest: map[uint32]uint16{}}
}

// late reports whether seq is a late or duplicate packet of ssrc.
func (f *lateAudioFilter) late(ssrc uint32, seq uint16) bool {
	highest, ok := f.highest[ssrc]
	return ok && seqBehind(seq, highest)
}

// accept records an authenticated packet as the newest of its stream when it is.
func (f *lateAudioFilter) accept(ssrc uint32, seq uint16) {
	if highest, ok := f.highest[ssrc]; !ok || !seqBehind(seq, highest) {
		f.highest[ssrc] = seq
	}
}

// seqBehind reports whether seq is at or within lateAudioWindow behind highest.
func seqBehind(seq, highest uint16) bool {
	d := int16(seq - highest)
	return d <= 0 && d > -lateAudioWindow
}
