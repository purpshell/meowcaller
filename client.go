package meowcaller

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"

	"github.com/purpshell/meowcaller/diag"
	"github.com/purpshell/meowcaller/signaling"
	"github.com/rs/zerolog"
	"github.com/polymorfa/hypermeow"
	"github.com/polymorfa/hypermeow/types"
)

// Client is the managed entry point to the WhatsApp calling stack. It wraps a
// *whatsmeow.Client and drives direct and group call lifecycles. Construct it
// before connecting whatsmeow so the raw call adapter can be installed safely.
//
// The library never configures logging; pass WithLogger to surface its debug/trace.
type Client struct {
	wa   *whatsmeow.Client
	log  zerolog.Logger
	diag *diag.Recorder
	eng  *engine

	offerGate       func(IncomingOffer) bool
	mediaPacketConn func(relayAddr *net.UDPAddr) (net.PacketConn, error)

	getGroupInfo func(context.Context, types.JID) (*types.GroupInfo, error)
	ownGroupJIDs func() []types.JID

	mu             sync.Mutex
	onIncomingCall func(*Call)
	onVoiceChat    func(VoiceChatAnnouncement)
}

// VoiceChatAnnouncement is emitted when a non-joinable lightweight voice chat
// wave/announcement offer arrives (Offer #1 of WhatsApp's two-offer flow). It
// never enters the ringing-call slot: join directly with JoinOngoingVoiceChat
// (which uses <lobby/> + <accept>) or wait for the joinable="1" invite offer.
type VoiceChatAnnouncement struct {
	CallID        string
	CallCreator   types.JID
	From          types.JID
	GroupJID      types.JID
	SilenceReason string
	Phash         string
	Participants  []GroupCallParticipant
}

// CallOptions controls media negotiated for an outbound call.
type CallOptions struct {
	// Video advertises a WhatsApp video call. The caller must provide encoded H.264
	// access units with Call.SendVideo after media is active.
	Video bool
}

// GroupCallOptions controls media and optional chat binding for an outbound group call.
type GroupCallOptions struct {
	// GroupJID binds the call to a WhatsApp group. Leave empty for an ad-hoc call.
	GroupJID string
	// Video advertises an H.264 group video call. Must be false when Lightweight is true.
	Video bool
	// Lightweight starts an audio-only group voice chat (offer lightweight="1").
	// Requires GroupJID and removes the 31-remote participant ceiling.
	Lightweight bool
	// Phash carries the phashV1 group membership hash on lightweight voice chats.
	// StartVoiceChat and GroupCallByIDWithOptions compute it automatically when empty.
	Phash string
	// PhashOnly starts a lightweight voice chat with phash only (no <group_info>
	// target fan-out). Requires Lightweight and a non-empty Phash.
	PhashOnly bool
}

// VoiceChatOptions controls how a lightweight group voice chat is started.
type VoiceChatOptions struct {
	// PhashOnly forces a phash-only voice chat offer without explicit target
	// fan-out even when the group has 32 or fewer members.
	PhashOnly bool
}

// JoinVoiceChatParams identifies an ongoing lightweight group voice chat to join.
type JoinVoiceChatParams struct {
	CallID      string
	CallCreator string
	GroupJID    string
	Phash       string
}

// NewClient wraps a connected whatsmeow client and installs the call event handlers.
// Construct it before the whatsmeow client connects so the low-level <ack>/<call>
// interception is in place before the receive loop starts.
func NewClient(wa *whatsmeow.Client, opts ...Option) *Client {
	cfg := resolveConfig(opts)
	c := &Client{
		wa: wa, log: cfg.log, diag: cfg.diag,
		offerGate:       cfg.offerGate,
		mediaPacketConn: cfg.mediaPacketConn,
		getGroupInfo:    wa.GetGroupInfo,
		ownGroupJIDs: func() []types.JID {
			return []types.JID{wa.Store.GetJID(), wa.Store.GetLID()}
		},
	}
	c.eng = newEngine(c)
	c.eng.install()
	return c
}

// Call places a 1:1 call to target (a phone number, a phone JID, or an @lid JID),
// returning the live Call once the offer is on the wire. Attach a Player and listeners
// to the returned Call; media starts automatically once the peer answers and the relay
// endpoint arrives.
func (c *Client) Call(ctx context.Context, target string) (*Call, error) {
	return c.CallWithOptions(ctx, target, CallOptions{})
}

// CallWithOptions places a 1:1 call with explicit media options.
func (c *Client) CallWithOptions(ctx context.Context, target string, opts CallOptions) (*Call, error) {
	return c.eng.placeCall(ctx, target, opts)
}

