package meowcaller

import (
	"testing"

	waBinary "github.com/polymorfa/hypermeow/binary"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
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

func TestReplayedOfferIsNotRung(t *testing.T) {
	c := &Client{}
	c.eng = newEngine(c)
	rang := false
	c.OnIncomingCall(func(*Call) { rang = true })
	if c.eng.onCallRaw(offerWrapper("177")) {
		t.Fatal("the raw hook consumed the offer")
	}
	c.eng.onOffer(&events.CallOffer{
		BasicCallMeta: types.BasicCallMeta{From: peerJID(), CallID: "CID", CallCreator: creatorJID()},
		Data:          &offerWrapper("177").GetChildren()[0],
	})
	if rang || c.eng.lookup("CID") != nil {
		t.Fatal("an offer replayed 177 s late was registered and rung")
	}
	if c.eng.takeStaleOffer("CID") {
		t.Fatal("the stale marker was not consumed")
	}
}
