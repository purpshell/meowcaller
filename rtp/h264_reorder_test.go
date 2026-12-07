package rtp

import (
	"bytes"
	"testing"
	"time"
)

func reorderTestIDR(t *testing.T) [][]byte {
	t.Helper()
	idr := make([]byte, 2400)
	idr[0] = 0x65
	for i := 1; i < len(idr); i++ {
		idr[i] = byte(i)
	}
	packets := PackageH264NALU(idr)
	if len(packets) != 4 {
		t.Fatalf("IDR packet count = %d, want 4", len(packets))
	}
	return packets
}

func TestH264ReorderingAssemblerRestoresReorderedFragments(t *testing.T) {
	packets := reorderTestIDR(t)
	start := time.Unix(1000, 0)
	var r H264ReorderingAssembler
	var frames [][]byte
	recovery := false
	for i, index := range []int{0, 2, 1, 3} {
		got, rec := r.Push(start.Add(time.Duration(i)*time.Millisecond), uint16(100+index), index == 3, packets[index])
		frames = append(frames, got...)
		recovery = recovery || rec
	}
	if recovery {
		t.Fatal("reordered packets inside the hold asked for a keyframe")
	}
	if len(frames) != 1 || !AUHasIDR(frames[0]) {
		t.Fatalf("got %d access units, want the reordered IDR", len(frames))
	}

	delta := []byte{0x41, 0x9a, 0x01}
	got, rec := r.Push(start.Add(10*time.Millisecond), 104, true, delta)
	if rec || len(got) != 1 || !bytes.Equal(got[0], append([]byte{0, 0, 0, 1}, delta...)) {
		t.Fatalf("delta after reorder = %x recovery:%t", got, rec)
	}
}

func TestH264ReorderingAssemblerSkipsAnUnfilledGapAfterTheHold(t *testing.T) {
	packets := reorderTestIDR(t)
	start := time.Unix(1000, 0)
	var r H264ReorderingAssembler
	if got, rec := r.Push(start, 100, false, packets[0]); got != nil || rec {
		t.Fatalf("first fragment = %d frames recovery:%t", len(got), rec)
	}
	if got, rec := r.Push(start.Add(time.Millisecond), 102, false, packets[2]); got != nil || rec {
		t.Fatalf("held fragment = %d frames recovery:%t", len(got), rec)
	}
	if got, rec := r.Push(start.Add(VideoGapHold-time.Millisecond), 103, true, packets[3]); got != nil || rec {
		t.Fatalf("still inside the hold = %d frames recovery:%t", len(got), rec)
	}
	delta := []byte{0x41, 0x9a, 0x01}
	if got, rec := r.Push(start.Add(VideoGapHold+time.Millisecond), 104, true, delta); got != nil || !rec {
		t.Fatalf("after the hold = %d frames recovery:%t, want 0 frames and a keyframe request", len(got), rec)
	}
	if got, rec := r.Push(start.Add(VideoGapHold+2*time.Millisecond), 101, false, packets[1]); got != nil || rec {
		t.Fatalf("packet after its gap was skipped = %d frames recovery:%t", len(got), rec)
	}
	keyframe := []byte{0x65, 0x88, 0x84}
	got, rec := r.Push(start.Add(VideoGapHold+3*time.Millisecond), 105, true, keyframe)
	if rec || len(got) != 1 || !bytes.Equal(got[0], append([]byte{0, 0, 0, 1}, keyframe...)) {
		t.Fatalf("keyframe after loss = %x recovery:%t", got, rec)
	}
}

func TestH264ReorderingAssemblerBoundsTheHold(t *testing.T) {
	start := time.Unix(1000, 0)
	var r H264ReorderingAssembler
	r.Push(start, 0, true, []byte{0x65, 0x01})
	for seq := uint16(2); seq < 2+videoGapHoldMax; seq++ {
		if got, rec := r.Push(start, seq, true, []byte{0x41, byte(seq)}); got != nil || rec {
			t.Fatalf("seq %d released early: %d frames recovery:%t", seq, len(got), rec)
		}
	}
	if _, rec := r.Push(start, 2+videoGapHoldMax, true, []byte{0x41, 0x00}); !rec {
		t.Fatal("a full hold did not give up its gap")
	}
	if len(r.held) != 0 {
		t.Fatalf("held %d packets after giving up", len(r.held))
	}
}

func TestH264ReorderingAssemblerFollowsAStreamRestart(t *testing.T) {
	start := time.Unix(1000, 0)
	var r H264ReorderingAssembler
	r.Push(start, 5000, true, []byte{0x65, 0x01})
	keyframe := []byte{0x65, 0x02}
	got, _ := r.Push(start.Add(time.Millisecond), 10, true, keyframe)
	if len(got) != 1 || !bytes.Equal(got[0], append([]byte{0, 0, 0, 1}, keyframe...)) {
		t.Fatalf("restarted stream = %x, want its keyframe at once", got)
	}
	delta := []byte{0x41, 0x03}
	got, rec := r.Push(start.Add(2*time.Millisecond), 11, true, delta)
	if rec || len(got) != 1 {
		t.Fatalf("delta after restart = %d frames recovery:%t", len(got), rec)
	}
}
