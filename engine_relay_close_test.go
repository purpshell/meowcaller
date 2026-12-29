package meowcaller

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type countingCloser struct{ closes atomic.Int32 }

func (c *countingCloser) Close() error {
	c.closes.Add(1)
	return nil
}

func TestRelayClosesWhenTheCallEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var ch countingCloser
	release := closeRelayWhenDone(ctx, &ch)
	defer release()
	cancel()
	deadline := time.Now().Add(time.Second)
	for ch.closes.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := ch.closes.Load(); got != 1 {
		t.Fatalf("relay closed %d times after the call ended, want 1", got)
	}
}

func TestRelayClosesOnceWhenReleasedAfterTheCallEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var ch countingCloser
	release := closeRelayWhenDone(ctx, &ch)
	cancel()
	time.Sleep(20 * time.Millisecond)
	release()
	if got := ch.closes.Load(); got != 1 {
		t.Fatalf("relay closed %d times, want once", got)
	}
}

func TestRelayClosesOnceOnReleaseWhileTheCallLives(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var ch countingCloser
	release := closeRelayWhenDone(ctx, &ch)
	release()
	if got := ch.closes.Load(); got != 1 {
		t.Fatalf("relay closed %d times on release, want once", got)
	}
}

// countingRelayChannel is a relayChannel that only counts Close calls.
type countingRelayChannel struct{ countingCloser }

func (*countingRelayChannel) Send(packet []byte) (int, error) { return len(packet), nil }
func (*countingRelayChannel) Recv([]byte) (int, error)        { return 0, nil }
func (*countingRelayChannel) BufferedAmount() uint64          { return 0 }

// The group relay migration's failure path closes the link itself; runMedia's
// release closes it again when it returns. The channel closes once.
func TestRelayLinkClosesItsChannelOnce(t *testing.T) {
	var ch countingRelayChannel
	link := newRelayLink(&ch, nil)
	_ = link.Close()
	_ = link.Close()
	if got := ch.closes.Load(); got != 1 {
		t.Fatalf("relay channel closed %d times, want once", got)
	}
}
