package meowcaller

import (
	"errors"
	"testing"

	"github.com/polymorfa/hypermeow"
	waBinary "github.com/polymorfa/hypermeow/binary"
	"github.com/polymorfa/hypermeow/store"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
	waLog "github.com/polymorfa/hypermeow/util/log"
)

func gatedOfferEngine(gate func(IncomingOffer) bool) (*engine, *int, *[]waBinary.Node) {
	c := &Client{offerGate: gate}
	c.eng = newEngine(c)
	fired := 0
	c.OnIncomingCall(func(*Call) { fired++ })
	sent := recordCallNodes(c.eng)
	return c.eng, &fired, sent
}

// A refused offer leaves no trace: no call state, no listener, nothing sent.
func TestOfferGateRefusalDoesNotEngage(t *testing.T) {
	var seen IncomingOffer
	eng, fired, sent := gatedOfferEngine(func(o IncomingOffer) bool { seen = o; return false })

	eng.onOffer(&events.CallOffer{
		BasicCallMeta: types.BasicCallMeta{CallID: "CID", From: peerJID(), CallCreator: creatorJID()},
		Data: &waBinary.Node{Tag: "offer", Attrs: waBinary.Attrs{"call-id": "CID"}, Content: []waBinary.Node{
			{Tag: "video", Attrs: waBinary.Attrs{"enc": "vp8"}},
		}},
	})

	if seen.CallID != "CID" || seen.From != peerJID() || seen.Creator != creatorJID() || seen.Group || !seen.Video {
		t.Fatalf("gate saw %+v", seen)
	}
	if eng.lookup("CID") != nil {
		t.Fatal("a refused offer created call state")
	}
	if *fired != 0 {
		t.Fatal("OnIncomingCall fired for a refused offer")
	}
	if len(*sent) != 0 {
		t.Fatalf("a refused offer sent %d stanzas", len(*sent))
	}
}

// HookError is the check a consumer runs after a whatsmeow update: the hook
// installs on a real client, and a failed install is visible.
func TestHookErrorReflectsTheInstall(t *testing.T) {
	wa := whatsmeow.NewClient(&store.Device{}, waLog.Noop)
	if err := NewClient(wa).HookError(); err != nil {
		t.Fatalf("hook did not install on a whatsmeow client: %v", err)
	}

	broken := &Client{}
	broken.eng = newEngine(broken)
	broken.eng.rawCallHookErr = errors.New("layout changed")
	if broken.HookError() == nil {
		t.Fatal("a failed install was reported as working")
	}
}
