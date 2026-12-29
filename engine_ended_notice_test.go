package meowcaller

import (
	"context"
	"errors"
	"sync"
	"testing"

	waBinary "github.com/polymorfa/hypermeow/binary"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
	"github.com/rs/zerolog"
)

// inboundEngine builds a fake engine holding one ringing 1:1 incoming call and
// capturing every sent node and every OnEnd reason.
func inboundEngine(callID string) (*engine, *Call, *[]waBinary.Node, *[]string) {
	creator := types.NewJID("100", types.HiddenUserServer)
	client := &Client{log: zerolog.Nop()}
	eng := &engine{c: client, calls: make(map[string]*engineCall)}
	client.eng = eng
	call := &Call{eng: eng, id: callID, peer: creator, phase: CallPhaseRinging}
	eng.calls[callID] = &engineCall{
		call: call, creator: creator, from: types.NewJID("100", types.HiddenUserServer),
		direction: CallDirectionIncoming,
	}
	var mu sync.Mutex
	sent := &[]waBinary.Node{}
	ended := &[]string{}
	eng.sendCallNode = func(_ context.Context, n waBinary.Node) error {
		mu.Lock()
		*sent = append(*sent, n)
		mu.Unlock()
		return nil
	}
	call.OnEnd(func(r string) {
		mu.Lock()
		*ended = append(*ended, r)
		mu.Unlock()
	})
	return eng, call, sent, ended
}

func acceptCount(sent []waBinary.Node) int {
	n := 0
	for _, s := range sent {
		for _, k := range s.GetChildren() {
			if k.Tag == "accept" {
				n++
			}
		}
	}
	return n
}

// Answer sends the <accept> at most once: a second Answer is a no-op.
func TestDoubleAnswerSendsOneAccept(t *testing.T) {
	_, call, sent, _ := inboundEngine("D1")
	if err := call.Answer(); err != nil {
		t.Fatal(err)
	}
	if err := call.Answer(); err != nil {
		t.Fatalf("second Answer: %v", err)
	}
	if n := acceptCount(*sent); n != 1 {
		t.Fatalf("accepts = %d, want 1", n)
	}
}

// An accept that failed to send is not marked sent: the call still counts as
// ringing (an ended notification ends it) and a later Answer sends it.
func TestAFailedAcceptCanBeSentAgain(t *testing.T) {
	eng, call, sent, _ := inboundEngine("D2")
	fail := true
	eng.sendCallNode = func(_ context.Context, n waBinary.Node) error {
		if fail {
			fail = false
			return errors.New("socket down")
		}
		*sent = append(*sent, n)
		return nil
	}
	if err := call.Answer(); err == nil {
		t.Fatal("Answer reported success for an accept that was not sent")
	}
	if call.State() != CallPhaseRinging {
		t.Fatalf("phase = %v after a failed accept, want Ringing", call.State())
	}
	if err := call.Answer(); err != nil {
		t.Fatal(err)
	}
	if n := acceptCount(*sent); n != 1 {
		t.Fatalf("accepts = %d, want 1", n)
	}
}

// A call that ends while its accept is on the wire stays Ended: Answer must not
// move it back to Connecting.
func TestAnswerLeavesACallThatEndedDuringTheAcceptEnded(t *testing.T) {
	eng, call, sent, ended := inboundEngine("D3")
	eng.sendCallNode = func(_ context.Context, n waBinary.Node) error {
		*sent = append(*sent, n)
		eng.finishCall("D3", "accepted_elsewhere")
		return nil
	}
	_ = call.Answer()
	if call.State() != CallPhaseEnded {
		t.Fatalf("phase = %v, want Ended", call.State())
	}
	if len(*ended) != 1 {
		t.Fatalf("ended = %v", *ended)
	}
}

// An ended notification that arrives while the accept is on the wire still ends
// the call (the accept has not gone out yet).
func TestEndedNoticeDuringTheAcceptSendStillEndsTheCall(t *testing.T) {
	eng, call, sent, ended := inboundEngine("D4")
	eng.sendCallNode = func(_ context.Context, n waBinary.Node) error {
		*sent = append(*sent, n)
		eng.onOffer(endedOffer("D4", "accepted_elsewhere"))
		return nil
	}
	_ = call.Answer()
	if len(*ended) != 1 || (*ended)[0] != "accepted_elsewhere" {
		t.Fatalf("ended = %v, want [accepted_elsewhere]", *ended)
	}
	if call.State() != CallPhaseEnded {
		t.Fatalf("phase = %v, want Ended", call.State())
	}
}

// A second Answer while the first accept is still being sent reports an error,
// not success: that accept may yet fail.
func TestAnswerWhileTheAcceptIsInFlightIsAnError(t *testing.T) {
	eng, call, sent, _ := inboundEngine("D5")
	var second error
	eng.sendCallNode = func(_ context.Context, n waBinary.Node) error {
		*sent = append(*sent, n)
		second = call.Answer()
		return nil
	}
	if err := call.Answer(); err != nil {
		t.Fatal(err)
	}
	if second == nil {
		t.Fatal("Answer during an in-flight accept reported success")
	}
	if n := acceptCount(*sent); n != 1 {
		t.Fatalf("accepts = %d, want 1", n)
	}
}

