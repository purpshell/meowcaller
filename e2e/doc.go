// Package e2e runs meowcaller calls end to end against Barback, the mock
// WhatsApp server, with two freshly paired linked devices. Barback routes the
// call stanzas, injects the relay block and runs a loopback DTLS/SCTP media
// relay, so a call exercises signaling, keying and the media path together.
//
// The tests skip unless BARBACK_BIN names a Barback binary built with the
// server-webrtc feature:
//
//	BARBACK_BIN=/path/to/barback go test ./...
//
// MEOWCALLER_E2E_LOG=1 prints both clients' debug logs, and BARBACK_DUMP_LOGS=1
// prints the server log even when a test passes.
package e2e
