package meowcaller

import (
	"errors"
	"io"
	"math"
	"testing"
)

// TestOpusFileDecodesPastTheCommentHeader plays a one-second 440 Hz Ogg/Opus
// tone. The second Ogg packet is the OpusTags comment header, which is metadata
// and must not reach the decoder.
func TestOpusFileDecodesPastTheCommentHeader(t *testing.T) {
	src, err := OpusFile("testdata/opusfile/tone.ogg")
	if err != nil {
		t.Fatalf("OpusFile: %v", err)
	}
	defer src.Close()
	frames := 0
	peak := 0.0
	for {
		frame, err := src.ReadFrame()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("ReadFrame after %d frames: %v", frames, err)
		}
		if len(frame) != FrameSamples {
			t.Fatalf("frame %d has %d samples, want %d", frames, len(frame), FrameSamples)
		}
		for _, v := range frame {
			peak = math.Max(peak, math.Abs(float64(v)))
		}
		frames++
	}
	if frames < 15 {
		t.Fatalf("decoded %d frames from a one-second file, want about 16", frames)
	}
	if peak < 0.05 {
		t.Fatalf("peak %v: the tone decoded as silence", peak)
	}
}
