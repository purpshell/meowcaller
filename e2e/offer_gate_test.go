package e2e

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/purpshell/meowcaller"
)

// TestOfferGateKeepsARefusedCallSilent: a callee whose gate refuses the offer
// never surfaces the call, and the caller is never accepted.
func TestOfferGateKeepsARefusedCallSilent(t *testing.T) {
	s := startBarback(t)
	caller := s.pairPeer(t, "caller")
	var asked atomic.Int64
	callee := s.pairPeer(t, "callee", meowcaller.WithOfferGate(func(meowcaller.IncomingOffer) bool {
		asked.Add(1)
		return false
	}))
	var surfaced atomic.Bool
	callee.mc.OnIncomingCall(func(c *meowcaller.Call) {
		surfaced.Store(true)
		_ = c.Answer()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	call, err := caller.mc.Call(ctx, callee.phone())
	if err != nil {
		t.Fatalf("place call: %v", err)
	}
	waitFor(t, 10*time.Second, "callee gate to see the offer", func() bool { return asked.Load() > 0 })
	time.Sleep(2 * time.Second)
	if surfaced.Load() {
		t.Fatal("a refused offer reached OnIncomingCall")
	}
	if st := call.State(); st == meowcaller.CallPhaseActive {
		t.Fatalf("caller state %v after a refused offer", st)
	}
	_ = call.Hangup()
}
