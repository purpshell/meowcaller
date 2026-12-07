package meowcaller

import "testing"

func TestLateAudioFilterDropsLateAndDuplicatePackets(t *testing.T) {
	f := newLateAudioFilter()
	if f.late(1, 10) {
		t.Fatal("first packet of a stream reported late")
	}
	f.accept(1, 10)
	f.accept(1, 12)
	for _, seq := range []uint16{12, 11, 10} {
		if !f.late(1, seq) {
			t.Fatalf("seq %d after 12 not reported late", seq)
		}
	}
	if f.late(1, 13) {
		t.Fatal("next packet reported late")
	}
	if f.late(2, 5) {
		t.Fatal("another stream's packet reported late")
	}
}

func TestLateAudioFilterHandlesSequenceWrap(t *testing.T) {
	f := newLateAudioFilter()
	f.accept(1, 65535)
	if f.late(1, 0) {
		t.Fatal("seq 0 after 65535 reported late")
	}
	f.accept(1, 0)
	if !f.late(1, 65535) {
		t.Fatal("seq 65535 after wrap to 0 not reported late")
	}
}
