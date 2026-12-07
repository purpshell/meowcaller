// Package e2ehook holds switches the end-to-end tests use to make a meowcaller
// client behave like another WhatsApp client. Nothing outside the tests sets them.
package e2ehook

import "sync"

var skipInitialMute sync.Map

// SkipInitialMuteAnnouncement makes outgoing calls placed through the WhatsApp
// client key never send their initial mute_v2, as whatsapp-rust callers do.
func SkipInitialMuteAnnouncement(key any) {
	skipInitialMute.Store(key, struct{}{})
}

// InitialMuteAnnouncementSkipped reports whether SkipInitialMuteAnnouncement was
// called for key.
func InitialMuteAnnouncementSkipped(key any) bool {
	_, ok := skipInitialMute.Load(key)
	return ok
}
