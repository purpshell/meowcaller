package e2e

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/purpshell/meowcaller"
)

// countingConn is a caller-supplied media socket that counts the datagrams
// passing through it.
type countingConn struct {
	net.PacketConn
	sent, received *atomic.Int64
}

func (c countingConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	c.sent.Add(1)
	return c.PacketConn.WriteTo(p, addr)
}

func (c countingConn) ReadFrom(p []byte) (int, net.Addr, error) {
	n, addr, err := c.PacketConn.ReadFrom(p)
	if err == nil {
		c.received.Add(1)
	}
	return n, addr, err
}

// TestDirectCallRunsMediaOverSuppliedPacketConn gives the caller a socket
// factory (WithMediaPacketConn) and checks that the call's media goes through
// it and audio still flows both ways.
func TestDirectCallRunsMediaOverSuppliedPacketConn(t *testing.T) {
	s := startBarback(t)
	var sent, received, opened atomic.Int64
	caller := s.pairPeer(t, "caller", meowcaller.WithMediaPacketConn(func(*net.UDPAddr) (net.PacketConn, error) {
		opened.Add(1)
		udp, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4zero})
		if err != nil {
			return nil, err
		}
		return countingConn{PacketConn: udp, sent: &sent, received: &received}, nil
	}))
	callee := s.pairPeer(t, "callee")

	calleeAudio := &audioCounter{}
	callee.mc.OnIncomingCall(func(c *meowcaller.Call) {
		c.Receive(calleeAudio)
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
	callerAudio := &audioCounter{}
	call.Receive(callerAudio)
	call.Play(&toneSource{})

	waitFor(t, 20*time.Second, "callee to decode caller audio", func() bool { return calleeAudio.loud.Load() > 10 })
	waitFor(t, 20*time.Second, "caller to decode callee audio", func() bool { return callerAudio.loud.Load() > 10 })
	if opened.Load() == 0 || sent.Load() == 0 || received.Load() == 0 {
		t.Fatalf("supplied socket unused: opened=%d sent=%d received=%d", opened.Load(), sent.Load(), received.Load())
	}
	_ = call.Hangup()
}
