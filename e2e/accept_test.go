package e2e

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/purpshell/meowcaller"
)

// TestDirectCallCalleeAcceptReachesCaller checks the whole answer handshake
// between two meowcaller clients: the callee's <accept> must reach the caller.
// The callee defers <accept> until the caller's first <mute_v2>, so a caller that
// never announces its mute state leaves the call unanswered on its side.
func TestDirectCallCalleeAcceptReachesCaller(t *testing.T) {
	s := startBarback(t)
	caller := s.pairPeer(t, "caller")
	callee := s.pairPeer(t, "callee")

	callee.mc.OnIncomingCall(func(c *meowcaller.Call) {
		c.Play(&toneSource{})
		if err := c.Answer(); err != nil {
			t.Errorf("answer: %v", err)
		}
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

	waitFor(t, 15*time.Second, "the callee's accept to reach the caller", accepted.Load)
	_ = call.Hangup()
}
