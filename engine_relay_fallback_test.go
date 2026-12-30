package meowcaller

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	waBinary "github.com/polymorfa/hypermeow/binary"
)

// dialedRelays starts media for eng's call "CID" over three relays that never open
// (the second is the FNA one an inbound call prefers) and returns the ports dialed, in
// order, once the call has ended.
func dialedRelays(t *testing.T, eng *engine, call *Call) []int {
	t.Helper()
	var mu sync.Mutex
	var dialed []int
	eng.c.mediaPacketConn = func(to *net.UDPAddr) (net.PacketConn, error) {
		mu.Lock()
		dialed = append(dialed, to.Port)
		mu.Unlock()
		return nil, errors.New("relay unreachable")
	}
	eng.sendCallNode = func(context.Context, waBinary.Node) error { return nil }
	ended := make(chan string, 1)
	call.OnEnd(func(reason string) { ended <- reason })
	m := eng.calls["CID"]
	m.callKey = iota32()
	m.selfLID = "111111111111111:0@lid"
	m.peerLID = "222222222222222:0@lid"
	endpoint := func(name string, port uint16, fna bool) relayEndpoint {
		return relayEndpoint{relayName: name, authTokenID: 1, isFNA: fna,
			addresses: []relayAddress{{ipv4: "127.0.0.1", port: port}}}
	}
	m.relay = &relayData{
		relayKeyASCII: []byte("key"),
		relayTokens:   [][]byte{[]byte("token")},
		endpoints:     []relayEndpoint{endpoint("a", 3001, false), endpoint("fna", 3002, true), endpoint("c", 3003, false)},
	}

	eng.maybeStartMedia("CID")

	select {
	case reason := <-ended:
		if reason != "media_lost" {
			t.Fatalf("end reason = %q, want media_lost", reason)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("call did not end when no relay opened")
	}
	mu.Lock()
	defer mu.Unlock()
	return append([]int(nil), dialed...)
}

func TestInboundCallTriesEveryRelayBeforeEnding(t *testing.T) {
	eng, call := testEngineWithIncomingCall()
	got := dialedRelays(t, eng, call)
	want := []int{3002, 3001, 3003}
	if len(got) != len(want) {
		t.Fatalf("dialed %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("dialed %v, want %v", got, want)
		}
	}
}

func TestOutboundCallDialsOnlyItsRelay(t *testing.T) {
	eng, call := testEngineWithOutgoingCall()
	if got := dialedRelays(t, eng, call); len(got) != 1 || got[0] != 3001 {
		t.Fatalf("dialed %v, want [3001]", got)
	}
}

// After a fallback the caller's relay timings are answered with the relay the media joined.
func TestRelayAnswerNamesTheJoinedRelay(t *testing.T) {
	c := &Client{}
	c.eng = newEngine(c)
	eng := c.eng
	rd := ownOffer()
	eng.calls["CID"] = &engineCall{direction: CallDirectionIncoming, from: peerJID(), creator: creatorJID(), relay: rd, joinedRelay: &rd.endpoints[2]}
	var sent []waBinary.Node
	eng.sendCallNode = func(_ context.Context, node waBinary.Node) error {
		sent = append(sent, node)
		return nil
	}
	eng.onRelayLatency(callerRelayLatency("vie1c01"))
	if len(sent) != 1 {
		t.Fatalf("sent %d stanzas, want one relaylatency", len(sent))
	}
	rl := findChild(&sent[0], "relaylatency")
	if rl == nil || len(rl.GetChildren()) != 1 || rl.GetChildren()[0].Attrs["relay_name"] != "fra5c01" {
		t.Fatalf("sent %v, want a relaylatency for fra5c01", sent[0])
	}
}
