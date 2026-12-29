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
	if groupInfo, ok := offer.GetOptionalChildByTag("group_info"); ok {
		if phash := strings.TrimSpace(groupInfo.AttrGetter().OptionalString("phash")); phash != "" {
			meta.Phash = phash
		}
	}
	if silence, ok := offer.GetOptionalChildByTag("silence"); ok {
		meta.SilenceReason = strings.TrimSpace(silence.AttrGetter().OptionalString("reason"))
	}
	return meta
}

// IsAnnouncementOffer reports whether an incoming <offer> is a non-joinable
// lightweight voice-chat wave/announcement offer (Offer #1 in WhatsApp's
// two-offer voice chat flow). Calling <preaccept>/<accept> on an announcement
// offer earns error="403"; callers must surface it without ringing and wait
// for either the joinable="1" invite offer or join via <lobby/>.
//
// Source of truth: live verification (Baileys#3281) and WhatsApp.app native
// wa-voip disassembly.
func (m OfferMetadata) IsAnnouncementOffer() bool {
	return !m.Joinable && (m.Lightweight || IsVoiceChatSilenceReason(m.SilenceReason))
}

// IsVoiceChatWaveOffer reports whether an incoming <offer> node is a
// non-joinable lightweight voice-chat wave/announcement offer.
func IsVoiceChatWaveOffer(offer *waBinary.Node) bool {
	return ParseOfferMetadata(offer).IsAnnouncementOffer()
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

// WaveAllOfferParams are the wire inputs for a group-wide voice-chat wave
// (<silence reason="vc_wave_all"/>) addressed to {callId}@call.
//
// Source of truth: WhatsApp macOS native wa-voip in_call_actions.cc
// (wa_call_wave_internal -> make_and_send_offer with silence_reason = 8).
type WaveAllOfferParams struct {
	CallID       string
	CallCreator  types.JID
	GroupJID     types.JID
	Phash        string
	Participants []GroupCallParticipant
}

// BuildWaveAllOffer builds the group-wide voice-chat wave offer stanza:
// <call to="{callId}@call"><offer call-id="..." call-creator="..." group-jid="{groupJid}" lightweight="1">
// <audio .../><net medium="3"/><group_info [phash="1:..."]>...</group_info><silence reason="vc_wave_all"/></offer></call>
func BuildWaveAllOffer(params WaveAllOfferParams) (waBinary.Node, error) {
	if params.CallID == "" || params.CallCreator.IsEmpty() {
		return waBinary.Node{}, fmt.Errorf("signaling: build wave all offer: call ID and call creator are required")
	}
	if params.GroupJID.IsEmpty() || params.GroupJID.Server != types.GroupServer {
		return waBinary.Node{}, fmt.Errorf("signaling: build wave all offer: group JID is required")
	}
	if len(params.Participants) == 0 {
		return waBinary.Node{}, fmt.Errorf("signaling: build wave all offer: at least one participant (self) is required")
	}
	users, err := buildGroupUsers(params.Participants, params.CallCreator, false)
	if err != nil {
		return waBinary.Node{}, err
	}
	groupInfo := waBinary.Node{Tag: "group_info", Content: users}
	if phash := strings.TrimSpace(params.Phash); phash != "" {
		groupInfo.Attrs = waBinary.Attrs{"phash": phash}
	}
	children := []waBinary.Node{
		audioOpus("8000"),
		audioOpus("16000"),
		{Tag: "net", Attrs: waBinary.Attrs{"medium": "3"}},
		groupInfo,
		{Tag: "silence", Attrs: waBinary.Attrs{"reason": SilenceReasonVCWaveAll}},
	}
	offer := offerAction("offer", params.CallID, params.CallCreator, children)
	offer.Attrs["group-jid"] = params.GroupJID
	offer.Attrs["lightweight"] = "1"
	return callWrap(types.NewJID(params.CallID, "call"), nil, offer), nil
}

// BuildRemoveUser builds the group call kick/remove stanza:
// <call to="{callId}@call" id="..."><remove_user call-id="..." call-creator="..." jid="{userJid}"/></call>
//
// Source of truth: WhatsApp macOS native wa-voip serialize_remove_user.
func BuildRemoveUser(callID string, callCreator, target types.JID, requestID string) (waBinary.Node, error) {
	if callID == "" || callCreator.IsEmpty() || target.IsEmpty() || requestID == "" {
		return waBinary.Node{}, fmt.Errorf("signaling: build remove_user: incomplete identity")
	}
	action := waBinary.Node{
		Tag: "remove_user",
		Attrs: waBinary.Attrs{
			"call-id":      callID,
			"call-creator": callCreator,
			"jid":          target.ToNonAD(),
		},
	}
	return callWrap(types.NewJID(callID, "call"), &requestID, action), nil
}

// BuildCancelOffer builds the cancel-invite stanza for an unanswered invite:
// <call to="{targetJid}" id="..."><cancel_offer call-id="..." call-creator="..."><destination><to jid="..."/></destination></cancel_offer></call>
//
// Source of truth: WhatsApp macOS native wa-voip serialize_cancel_offer.
func BuildCancelOffer(callID string, to, callCreator types.JID, destinations []types.JID, requestID string) (waBinary.Node, error) {
	if callID == "" || to.IsEmpty() || callCreator.IsEmpty() || requestID == "" {
		return waBinary.Node{}, fmt.Errorf("signaling: build cancel_offer: incomplete identity")
	}
	if len(destinations) == 0 {
		return waBinary.Node{}, fmt.Errorf("signaling: build cancel_offer: at least one destination device is required")
	}
	action := waBinary.Node{
		Tag: "cancel_offer",
		Attrs: waBinary.Attrs{
			"call-id":      callID,
			"call-creator": callCreator,
		},
		Content: []waBinary.Node{destinationTo(destinations)},
	}
	return callWrap(to, &requestID, action), nil
}

// BuildLobby builds <call to="{callId}@call" id="{requestId}"><lobby call-id="{callId}" call-creator="{creator}" [query="1"]/></call>.
//
// With query=false, enters the lobby of an ongoing voice chat / group call
// without waiting for a manual ring; with query=true, inspects the current
// roster without joining.
//
// Source of truth: WhatsApp.app ARM64 native wa-voip serialize_lobby (0x104ccd194).
func BuildLobby(callID string, creator types.JID, query bool, requestID string) (waBinary.Node, error) {
	if callID == "" || creator.IsEmpty() || requestID == "" {
		return waBinary.Node{}, fmt.Errorf("signaling: build lobby: incomplete identity")
	}
	attrs := waBinary.Attrs{
		"call-id":      callID,
		"call-creator": creator,
	}
	if query {
		attrs["query"] = "1"
	}
	action := waBinary.Node{Tag: "lobby", Attrs: attrs}
	return callWrap(types.NewJID(callID, "call"), &requestID, action), nil
}

// ParseLobbyAck parses <ack class="call" type="lobby"><group_info .../></ack>
// returned by the server for a <lobby/> or <lobby query="1"/> request.
//
// Source of truth: WhatsApp.app ARM64 native wa-voip handle_lobby_ack.
func ParseLobbyAck(node *waBinary.Node) (*GroupCallUpdate, bool, error) {
	if err := validateCallLinkAckEnvelope(node, "lobby"); err != nil {
		return nil, false, err
	}
	if errCode := node.AttrGetter().OptionalString("error"); errCode != "" {
		return nil, false, fmt.Errorf("signaling: lobby failed with error %s", errCode)
	}
	return ParseInitialGroupCallAck(node)
}