// Ended is final: nothing moves a call out of it, so a late Answer step cannot
// revive a call that ended under it.
func TestAnEndedCallNeverChangesPhaseAgain(t *testing.T) {
	_, call, _, _ := inboundEngine("D6")
	var states []CallPhase
	call.OnStateChange(func(p CallPhase) { states = append(states, p) })
	call.setPhase(CallPhaseEnded)
	call.setPhase(CallPhaseConnecting)
	if call.State() != CallPhaseEnded {
		t.Fatalf("phase = %v, want Ended", call.State())
	}
	if len(states) != 1 || states[0] != CallPhaseEnded {
		t.Fatalf("state changes = %v, want [Ended]", states)
	}
}

func endedOffer(callID, reason string) *events.CallOffer {
	ev := &events.CallOffer{Data: &waBinary.Node{
		Tag: "offer", Attrs: waBinary.Attrs{"call-id": callID, "terminate_reason": reason, "is_call_ended": "1"},
	}}
	ev.CallID = callID
	return ev
}

func TestEndedNotificationFinishesRingingCall(t *testing.T) {
	eng, _, sent, ended := inboundEngine("C4")
	eng.onOffer(endedOffer("UNKNOWN", "accepted_elsewhere"))
	if len(*ended) != 0 {
		t.Fatalf("unknown id ended a call: %v", *ended)
	}
	eng.onOffer(endedOffer("C4", "accepted_elsewhere"))
	if len(*ended) != 1 || (*ended)[0] != "accepted_elsewhere" {
		t.Fatalf("ended = %v", *ended)
	}
	eng.onOffer(endedOffer("C4", "accepted_elsewhere"))
	if len(*ended) != 1 {
		t.Fatalf("OnEnd fired again: %v", *ended)
	}
	if len(*sent) != 0 {
		t.Fatal("ended notification must send nothing")
	}
}

// The caller's relaylatency can start media (phase Connecting) before Answer;
// the call is still unanswered, so an ended notification must still end it.
func TestEndedNotificationFinishesACallWhoseMediaStartedBeforeAnswer(t *testing.T) {
	eng, call, _, ended := inboundEngine("C5")
	call.setPhase(CallPhaseConnecting)
	eng.onOffer(endedOffer("C5", "accepted_elsewhere"))
	if len(*ended) != 1 || (*ended)[0] != "accepted_elsewhere" {
		t.Fatalf("ended = %v, want [accepted_elsewhere]", *ended)
	}
}

// An ended notification replayed from the offline queue (e >= 30 s) is marked
// stale, yet it must still end the ringing call it is about.
func TestEndedNotificationFinishesARingingCallEvenWhenQueuedOffline(t *testing.T) {
	eng, _, _, ended := inboundEngine("C6")
	eng.markStaleOffer("C6")
	eng.onOffer(endedOffer("C6", "accepted_elsewhere"))
	if len(*ended) != 1 || (*ended)[0] != "accepted_elsewhere" {
		t.Fatalf("ended = %v, want [accepted_elsewhere]", *ended)
	}
	if eng.takeStaleOffer("C6") {
		t.Fatal("stale mark left behind")
	}
}

// An offer gate judges new offers; it must not stop an ended notification.
func TestEndedNotificationFinishesARingingCallWhenTheGateRefuses(t *testing.T) {
	eng, _, _, ended := inboundEngine("C7")
	eng.c.offerGate = func(IncomingOffer) bool { return false }
	eng.onOffer(endedOffer("C7", "accepted_elsewhere"))
	if len(*ended) != 1 || (*ended)[0] != "accepted_elsewhere" {
		t.Fatalf("ended = %v, want [accepted_elsewhere]", *ended)
	}
}

// A group call (answered or not) is left to the group flow.
func TestEndedNotificationLeavesGroupCallsAlone(t *testing.T) {
	eng, _, _, ended := inboundEngine("G3")
	eng.calls["G3"].group = true
	eng.onOffer(endedOffer("G3", "terminate"))
	if len(*ended) != 0 {
		t.Fatalf("group call ended: %v", *ended)
	}
}

func TestEndedFlagOnlyFinishesWithEnded(t *testing.T) {
	eng, _, _, ended := inboundEngine("E1")
	ev := &events.CallOffer{Data: &waBinary.Node{
		Tag: "offer", Attrs: waBinary.Attrs{"call-id": "E1", "is_call_ended": "1"},
	}}
	ev.CallID = "E1"
	eng.onOffer(ev)
	if len(*ended) != 1 || (*ended)[0] != "ended" {
		t.Fatalf("ended = %v", *ended)
	}
}

// Only an inbound 1:1 call whose <accept> has not gone out is ended.
func TestEndedNotificationGuard(t *testing.T) {
	t.Run("outbound call untouched", func(t *testing.T) {
		eng, _, _, ended := inboundEngine("G1")
		eng.calls["G1"].direction = CallDirectionOutgoing
		eng.onOffer(endedOffer("G1", "accepted_elsewhere"))
		if len(*ended) != 0 {
			t.Fatalf("outbound ended: %v", *ended)
		}
	})
	t.Run("answered inbound untouched", func(t *testing.T) {
		eng, call, _, ended := inboundEngine("G2")
		if err := call.Answer(); err != nil {
			t.Fatal(err)
		}
		eng.onOffer(endedOffer("G2", "terminate"))
		if len(*ended) != 0 {
			t.Fatalf("accepted call ended: %v", *ended)
		}
	})
}
