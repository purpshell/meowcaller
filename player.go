package meowcaller

import (
	"io"
	"sync"
)

// PlayerState is a Player's lifecycle state.
type PlayerState int

const (
	// PlayerIdle means no source is playing (none set, stopped, or finished).
	PlayerIdle PlayerState = iota
	// PlayerPlaying means the active source is streaming into the call.
	PlayerPlaying
	// PlayerPaused means playback is suspended (silence is sent in the meantime).
	PlayerPaused
)

// Player streams an AudioSource into a Call — the discord.js AudioPlayer analogue.
// Attach it with Call.Subscribe (or Call.Play as a shortcut); while Playing, the call
// pulls frames from the source on the codec's 60 ms cadence. When the source reaches
// io.EOF the player returns to PlayerIdle and fires OnFinish (queue the next source
// there for gapless playback).
type Player struct {
	mu       sync.Mutex
	src      AudioSource
	state    PlayerState
	onFinish func()
	// carry holds source samples not yet sent. The encoder takes exactly
	// FrameSamples per frame, so source frames of any other length are cut and
	// joined here. After EOF it holds the zero-padded tail of the finished source.
	carry []float32
}

// NewPlayer returns an idle Player.
func NewPlayer() *Player {
	return &Player{state: PlayerIdle}
}

// Play sets src as the active source and starts playback, replacing (and closing) any
// current source.
func (p *Player) Play(src AudioSource) {
	p.mu.Lock()
	old := p.src
	if old != nil {
		// A replaced source's unsent samples are dropped; the padded tail of a
		// source that already finished still plays before the new one.
		p.carry = nil
	}
	p.src = src
	p.state = PlayerPlaying
	p.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
}

// Pause suspends playback; the call sends silence until Resume.
func (p *Player) Pause() {
	p.mu.Lock()
	if p.state == PlayerPlaying {
		p.state = PlayerPaused
	}
	p.mu.Unlock()
}

// Resume continues a paused player.
func (p *Player) Resume() {
	p.mu.Lock()
	if p.state == PlayerPaused {
		p.state = PlayerPlaying
	}
	p.mu.Unlock()
}

// Stop halts playback and closes the active source.
func (p *Player) Stop() {
	p.mu.Lock()
	old := p.src
	p.src = nil
	p.state = PlayerIdle
	p.carry = nil
	p.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
}

// State returns the current PlayerState.
func (p *Player) State() PlayerState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state
}

// OnFinish registers a callback fired when the active source is exhausted (the player
// transitions to PlayerIdle). Replaces any previous callback.
func (p *Player) OnFinish(fn func()) {
	p.mu.Lock()
	p.onFinish = fn
	p.mu.Unlock()
}

// nextFrame is pulled by the engine's send loop each frame interval. It returns
// exactly FrameSamples samples, or nil to send silence (idle, paused, between
// sources, or a live source with nothing ready). Source frames of other lengths
// are cut and joined across calls. On source EOF it goes Idle and fires OnFinish
// (outside the lock); the final partial frame is zero-padded.
func (p *Player) nextFrame() []float32 {
	for {
		p.mu.Lock()
		if p.state == PlayerPaused {
			p.mu.Unlock()
			return nil
		}
		if len(p.carry) >= FrameSamples {
			frame := append([]float32(nil), p.carry[:FrameSamples]...)
			p.carry = p.carry[FrameSamples:]
			if len(p.carry) == 0 {
				p.carry = nil
			}
			p.mu.Unlock()
			return frame
		}
		if p.state != PlayerPlaying || p.src == nil {
			p.mu.Unlock()
			return nil
		}
		src := p.src
		p.mu.Unlock()

		frame, err := src.ReadFrame()
		if err == nil {
			if len(frame) == 0 {
				return nil
			}
			p.mu.Lock()
			if p.src != src {
				p.mu.Unlock()
				continue
			}
			if len(p.carry) == 0 && len(frame) == FrameSamples {
				p.mu.Unlock()
				return frame
			}
			p.carry = append(p.carry, frame...)
			p.mu.Unlock()
			continue
		}

		// Source exhausted (or errored): go idle, close it, and fire OnFinish once.
		p.mu.Lock()
		var finish func()
		if p.src == src { // still the active source (not replaced concurrently)
			p.src = nil
			p.state = PlayerIdle
			finish = p.onFinish
			if err == io.EOF {
				p.carry = append(p.carry, frame...)
				if rem := len(p.carry) % FrameSamples; rem != 0 {
					p.carry = append(p.carry, make([]float32, FrameSamples-rem)...)
				}
			} else {
				// A decode error ends playback; buffered samples are dropped.
				p.carry = nil
			}
		}
		var out []float32
		if len(p.carry) >= FrameSamples {
			out = append([]float32(nil), p.carry[:FrameSamples]...)
			p.carry = p.carry[FrameSamples:]
			if len(p.carry) == 0 {
				p.carry = nil
			}
		}
		p.mu.Unlock()
		_ = src.Close()
		if finish != nil {
			finish()
		}
		return out
	}
}
