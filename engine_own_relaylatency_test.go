package meowcaller

import (
	"context"
	"errors"
	"testing"

	waBinary "github.com/polymorfa/hypermeow/binary"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
	"github.com/purpshell/meowcaller/signaling"
)

// ownOffer is shaped like a live 1:1 offer: a plain relay without an auth token,
// the cross-region relay with the auth token, a plain relay with one.
func ownOffer() *relayData {
	return &relayData{endpoints: []relayEndpoint{
		{relayID: 0, relayName: "sof2c01", tokenID: 2, c2rRTTMs: 17, addresses: []relayAddress{{ipv4: "192.0.2.1", port: 3478}}},
		{relayID: 1, relayName: "prg1c01", tokenID: 1, authTokenID: 1, c2rRTTMs: 14, crossRegion: true, addresses: []relayAddress{{ipv4: "198.51.100.1", port: 3478}}},
		{relayID: 2, relayName: "fra5c01", tokenID: 0, c2rRTTMs: 11, addresses: []relayAddress{{ipv4: "203.0.113.1", port: 3478}}},
	}}
}

func TestParseRelayDataKeepsRoundTripAndCrossRegion(t *testing.T) {
	relay := &waBinary.Node{Tag: "relay", Content: []waBinary.Node{
		{Tag: "te2", Attrs: waBinary.Attrs{"relay_name": "sof2c01", "token_id": "2", "c2r_rtt": "17"}, Content: []byte{192, 0, 2, 1, 0x0d, 0x96}},
		{Tag: "te2", Attrs: waBinary.Attrs{"relay_name": "prg1c01", "xtoken_id": "1", "auth_token_id": "1", "c2r_rtt": "14"}, Content: []byte{198, 51, 100, 1, 0x0d, 0x96}},
		{Tag: "te2", Attrs: waBinary.Attrs{"relay_name": "fra5c01", "token_id": "0"}, Content: []byte{203, 0, 113, 1, 0x0d, 0x96}},
	}}
	rd := parseRelayData(relay)
	if len(rd.endpoints) != 3 {
		t.Fatalf("parsed %d endpoints, want 3", len(rd.endpoints))
	}
	for i, want := range []struct {
		rtt   uint32
		cross bool
	}{{17, false}, {14, true}, {0, false}} {
		ep := rd.endpoints[i]
		if ep.c2rRTTMs != want.rtt || ep.crossRegion != want.cross {
			t.Fatalf("%s: c2r %d cross %v, want %d %v", ep.relayName, ep.c2rRTTMs, ep.crossRegion, want.rtt, want.cross)
		}
	}
}

func TestOwnRelayLatencyReportsTheRelayMediaJoins(t *testing.T) {
	entry, ok := ownRelayLatency(ownOffer())
	if !ok {
		t.Fatal("no entry for an offer with relays")
	}
	if entry.relayName != "prg1c01" || entry.latencyMs != 14 || !entry.crossRegion {
		t.Fatalf("got %+v, want prg1c01 at 14 ms, cross-region", entry)
	}
	if string(entry.address) != string([]byte{198, 51, 100, 1, 0x0d, 0x96}) {
		t.Fatalf("address %v, want prg1c01's te2 bytes", entry.address)
	}
	if ep := getMediaRelayEndpoint(ownOffer(), true); ep.relayName != entry.relayName {
		t.Fatalf("reported %s but media joins %s", entry.relayName, ep.relayName)
	}
}

func TestOwnRelayLatencyDefaultsTo40ms(t *testing.T) {
	rd := ownOffer()
	rd.endpoints[1].c2rRTTMs = 0
	entry, ok := ownRelayLatency(rd)
	if !ok || entry.latencyMs != 40 {
		t.Fatalf("got %+v (ok %v), want 40 ms", entry, ok)
	}
}

func TestOwnRelayLatencyWithoutARelayReportsNothing(t *testing.T) {
	if _, ok := ownRelayLatency(nil); ok {
		t.Fatal("reported a relay for no relay data")
	}
	if _, ok := ownRelayLatency(&relayData{}); ok {
		t.Fatal("reported a relay for an offer without relays")
	}
	if _, ok := ownRelayLatency(&relayData{endpoints: []relayEndpoint{{relayName: "x", authTokenID: 1}}}); ok {
		t.Fatal("reported a relay without an address")
	}
}

func callerRelayLatency(relay string) *events.CallRelayLatency {
	return &events.CallRelayLatency{
		BasicCallMeta: types.BasicCallMeta{From: peerJID(), CallCreator: creatorJID(), CallID: "CID"},
		Data: &waBinary.Node{Tag: "relaylatency", Content: []waBinary.Node{
			{Tag: "te", Attrs: waBinary.Attrs{"relay_name": relay, "xlatency": "33554463"}, Content: []byte{198, 51, 100, 7, 0x0d, 0x96}},
		}},
	}
}

