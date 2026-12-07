package meowcaller

import (
	"bytes"
	"strings"
	"testing"

	waBinary "github.com/polymorfa/hypermeow/binary"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
	"github.com/rs/zerolog"
)

func offerWrapper(queued string) *waBinary.Node {
	attrs := waBinary.Attrs{"from": peerJID(), "id": "OFFER1", "t": "1700000000"}
	if queued != "" {
		attrs["e"] = queued
	}
	return &waBinary.Node{Tag: "call", Attrs: attrs, Content: []waBinary.Node{{
		Tag: "offer", Attrs: waBinary.Attrs{"call-id": "CID", "call-creator": creatorJID()},
	}}}
}

func TestOfferQueuedTooLongFollowsWAWebFreshness(t *testing.T) {
	for queued, want := range map[string]bool{"": false, "0": false, "29": false, "30": true, "177": true, "junk": false, "1766847151": false} {
		if got := offerQueuedTooLong(offerWrapper(queued)); got != want {
			t.Errorf("e=%q: stale = %v, want %v", queued, got, want)
		}
	}
}

// TestReplayedOfferIsNotRung feeds the same offer twice, fresh and replayed late.
// The fresh one reaches call-key decryption (which fails here, with no session),
// the step before preaccept and ringing; the replayed one must stop before it.
func TestReplayedOfferIsNotRung(t *testing.T) {
	for _, tc := range []struct {
		queued string
		stale  bool
	}{{"0", false}, {"177", true}} {
		t.Run("e="+tc.queued, func(t *testing.T) {
			var logs bytes.Buffer
			c := &Client{log: zerolog.New(&logs)}
			c.eng = newEngine(c)
			rang := false
			c.OnIncomingCall(func(*Call) { rang = true })
			if c.eng.onCallRaw(offerWrapper(tc.queued)) {
				t.Fatal("the raw hook consumed the offer")
			}
			c.eng.onOffer(&events.CallOffer{
				BasicCallMeta: types.BasicCallMeta{From: peerJID(), CallID: "CID", CallCreator: creatorJID()},
				Data:          &offerWrapper(tc.queued).GetChildren()[0],
			})
			keyed := strings.Contains(logs.String(), "decrypt callKey failed")
			if keyed == tc.stale {
				t.Fatalf("offer with e=%s reached call-key decryption: %v, want %v", tc.queued, keyed, !tc.stale)
			}
			if rang || c.eng.lookup("CID") != nil {
				t.Fatal("offer was registered and rung")
			}
			if c.eng.takeStaleOffer("CID") {
				t.Fatal("the stale marker was not consumed")
			}
		})
	}
}
