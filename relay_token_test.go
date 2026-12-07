package meowcaller

import (
	"testing"

	waBinary "github.com/polymorfa/hypermeow/binary"
)

func te2Node(attrs waBinary.Attrs, ip byte) waBinary.Node {
	return waBinary.Node{Tag: "te2", Attrs: attrs, Content: []byte{57, 144, ip, 57, 0x0d, 0x96}}
}

// TestCrossRegionRelayTakesItsXTokenID is the offer-ack shape of a cross-region
// call: the outbound relay names its token with xtoken_id, not token_id.
func TestCrossRegionRelayTakesItsXTokenID(t *testing.T) {
	relay := &waBinary.Node{Tag: "relay", Content: []waBinary.Node{
		{Tag: "token", Attrs: waBinary.Attrs{"id": "0"}, Content: []byte{0, 0, 0, 0}},
		{Tag: "token", Attrs: waBinary.Attrs{"id": "1"}, Content: []byte{1, 1, 1, 1}},
		{Tag: "token", Attrs: waBinary.Attrs{"id": "2"}, Content: []byte{2, 2, 2, 2}},
		te2Node(waBinary.Attrs{"relay_id": "0", "relay_name": "maa3c02", "token_id": "1", "auth_token_id": "0"}, 209),
		te2Node(waBinary.Attrs{"relay_id": "1", "relay_name": "bom2c03", "token_id": "0", "auth_token_id": "0"}, 125),
		te2Node(waBinary.Attrs{"relay_id": "2", "relay_name": "bom5c01", "xtoken_id": "2", "xrtt_ms": "52", "auth_token_id": "1"}, 43),
	}}
	rd := parseRelayData(relay)
	picked := getMediaRelayEndpoint(rd, false)
	if picked == nil || picked.relayName != "bom5c01" {
		t.Fatalf("picked %+v, want bom5c01", picked)
	}
	if picked.tokenID != 2 {
		t.Fatalf("token id = %d, want 2 from xtoken_id", picked.tokenID)
	}
}

func TestTokenIDTakesPrecedenceOverXTokenID(t *testing.T) {
	n := te2Node(waBinary.Attrs{"token_id": "1", "xtoken_id": "2"}, 1)
	if got := relayTokenID(&n); got != 1 {
		t.Fatalf("token id = %d, want token_id 1", got)
	}
}
