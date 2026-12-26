package meowcaller

import (
	"bytes"
	"testing"

	"github.com/purpshell/meowcaller/rtp"
)

// Phones wrap group-call audio in RED; the decoder must get only the current frame.
func TestParticipantReceiveRegistryUnwrapsREDAudio(t *testing.T) {
	self := mediaTestJID("111111111111111", 14)
	peer := mediaTestJID("222222222222222", 0)
	for name, tc := range map[string]struct {
		payloadType   uint8
		payload, want []byte
	}{
		"bare":            {rtp.RtpPayloadTypeOpus, []byte{0x50, 1, 2}, []byte{0x50, 1, 2}},
		"no redundancy":   {rtp.RtpPayloadTypeOpusRED, []byte{0, 0x50, 1, 2}, []byte{0x50, 1, 2}},
		"redundant frame": {rtp.RtpPayloadTypeOpusRED, []byte{0x86, 2, 0, 0x54, 9, 0x50, 1, 2}, []byte{0x50, 1, 2}},
		"malformed":       {rtp.RtpPayloadTypeOpusRED, []byte{0x86, 200, 0}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			decoder := &recordingParticipantDecoder{}
			registry, err := newParticipantReceiveRegistry("CID", iota32(), self.String(), peer.String(),
				func() participantAudioDecoder { return decoder })
			if err != nil {
				t.Fatal(err)
			}
			packet, _ := protectParticipantRTP(t, iota32(), self, peer, 0, tc.payloadType, tc.payload)
			_, ok := registry.DecodeAudio(packet)
			if tc.want == nil {
				if ok || len(decoder.payloads) != 0 {
					t.Fatalf("malformed RED reached the decoder: %x", decoder.payloads)
				}
				return
			}
			if !ok || len(decoder.payloads) != 1 || !bytes.Equal(decoder.payloads[0], tc.want) {
				t.Fatalf("decoder got %x, want %x", decoder.payloads, tc.want)
			}
		})
	}
}