// GroupCall places an audio group call to at least two remote targets.
func (c *Client) GroupCall(ctx context.Context, targets ...string) (*Call, error) {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/ceaa2156015e8f24e09328fb7a9c89203295efff/datasheets/api-initial-group-call.md#L61-L107
	return c.GroupCallWithOptions(ctx, targets, GroupCallOptions{})
}

// GroupCallWithOptions places a group call with explicit media and group binding.
func (c *Client) GroupCallWithOptions(
	ctx context.Context,
	targets []string,
	opts GroupCallOptions,
) (*Call, error) {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/ceaa2156015e8f24e09328fb7a9c89203295efff/datasheets/api-initial-group-call.md#L61-L107
	return c.eng.placeGroupCall(ctx, targets, opts)
}

// GroupCallByID places an audio call to every remote member of a WhatsApp group.
// The groupID may be a bare numeric ID or a canonical @g.us JID.
func (c *Client) GroupCallByID(ctx context.Context, groupID string) (*Call, error) {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/c52f804a98140e46516e91a9d2495f174f894a2a/datasheets/api-initial-group-call.md#L84-L115
	return c.GroupCallByIDWithOptions(ctx, groupID, GroupCallOptions{})
}

// GroupCallByIDWithOptions resolves a WhatsApp group roster and places one bound
// group call to all remote members with explicit media options.
// When opts.Lightweight is true, the call is audio-only with no upper group-size cap.
func (c *Client) GroupCallByIDWithOptions(
	ctx context.Context,
	groupID string,
	opts GroupCallOptions,
) (*Call, error) {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/c52f804a98140e46516e91a9d2495f174f894a2a/datasheets/api-initial-group-call.md#L84-L115
	if opts.Lightweight && opts.Video {
		return nil, errors.New("meowcaller: lightweight voice chat calls are audio-only")
	}
	groupJID, err := parseGroupCallID(groupID)
	if err != nil {
		return nil, err
	}
	if c.getGroupInfo == nil {
		return nil, errors.New("meowcaller: group roster lookup is unavailable")
	}
	info, err := c.getGroupInfo(ctx, groupJID)
	if err != nil {
		return nil, fmt.Errorf("meowcaller: get group info: %w", err)
	}
	if info == nil {
		return nil, errors.New("meowcaller: group roster lookup returned no group")
	}
	selfIDs := c.groupSelfJIDs()
	targets := remoteGroupCallTargets(info.Participants, selfIDs)
	opts.GroupJID = groupJID.String()
	if opts.Lightweight {
		if opts.Phash == "" {
			opts.Phash = groupVoiceChatPhash(info.Participants, selfIDs)
		}
		if opts.PhashOnly || opts.Phash != "" {
			if opts.Phash == "" {
				return nil, errors.New("meowcaller: phash-only voice chat requires member LIDs")
			}
			opts.PhashOnly = true
			return c.GroupCallWithOptions(ctx, nil, opts)
		}
		if len(targets) < 1 {
			return nil, errors.New("meowcaller: voice chat requires at least one remote member")
		}
		return c.GroupCallWithOptions(ctx, targets, opts)
	}
	if len(targets) < 2 {
		return nil, errors.New("meowcaller: group call by ID requires at least two remote members")
	}
	if len(targets) > 31 {
		return nil, fmt.Errorf(
			"meowcaller: group call by ID has %d remote members; at most 31 can be called",
			len(targets),
		)
	}
	return c.GroupCallWithOptions(ctx, targets, opts)
}

// StartVoiceChat starts an audio-only lightweight voice chat bound to a WhatsApp
// group of any size (including 33+ participant groups).
func (c *Client) StartVoiceChat(ctx context.Context, groupID string) (*Call, error) {
	return c.StartVoiceChatWithOptions(ctx, groupID, VoiceChatOptions{})
}

// StartVoiceChatWithOptions starts an audio-only lightweight voice chat bound to
// a WhatsApp group with explicit options.
func (c *Client) StartVoiceChatWithOptions(
	ctx context.Context,
	groupID string,
	opts VoiceChatOptions,
) (*Call, error) {
	return c.GroupCallByIDWithOptions(ctx, groupID, GroupCallOptions{
		Lightweight: true,
		PhashOnly:   opts.PhashOnly,
	})
}

// JoinOngoingVoiceChat joins an active lightweight group voice chat. If an
// incoming joinable offer for params.CallID is already ringing locally, it
// answers that call directly; otherwise it enters via <lobby/> and follows
// with audio-only <preaccept>/<accept> once the lobby ACK returns <group_info>.
func (c *Client) JoinOngoingVoiceChat(ctx context.Context, params JoinVoiceChatParams) (*Call, error) {
	if c == nil || c.eng == nil {
		return nil, errors.New("meowcaller: call signaling is unavailable")
	}
	return c.eng.joinVoiceChat(ctx, params)
}

