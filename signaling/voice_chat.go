package signaling

import (
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"sort"
	"strings"

	waBinary "github.com/polymorfa/hypermeow/binary"
	"github.com/polymorfa/hypermeow/types"
)

// Exact <silence reason="..."> wire strings observed on incoming <call><offer>
// stanzas.
//
// Source of truth: Cellar whatsapp-1057172481, WAWebCallLogUtils.js:145-157
// and WAWebVoipCallOfferRingWindow.js:2-14.
const (
	SilenceReasonScheduled               = "scheduled"
	SilenceReasonPrivacy                 = "privacy"
	SilenceReasonLightweight             = "lightweight"
	SilenceReasonScreenSharing           = "screensharing"
	SilenceReasonGroupSetting            = "group_setting"
	SilenceReasonVCInit                  = "vc_init"
	SilenceReasonVCWave                  = "vc_wave"
	SilenceReasonVCWaveAll               = "vc_wave_all"
	SilenceReasonAddedAsLinkCreator      = "added_as_link_creator"
	SilenceReasonAddedForDeviceSwitching = "added_for_device_switching"
	SilenceReasonGroupChatAdd            = "group_chat_add"
	SilenceReasonWave                    = "wave"
)

// IsKnownSilenceReason reports whether reason is one of WhatsApp's defined
// <silence reason="..."/> wire strings.
func IsKnownSilenceReason(reason string) bool {
	switch reason {
	case SilenceReasonScheduled,
		SilenceReasonPrivacy,
		SilenceReasonLightweight,
		SilenceReasonScreenSharing,
		SilenceReasonGroupSetting,
		SilenceReasonVCInit,
		SilenceReasonVCWave,
		SilenceReasonVCWaveAll,
		SilenceReasonAddedAsLinkCreator,
		SilenceReasonAddedForDeviceSwitching,
		SilenceReasonGroupChatAdd,
		SilenceReasonWave:
		return true
	default:
		return false
	}
}

// IsVoiceChatSilenceReason reports whether a silence reason identifies a
// lightweight voice-chat offer or wave.
func IsVoiceChatSilenceReason(reason string) bool {
	switch reason {
	case SilenceReasonLightweight,
		SilenceReasonVCInit,
		SilenceReasonVCWave,
		SilenceReasonVCWaveAll,
		SilenceReasonWave:
		return true
	default:
		return false
	}
}

// IsWaveSilenceReason reports whether a silence reason identifies a voice-chat
// wave/greet offer.
func IsWaveSilenceReason(reason string) bool {
	switch reason {
	case SilenceReasonVCWave, SilenceReasonVCWaveAll, SilenceReasonWave:
		return true
	default:
		return false
	}
}

// OfferMetadata carries wire attributes parsed from an incoming <offer> node.
type OfferMetadata struct {
	CallID        string
	CallCreator   types.JID
	GroupJID      types.JID
	Lightweight   bool
	Joinable      bool
	HasVideo      bool
	SilenceReason string
	Phash         string
}

// ParseOfferMetadata extracts voice-chat, silence and group attributes from an
// incoming <offer> node.
//
// Source of truth: Cellar whatsapp-1057172481, WAWebVoipCallOfferStanzaParser.js:13-27
// and WAWebHandleVoipCall.js:57-88.
func ParseOfferMetadata(offer *waBinary.Node) OfferMetadata {
	if offer == nil {
		return OfferMetadata{}
	}
	attrs := offer.AttrGetter()
	meta := OfferMetadata{
		CallID:      attrs.OptionalString("call-id"),
		CallCreator: attrs.OptionalJIDOrEmpty("call-creator"),
		GroupJID:    attrs.OptionalJIDOrEmpty("group-jid"),
		Lightweight: attrs.OptionalString("lightweight") == "1",
		Joinable:    attrs.OptionalString("joinable") == "1",
		HasVideo:    OfferHasVideo(offer),
		Phash:       attrs.OptionalString("phash"),
	}
	if silence, ok := offer.GetOptionalChildByTag("silence"); ok {
		meta.SilenceReason = strings.TrimSpace(silence.AttrGetter().OptionalString("reason"))
	}
	return meta
}

// OfferUsesAckInsteadOfReceipt reports whether an incoming <offer> carries a
// non-empty <silence reason="..."/> child and must be acknowledged with a
// normal <ack> rather than an offer <receipt>.
//
// Source of truth: Android 2.26.48.75 X/C37349Ga9.java:793-796.
func OfferUsesAckInsteadOfReceipt(offer *waBinary.Node) bool {
	return ParseOfferMetadata(offer).SilenceReason != ""
}

// ShouldAutoAckCallTag reports whether an incoming <call> child tag is
// immediately auto-acknowledged with <ack class="call" type="{tag}" .../>.
// Lifecycle/receipt-bearing tags (offer, accept, reject, enc_rekey, terminate)
// return false.
//
// Source of truth: Android 2.26.48.75 X/C35054Fap.java:68-93.
func ShouldAutoAckCallTag(childTag string) bool {
	switch childTag {
	case "", "offer", "accept", "reject", "enc_rekey", "terminate":
		return false
	default:
		return true
	}
}

// ComputePhashV1 computes WhatsApp's participant hash v1 ("1:" + base64(SHA-1[:6]))
// over the deduplicated, sorted non-AD user JIDs (typically all group member LIDs
// plus self LID).
//
// Source of truth: Cellar whatsapp-1057172481, WAWebPhashUtils.js:18-22 and
// WAWebVoipVoiceChatUtils.js:53-59.
func ComputePhashV1(jids []types.JID) string {
	if len(jids) == 0 {
		return ""
	}
	seen := make(map[string]struct{}, len(jids))
	formatted := make([]string, 0, len(jids))
	for _, jid := range jids {
		jid = jid.ToNonAD()
		if jid.IsEmpty() {
			continue
		}
		s := jid.String()
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		formatted = append(formatted, s)
	}
	if len(formatted) == 0 {
		return ""
	}
	sort.Strings(formatted)
	sum := sha1.Sum([]byte(strings.Join(formatted, "")))
	return "1:" + base64.StdEncoding.EncodeToString(sum[:6])
}

// VoiceChatAcceptParams are the inputs for joining an ongoing lightweight
// voice chat via an audio-only <accept> stanza.
type VoiceChatAcceptParams struct {
	CallID      string
	CallCreator types.JID
	GroupJID    types.JID
	Phash       string
	RequestID   string
}

// BuildVoiceChatAccept builds the audio-only <accept> stanza used to join an
// ongoing lightweight voice chat.
func BuildVoiceChatAccept(params VoiceChatAcceptParams) (waBinary.Node, error) {
	if params.CallID == "" || params.CallCreator.IsEmpty() || params.RequestID == "" {
		return waBinary.Node{}, fmt.Errorf("signaling: build voice chat accept: incomplete identity")
	}
	accept, err := BuildActiveGroupAccept(params.CallID, params.CallCreator, params.RequestID, false)
	if err != nil {
		return waBinary.Node{}, err
	}
	children := accept.GetChildren()
	if len(children) == 1 {
		action := children[0]
		if !params.GroupJID.IsEmpty() {
			action.Attrs["group-jid"] = params.GroupJID
		}
		if phash := strings.TrimSpace(params.Phash); phash != "" {
			action.Attrs["phash"] = phash
		}
		action.Attrs["lightweight"] = "1"
		accept.Content = []waBinary.Node{action}
	}
	return accept, nil
}
