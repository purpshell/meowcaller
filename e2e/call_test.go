package e2e

import (
	"context"
	"testing"
	"time"

	"github.com/purpshell/meowcaller"
)

// TestDirectCallCarriesAudioBothWays places a 1:1 call between two meowcaller
// clients through Barback and checks that each side decodes the other's tone.
func TestDirectCallCarriesAudioBothWays(t *testing.T) {
	s := startBarback(t)
	caller := s.pairPeer(t, "caller")
	callee := s.pairPeer(t, "callee")

	calleeAudio := &audioCounter{}
	incoming := make(chan *meowcaller.Call, 1)
	callee.mc.OnIncomingCall(func(c *meowcaller.Call) {
		c.Receive(calleeAudio)
		c.Play(&toneSource{})
		if err := c.Answer(); err != nil {
			t.Errorf("answer: %v", err)
		}
		incoming <- c
	})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	call, err := caller.mc.Call(ctx, callee.phone())
	if err != nil {
		t.Fatalf("place call: %v", err)
	}
	callerAudio := &audioCounter{}
	call.Receive(callerAudio)
	call.Play(&toneSource{})

	var in *meowcaller.Call
	select {
	case in = <-incoming:
	case <-ctx.Done():
		t.Fatal("callee never saw the offer")
	}
	waitFor(t, 20*time.Second, "callee to decode caller audio", func() bool { return calleeAudio.loud.Load() > 10 })
	waitFor(t, 20*time.Second, "caller to decode callee audio", func() bool { return callerAudio.loud.Load() > 10 })
	if err := call.Hangup(); err != nil {
		t.Fatalf("hangup: %v", err)
	}
	waitFor(t, 10*time.Second, "callee to see the end", func() bool { return in.State() == meowcaller.CallPhaseEnded })
}