// QueryVoiceChatLobby queries an ongoing voice chat or group call roster via
// <lobby query="1"/> without joining it.
func (c *Client) QueryVoiceChatLobby(ctx context.Context, callID, callCreator string) (*GroupCallState, error) {
	if c == nil || c.eng == nil {
		return nil, errors.New("meowcaller: call signaling is unavailable")
	}
	return c.eng.queryVoiceChatLobby(ctx, callID, callCreator)
}

// OnVoiceChat registers a listener for non-joinable lightweight voice-chat
// wave/announcement offers (Offer #1). These do not ring or trigger
// OnIncomingCall.
func (c *Client) OnVoiceChat(fn func(VoiceChatAnnouncement)) {
	c.mu.Lock()
	c.onVoiceChat = fn
	c.mu.Unlock()
}

func (c *Client) voiceChatHandler() func(VoiceChatAnnouncement) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.onVoiceChat
}

func groupVoiceChatPhash(participants []types.GroupParticipant, self []types.JID) string {
	lids := make([]types.JID, 0, len(participants)+1)
	for _, jid := range self {
		if jid = jid.ToNonAD(); !jid.IsEmpty() && jid.Server == types.HiddenUserServer {
			lids = append(lids, jid)
		}
	}
	for _, p := range participants {
		switch {
		case !p.LID.IsEmpty() && p.LID.Server == types.HiddenUserServer:
			lids = append(lids, p.LID.ToNonAD())
		case !p.JID.IsEmpty() && p.JID.Server == types.HiddenUserServer:
			lids = append(lids, p.JID.ToNonAD())
		default:
			return ""
		}
	}
	return signaling.ComputePhashV1(lids)
}

func parseGroupCallID(raw string) (types.JID, error) {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/c52f804a98140e46516e91a9d2495f174f894a2a/datasheets/api-initial-group-call.md#L106-L115
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return types.EmptyJID, errors.New("meowcaller: group ID is required")
	}
	if !strings.ContainsRune(raw, '@') {
		raw += "@" + types.GroupServer
	}
	jid, err := types.ParseJID(raw)
	if err != nil || jid.Server != types.GroupServer || jid.User == "" {
		return types.EmptyJID, errors.New("meowcaller: invalid group JID")
	}
	return jid.ToNonAD(), nil
}

func (c *Client) groupSelfJIDs() []types.JID {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/c52f804a98140e46516e91a9d2495f174f894a2a/datasheets/api-initial-group-call.md#L108-L115
	if c.ownGroupJIDs == nil {
		return nil
	}
	return c.ownGroupJIDs()
}

func remoteGroupCallTargets(
	participants []types.GroupParticipant,
	self []types.JID,
) []string {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/c52f804a98140e46516e91a9d2495f174f894a2a/datasheets/api-initial-group-call.md#L108-L115
	seen := make(map[types.JID]struct{}, len(participants)*3+len(self))
	for _, jid := range self {
		if jid = jid.ToNonAD(); !jid.IsEmpty() {
			seen[jid] = struct{}{}
		}
	}
	targets := make([]string, 0, len(participants))
	for _, participant := range participants {
		identities := []types.JID{
			participant.JID.ToNonAD(),
			participant.PhoneNumber.ToNonAD(),
			participant.LID.ToNonAD(),
		}
		duplicate := false
		for _, jid := range identities {
			if jid.IsEmpty() {
				continue
			}
			if _, exists := seen[jid]; exists {
				duplicate = true
				break
			}
		}
		for _, jid := range identities {
			if !jid.IsEmpty() {
				seen[jid] = struct{}{}
			}
		}
		if duplicate {
			continue
		}
		target := types.EmptyJID
		for _, jid := range identities {
			if !jid.IsEmpty() {
				target = jid
				break
			}
		}
		if target.IsEmpty() {
			continue
		}
		targets = append(targets, target.String())
	}
	return targets
}

// HookError reports whether the library could install its handlers into the
// wrapped whatsmeow client. When it is not nil, inbound offers still arrive as
// whatsmeow events but outbound calls and relay allocation do not work, so a
// caller should treat calls as unavailable. Check it after a whatsmeow update.
func (c *Client) HookError() error {
	return c.eng.requireRawCallAdapter()
}

// OnIncomingCall registers the listener fired for each inbound call offer. The handler
// receives a Call that has not been answered yet; call Answer or Reject on it. Only the
// most recently registered listener is used.
func (c *Client) OnIncomingCall(fn func(*Call)) {
	c.mu.Lock()
	c.onIncomingCall = fn
	c.mu.Unlock()
}

// incomingCallHandler returns the registered inbound-call listener, or nil.
func (c *Client) incomingCallHandler() func(*Call) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.onIncomingCall
}
