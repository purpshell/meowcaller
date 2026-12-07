package meowcaller

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	waBinary "github.com/polymorfa/hypermeow/binary"
	"github.com/polymorfa/hypermeow/types"
)

func TestWaitingRoomHeartbeatIntervalMatchesWAWeb(t *testing.T) {
	if waitingRoomHeartbeatInterval != 10*time.Second {
		t.Fatalf("interval = %v, want WA Web's 10s", waitingRoomHeartbeatInterval)
	}
}

func TestWaitingRoomHeartbeatEndsJoinAfterRepeatedFailures(t *testing.T) {
	c := &Client{}
	c.eng = newEngine(c)
	eng := c.eng
	eng.waitingRoomHeartbeatInterval = 5 * time.Millisecond
	call := &Call{eng: eng, id: "CID", peer: peerJID(), phase: CallPhaseConnecting}
	eng.calls["CID"] = &engineCall{call: call, group: true, creator: creatorJID(), from: types.NewJID("CID", "call")}
	var sends atomic.Int32
	failing := atomic.Bool{}
	failing.Store(true)
	eng.sendCallNode = func(context.Context, waBinary.Node) error {
		sends.Add(1)
		if failing.Load() {
			return errors.New("socket closed")
		}
		return nil
	}
	var mu sync.Mutex
	var reason string
	call.OnEnd(func(r string) { mu.Lock(); reason = r; mu.Unlock() })

	eng.startWaitingRoomHeartbeat("CID")
	deadline := time.Now().Add(2 * time.Second)
	for call.State() != CallPhaseEnded {
		if time.Now().After(deadline) {
			t.Fatalf("call still %d after %d failed heartbeats", call.State(), sends.Load())
		}
		time.Sleep(time.Millisecond)
	}
	if got := sends.Load(); got != waitingRoomHeartbeatMaxFailures {
		t.Fatalf("sent %d heartbeats before ending, want %d", got, waitingRoomHeartbeatMaxFailures)
	}
	mu.Lock()
	defer mu.Unlock()
	if reason != "waiting_room_heartbeat_failed" {
		t.Fatalf("end reason = %q", reason)
	}
}

func TestWaitingRoomHeartbeatSuccessResetsFailures(t *testing.T) {
	c := &Client{}
	c.eng = newEngine(c)
	eng := c.eng
	eng.waitingRoomHeartbeatInterval = 2 * time.Millisecond
	call := &Call{eng: eng, id: "CID", peer: peerJID(), phase: CallPhaseConnecting}
	eng.calls["CID"] = &engineCall{call: call, group: true, creator: creatorJID(), from: types.NewJID("CID", "call")}
	var sends atomic.Int32
	eng.sendCallNode = func(context.Context, waBinary.Node) error {
		if n := sends.Add(1); n%3 != 0 {
			return errors.New("transient")
		}
		return nil
	}
	eng.startWaitingRoomHeartbeat("CID")
	deadline := time.Now().Add(2 * time.Second)
	for sends.Load() < 12 && call.State() != CallPhaseEnded {
		if time.Now().After(deadline) {
			t.Fatalf("only %d heartbeats sent", sends.Load())
		}
		time.Sleep(time.Millisecond)
	}
	if call.State() == CallPhaseEnded {
		t.Fatal("a heartbeat that recovers every third try ended the join")
	}
	eng.finishCall("CID", "test")
}
