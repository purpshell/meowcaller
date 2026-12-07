package e2e

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/purpshell/meowcaller"
	"github.com/purpshell/meowcaller/internal/e2ehook"
)

// TestDirectCallCalleeAcceptReachesCaller checks the whole answer handshake
// between two meowcaller clients: the callee's <accept> must reach the caller
// whether or not the caller announces its mute state. A whatsapp-rust caller
// never sends an initial <mute_v2>, so the callee cannot wait for one.
func TestDirectCallCalleeAcceptReachesCaller(t *testing.T) {
	for _, tc := range []struct {
		name         string
		callerMuteV2 bool
	}{
		{"caller sends mute_v2", true},
		{"caller never sends mute_v2", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := startBarback(t)
			caller := s.pairPeer(t, "caller")
			callee := s.pairPeer(t, "callee")
			if !tc.callerMuteV2 {
				e2ehook.SkipInitialMuteAnnouncement(caller.wa)
			}

			var mutes atomic.Int32
			callee.mc.OnIncomingCall(func(c *meowcaller.Call) {
				c.OnMuteState(func(bool) { mutes.Add(1) })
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
			if tc.callerMuteV2 {
				waitFor(t, 10*time.Second, "the caller's mute_v2 at the callee", func() bool { return mutes.Load() > 0 })
			} else if n := mutes.Load(); n != 0 {
				t.Fatalf("callee saw %d mute_v2 from a caller that should send none", n)
			}
			_ = call.Hangup()
		})
	}
}
