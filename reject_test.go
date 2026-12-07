package meowcaller

import (
	"context"
	"testing"

	waBinary "github.com/polymorfa/hypermeow/binary"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
)

func peerDevice(device uint16) types.JID {
	jid := peerJID()
	jid.Device = device
	return jid
}

func rejectEvent(from types.JID, reason string) *events.CallReject {
	attrs := waBinary.Attrs{"call-id": "CID", "call-creator": creatorJID()}
	if reason != "" {
		attrs["reason"] = reason
	}
	return &events.CallReject{
		BasicCallMeta: types.BasicCallMeta{From: from, CallID: "CID", CallCreator: creatorJID()},
		Data:          &waBinary.Node{Tag: "reject", Attrs: attrs},
	}
}

func recordCallNodes(eng *engine) *[]waBinary.Node {
	var sent []waBinary.Node
	eng.sendCallNode = func(_ context.Context, node waBinary.Node) error {
		sent = append(sent, node)
		return nil
	}
	return &sent
}

func TestDeviceBusyOrEncRejectKeepsOutgoingCallRinging(t *testing.T) {
	for _, reason := range []string{"busy", "enc"} {
		t.Run(reason, func(t *testing.T) {
			eng, call := testEngineWithOutgoingCall()
			eng.calls["CID"].rungDevices = []types.JID{peerDevice(0), peerDevice(3)}
			sent := recordCallNodes(eng)
			eng.onReject(rejectEvent(peerDevice(3), reason))
			if call.State() == CallPhaseEnded {
				t.Fatalf("a %s reject from one device ended the call", reason)
			}
			if len(*sent) != 0 {
				t.Fatalf("a %s reject dismissed siblings: %d stanzas", reason, len(*sent))
			}
			if len(eng.calls["CID"].rungDevices) != 2 {
				t.Fatal("a per-device reject consumed the rung device set")
			}
		})
	}
}

func TestDeclineEndsOutgoingCallAndDismissesSiblings(t *testing.T) {
	eng, call := testEngineWithOutgoingCall()
	eng.calls["CID"].rungDevices = []types.JID{peerDevice(0), peerDevice(3), peerDevice(7)}
	sent := recordCallNodes(eng)
	eng.onReject(rejectEvent(peerDevice(3), ""))
	if call.State() != CallPhaseEnded {
		t.Fatal("a decline did not end the call")
	}
	assertDismissed(t, *sent, "rejected_elsewhere", peerDevice(0), peerDevice(7))
}

func TestPeerAcceptDismissesOtherCalleeDevicesOnce(t *testing.T) {
	eng, call := testEngineWithOutgoingCall()
	eng.calls["CID"].rungDevices = []types.JID{peerDevice(0), peerDevice(3), peerDevice(7)}
	sent := recordCallNodes(eng)
	accept := &events.CallAccept{
		BasicCallMeta: types.BasicCallMeta{From: peerDevice(7), CallID: "CID", CallCreator: creatorJID()},
		Data:          &waBinary.Node{Tag: "accept"},
	}
	eng.onAccept(accept)
	eng.onAccept(accept)
	if call.State() == CallPhaseEnded {
		t.Fatal("accept ended the call")
	}
	assertDismissed(t, *sent, "accepted_elsewhere", peerDevice(0), peerDevice(3))
}

func TestRejectOnIncomingCallWaitsForTerminate(t *testing.T) {
	eng, call := testEngineWithOutgoingCall()
	eng.calls["CID"].direction = CallDirectionIncoming
	call.phase = CallPhaseRinging
	sibling := types.JID{User: "111111111111111", Server: types.HiddenUserServer, Device: 99}
	eng.onReject(rejectEvent(sibling, "uncallable"))
	if call.State() == CallPhaseEnded {
		t.Fatal("a sibling device's reject ended an inbound call")
	}
	eng.onTerminate("CID", "rejected_elsewhere")
	if call.State() != CallPhaseEnded {
		t.Fatal("terminate did not end the inbound call")
	}
}

func TestRejectIncludesCountZero(t *testing.T) {
	eng, call := testEngineWithOutgoingCall()
	eng.calls["CID"].direction = CallDirectionIncoming
	sent := recordCallNodes(eng)
	if err := call.Reject(); err != nil {
		t.Fatalf("Reject: %v", err)
	}
	if len(*sent) != 1 {
		t.Fatalf("sent %d stanzas, want 1", len(*sent))
	}
	reject := (*sent)[0].GetChildren()[0]
	if reject.Tag != "reject" || reject.AttrGetter().String("count") != "0" {
		t.Fatalf("reject = %v, want count=\"0\"", reject)
	}
}

func assertDismissed(t *testing.T, sent []waBinary.Node, reason string, want ...types.JID) {
	t.Helper()
	if len(sent) != len(want) {
		t.Fatalf("sent %d terminates, want %d", len(sent), len(want))
	}
	for i, node := range sent {
		to := node.AttrGetter().JID("to")
		term := node.GetChildren()[0]
		if to != want[i] || term.Tag != "terminate" || term.AttrGetter().String("reason") != reason ||
			node.AttrGetter().OptionalString("id") == "" {
			t.Fatalf("stanza %d = to %v %v, want terminate reason=%s to %v with an id", i, to, term, reason, want[i])
		}
	}
}

// TestAcceptFromUnknownIdentityDismissesNoDevice is an accept whose sender is
// not in the rung devices' user space (for example a phone-number JID for a LID
// offer). The engine cannot tell which device answered, so it must not send
// accepted_elsewhere to any of them: one of them may be the answering device.
func TestAcceptFromUnknownIdentityDismissesNoDevice(t *testing.T) {
	eng, _ := testEngineWithOutgoingCall()
	eng.calls["CID"].rungDevices = []types.JID{peerDevice(0), peerDevice(3)}
	sent := recordCallNodes(eng)
	pn := types.JID{User: "15550001111", Server: types.DefaultUserServer, Device: 3}
	eng.onAccept(&events.CallAccept{
		BasicCallMeta: types.BasicCallMeta{From: pn, CallID: "CID", CallCreator: creatorJID()},
		Data:          &waBinary.Node{Tag: "accept"},
	})
	if len(*sent) != 0 {
		t.Fatalf("an accept from %v dismissed %d rung devices", pn, len(*sent))
	}
}