func TestInboundCallAnswersRelayTimingsWithItsOwnRelayOnce(t *testing.T) {
	c := &Client{}
	c.eng = newEngine(c)
	eng := c.eng
	eng.calls["CID"] = &engineCall{direction: CallDirectionIncoming, from: peerJID(), creator: creatorJID(), relay: ownOffer()}
	var sent []waBinary.Node
	eng.sendCallNode = func(_ context.Context, node waBinary.Node) error {
		sent = append(sent, node)
		return nil
	}

	for _, relay := range []string{"vie1c01", "sof2c01", "fra5c01"} {
		eng.onRelayLatency(callerRelayLatency(relay))
	}

	if len(sent) != 1 {
		t.Fatalf("sent %d stanzas, want one relaylatency", len(sent))
	}
	rl := findChild(&sent[0], "relaylatency")
	if rl == nil || len(rl.GetChildren()) != 1 {
		t.Fatalf("sent %v, want a relaylatency with one te", sent[0])
	}
	te := rl.GetChildren()[0]
	if te.Attrs["relay_name"] != "prg1c01" || te.Attrs["xlatency"] != signaling.EncodeLatency(14) {
		t.Fatalf("te attrs %v, want prg1c01 with xlatency %s", te.Attrs, signaling.EncodeLatency(14))
	}
	if _, has := te.Attrs["latency"]; has {
		t.Fatalf("te attrs %v carry a normal latency for a cross-region relay", te.Attrs)
	}
	if sent[0].Attrs["to"] != peerJID() || sent[0].Attrs["id"] == "" {
		t.Fatalf("wrapper attrs %v, want to=peer and an id", sent[0].Attrs)
	}
}

// A failed send leaves the answer unsent: the caller's next relaylatency round
// gets it.
func TestOwnRelayAnswerIsSentAgainAfterASendFailure(t *testing.T) {
	c := &Client{}
	c.eng = newEngine(c)
	eng := c.eng
	eng.calls["CID"] = &engineCall{direction: CallDirectionIncoming, from: peerJID(), creator: creatorJID(), relay: ownOffer()}
	var sent []waBinary.Node
	fail := true
	eng.sendCallNode = func(_ context.Context, node waBinary.Node) error {
		if fail {
			fail = false
			return errors.New("socket down")
		}
		sent = append(sent, node)
		return nil
	}
	eng.onRelayLatency(callerRelayLatency("vie1c01"))
	eng.onRelayLatency(callerRelayLatency("sof2c01"))
	if len(sent) != 1 {
		t.Fatalf("sent %d stanzas after the failure, want the own-relay answer once", len(sent))
	}
	if te := findChild(&sent[0], "relaylatency").GetChildren()[0]; te.Attrs["relay_name"] != "prg1c01" {
		t.Fatalf("te attrs %v, want our relay prg1c01", te.Attrs)
	}
}

// A group call echoes the caller's timings; a cross-region entry (xlatency)
// goes back as xlatency with its value, not as a 0 ms latency.
func TestEchoKeepsACrossRegionLatency(t *testing.T) {
	c := &Client{}
	c.eng = newEngine(c)
	eng := c.eng
	eng.calls["CID"] = &engineCall{direction: CallDirectionIncoming, group: true, from: peerJID(), creator: creatorJID(), relay: ownOffer()}
	var sent []waBinary.Node
	eng.sendCallNode = func(_ context.Context, node waBinary.Node) error {
		sent = append(sent, node)
		return nil
	}
	eng.onRelayLatency(callerRelayLatency("vie1c01"))
	if len(sent) != 1 {
		t.Fatalf("sent %d stanzas, want one echo", len(sent))
	}
	te := findChild(&sent[0], "relaylatency").GetChildren()[0]
	if te.Attrs["xlatency"] != "33554463" {
		t.Fatalf("te attrs %v, want xlatency 33554463", te.Attrs)
	}
	if _, has := te.Attrs["latency"]; has {
		t.Fatalf("te attrs %v carry a latency for a cross-region entry", te.Attrs)
	}
}

func TestOutgoingCallSendsNoOwnRelayAnswer(t *testing.T) {
	c := &Client{}
	c.eng = newEngine(c)
	eng := c.eng
	eng.calls["CID"] = &engineCall{direction: CallDirectionOutgoing, from: peerJID(), creator: creatorJID(), relay: ownOffer()}
	var sent int
	eng.sendCallNode = func(context.Context, waBinary.Node) error { sent++; return nil }
	eng.onRelayLatency(callerRelayLatency("vie1c01"))
	if sent != 0 {
		t.Fatalf("an outgoing call sent %d relaylatency answers, want none", sent)
	}
}

func TestOwnRelayAnswerLeavesGroupCallsToTheEcho(t *testing.T) {
	c := &Client{}
	c.eng = newEngine(c)
	eng := c.eng
	eng.calls["CID"] = &engineCall{direction: CallDirectionIncoming, group: true, from: peerJID(), creator: creatorJID(), relay: ownOffer()}
	var sent int
	eng.sendCallNode = func(context.Context, waBinary.Node) error { sent++; return nil }
	if eng.answerWithOwnRelay(callerRelayLatency("vie1c01")) {
		t.Fatal("a group call was answered with our own relay; its media joins the group relay")
	}
	if sent != 0 {
		t.Fatalf("sent %d stanzas for a group call, want none from the own-relay path", sent)
	}
}
