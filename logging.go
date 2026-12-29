package meowcaller

import (
	"net"

	"github.com/polymorfa/hypermeow/types"
	"github.com/purpshell/meowcaller/diag"
	"github.com/rs/zerolog"
)

// Option configures optional aspects of the client: the diagnostic logger,
// the diagnostics recorder, the media socket and the inbound offer gate. The
// zero configuration logs nothing, binds host UDP sockets and engages every
// offer.
type Option func(*config)

type config struct {
	log  zerolog.Logger
	diag *diag.Recorder

	offerGate       func(IncomingOffer) bool
	mediaPacketConn func(relayAddr *net.UDPAddr) (net.PacketConn, error)
}

func resolveConfig(opts []Option) config {
	c := config{log: zerolog.Nop()}
	for _, opt := range opts {
		opt(&c)
	}
	return c
}

// WithLogger sets the zerolog logger for debug/trace diagnostics. The library never
// configures logging itself; without this option the types are silent at zero cost.
// Pass the logger from a context, e.g. WithLogger(*zerolog.Ctx(ctx)).
func WithLogger(l zerolog.Logger) Option {
	return func(c *config) { c.log = l }
}

// WithDiagnostics attaches a developer-only *diag.Recorder that dumps exact,
// per-category call diagnostics (including raw secrets and media) to JSONL files.
// This is an opt-in maintainer carve-out from the library's sanitized logging and
// must never be enabled in production. Without it the recorder is nil and every
// diag emit is a no-op at zero cost.
func WithDiagnostics(rec *diag.Recorder) Option {
	return func(c *config) { c.diag = rec }
}

// WithMediaPacketConn makes every relay media connection run over the datagram
// socket fn returns instead of a host UDP socket, so media can leave through the
// same exit as signalling (a SOCKS5 UDP association, for example). fn is called
// once per relay connection with the relay's address; the call closes the socket
// when its media stops.
func WithMediaPacketConn(fn func(relayAddr *net.UDPAddr) (net.PacketConn, error)) Option {
	return func(c *config) { c.mediaPacketConn = fn }
}

// IncomingOffer is what an offer gate is told about an inbound call before the
// library engages with it.
type IncomingOffer struct {
	CallID string
	// From is the stanza's sender; Creator is the call-creator, the same user on
	// a 1:1 call.
	From    types.JID
	Creator types.JID
	// Group reports a group call or call-link invite.
	Group bool
	// Video reports that the offer advertises video.
	Video bool
	// Lightweight reports an audio-only group voice chat (offer lightweight="1").
	Lightweight bool
	// SilenceReason carries the <silence reason="..."/> attribute when present
	// (for example "vc_init", "vc_wave", "vc_wave_all", "lightweight").
	SilenceReason string
	// GroupJID is the @g.us chat JID on linked group calls and voice chats.
	GroupJID types.JID
}

// WithOfferGate makes the library ask before it engages with an inbound offer.
// When fn returns false nothing is decrypted, no <preaccept> is sent, no media
// starts and OnIncomingCall does not fire: the device stays as passive as a
// plain whatsmeow client. Without a gate every offer is engaged. fn runs on
// whatsmeow's event dispatch, so keep it short.
func WithOfferGate(fn func(IncomingOffer) bool) Option {
	return func(c *config) { c.offerGate = fn }
}
