package relay

import (
	"testing"

	"github.com/pion/datachannel"
	"github.com/pion/sctp"
)

// TestClassifyFirstByte pins every branch of the first-byte relay packet demux
// against the reference's inline assertions.
func TestClassifyFirstByte(t *testing.T) {
	cases := []struct {
		data []byte
		want RelayPacketKind
	}{
		{[]byte{0x00, 0x01}, RelayPacketStun},
		{[]byte{0x00, 0x03}, RelayPacketStun},
		{[]byte{0x80, 0xc8}, RelayPacketRtcp},
		{[]byte{0x81, 0xc8}, RelayPacketRtcp},
		{[]byte{0x91, 0xce}, RelayPacketRtcp},
		{[]byte{0x90, 0x78}, RelayPacketRtp},
		{[]byte{0x90, 0xe1}, RelayPacketRtp},
		{[]byte{0xff, 0xff}, RelayPacketOther},
		{[]byte{0x00}, RelayPacketOther},
	}
	for _, c := range cases {
		if got := ClassifyRelayPacket(c.data); got != c.want {
			t.Errorf("ClassifyRelayPacket(%x) = %d, want %d", c.data, got, c.want)
		}
	}
}

// TestMediaDataChannelIsUnorderedWithoutRetransmits pins the relay media channel
// to WA Web's options: negotiated id 0, ordered false, maxRetransmits 0.
func TestMediaDataChannelIsUnorderedWithoutRetransmits(t *testing.T) {
	cfg := mediaDataChannelConfig()
	if cfg.ChannelType != datachannel.ChannelTypePartialReliableRexmitUnordered {
		t.Fatalf("channel type = %#x, want partial-reliable rexmit unordered (%#x)",
			cfg.ChannelType, datachannel.ChannelTypePartialReliableRexmitUnordered)
	}
	if cfg.ReliabilityParameter != 0 {
		t.Fatalf("max retransmits = %d, want 0", cfg.ReliabilityParameter)
	}
	if !cfg.Negotiated || cfg.Label != DataChannelLabel {
		t.Fatalf("negotiated=%v label=%q, want pre-negotiated %q", cfg.Negotiated, cfg.Label, DataChannelLabel)
	}
}

type recordedReliability struct {
	calls     int
	unordered bool
	relType   byte
	relVal    uint32
}

func (r *recordedReliability) SetReliabilityParams(unordered bool, relType byte, relVal uint32) {
	r.calls++
	r.unordered, r.relType, r.relVal = unordered, relType, relVal
}

// TestMediaStreamReliabilityIsAppliedDirectly pins the SCTP stream settings the
// relay connection applies itself, since a pre-negotiated datachannel.Dial never
// commits its channel type.
func TestMediaStreamReliabilityIsAppliedDirectly(t *testing.T) {
	var r recordedReliability
	applyMediaReliability(&r)
	if r.calls != 1 || !r.unordered || r.relType != sctp.ReliabilityTypeRexmit || r.relVal != 0 {
		t.Fatalf("stream reliability = %+v, want one unordered rexmit/0 call", r)
	}
}
