package e2e

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/purpshell/meowcaller"
)

// TestDirectCallLateAnswerStillAccepts answers seconds after the offer, the way a
// person clicking "answer" does. The caller's first <mute_v2> has already arrived
// by then, and the callee must still send its <accept>.
func TestDirectCallLateAnswerStillAccepts(t *testing.T) {
	s := startBarback(t)
	caller := s.pairPeer(t, "caller")
	callee := s.pairPeer(t, "callee")

	var mutes atomic.Int32
	incoming := make(chan *meowcaller.Call, 1)
	callee.mc.OnIncomingCall(func(c *meowcaller.Call) {
		c.OnMuteState(func(bool) { mutes.Add(1) })
		incoming <- c
	})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	call, err := caller.mc.Call(ctx, callee.phone())
	if err != nil {
		t.Fatalf("place call: %v", err)
	}
	var accepted atomic.Bool
	call.OnPeerAccept(func() { accepted.Store(true) })
	call.Play(&toneSource{})

	var in *meowcaller.Call
	select {
	case in = <-incoming:
	case <-ctx.Done():
		t.Fatal("callee never saw the offer")
	}
	waitFor(t, 10*time.Second, "the caller's first mute_v2 at the callee", func() bool { return mutes.Load() > 0 })
	in.Play(&toneSource{})
	if err := in.Answer(); err != nil {
		t.Fatalf("answer: %v", err)
	}
	waitFor(t, 10*time.Second, "the late accept to reach the caller", accepted.Load)
	_ = call.Hangup()
}
