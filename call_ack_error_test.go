package meowcaller

import (
	"testing"

	waBinary "github.com/polymorfa/hypermeow/binary"
)

func callErrorAck(ackType, code string) *waBinary.Node {
	attrs := waBinary.Attrs{"class": "call", "error": code}
	if ackType != "" {
		attrs["type"] = ackType
	}
	return &waBinary.Node{Tag: "ack", Attrs: attrs, Content: []waBinary.Node{{
		Tag: "error", Attrs: waBinary.Attrs{"call-id": "CID"},
	}}}
}

// An error ack on the accept of an answered inbound call does not end it. The
// caller may already be connected (PR #50: a hosted companion rejected first and
// the server acked our accept with error 500).
func TestErrorAckOnAcceptKeepsAnsweredCall(t *testing.T) {
	eng, call := testEngineWithIncomingCall()
	recordCallNodes(eng)
	if err := call.Answer(); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	eng.onCallAck(callErrorAck("accept", "500"))
	if call.State() == CallPhaseEnded {
		t.Fatal("an error ack on our accept ended the answered call")
	}
}

// An error ack on our offer still ends the call: the server refused to place it.
func TestErrorAckOnOfferEndsCall(t *testing.T) {
	for _, ackType := range []string{"offer", ""} {
		eng, call := testEngineWithOutgoingCall()
		eng.onCallAck(callErrorAck(ackType, "403"))
		if call.State() != CallPhaseEnded {
			t.Fatalf("type=%q: an error ack on the offer did not end the call", ackType)
		}
	}
}
