package meowcaller

import (
	"net"

	"github.com/purpshell/meowcaller/diag"
	"github.com/rs/zerolog"
)

// Option configures optional aspects of the call/media types: the diagnostic
// logger, the diagnostics recorder and the media socket. The zero configuration
// logs nothing and binds host UDP sockets.
type Option func(*config)

type config struct {
	log  zerolog.Logger
	diag *diag.Recorder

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
