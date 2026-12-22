package signaling

import (
	"fmt"
	"strconv"
	"strings"

	waBinary "github.com/polymorfa/hypermeow/binary"
	"github.com/polymorfa/hypermeow/types"
)

// CallLinkMedia is the media mode encoded in a call link.
type CallLinkMedia string

const (
	// CallLinkMediaAudio creates or joins an audio call.
	CallLinkMediaAudio CallLinkMedia = "audio"
	// CallLinkMediaVideo creates or joins a video call.
	CallLinkMediaVideo CallLinkMedia = "video"
)

// CallLink is a reusable call-link token.
type CallLink struct {
	Token string
	Media CallLinkMedia
}

// CallLinkPreview is the metadata returned before joining a link.
type CallLinkPreview struct {
	Token              string
	Media              CallLinkMedia
	Creator            types.JID
	CreatorPN          types.JID
	WaitingRoomEnabled bool
	IsAdmin            bool
}

// CallLinkJoin is the admitted or waiting result of joining a link.
type CallLinkJoin struct {
	Token              string
	Media              CallLinkMedia
	CallID             string
	CallCreator        types.JID
	WaitingRoomEnabled bool
	InWaitingRoom      bool
	IsAdmin            bool
	Group              *GroupCallUpdate
}

// WaitingRoom is one authoritative call-link waiting-room snapshot.
type WaitingRoom struct {
	CallID        string
	CallCreator   types.JID
	LinkToken     string
	Media         CallLinkMedia
	Enabled       bool
	IsAdmin       bool
	TransactionID uint32
	Users         []WaitingRoomUser
}

// WaitingRoomUser is one user in a waiting-room snapshot.
type WaitingRoomUser struct {
	JID   types.JID
	PN    types.JID
	State string
	// AccountKind is the raw account_kind attribute; AccountKindGuest for a
	// call-link guest.
	AccountKind string
	// Name is the user's push name, or the name a guest typed.
	Name string
}

// IsGuest reports whether the waiting user has no WhatsApp account.
func (u WaitingRoomUser) IsGuest() bool { return u.AccountKind == AccountKindGuest }

// CallLinkCreateOptions configures optional attributes on link_create.
//
// Source of truth: Cellar whatsapp-1057172481, WASmaxVoipLinkCreateRPC.js:99-115.
type CallLinkCreateOptions struct {
	// WaitingRoomEnabled emits waiting_room_enabled="1" when true.
	WaitingRoomEnabled bool
	// EventStartTime, when > 0, emits <event start_time="{unixSec}"/>.
	EventStartTime int64
}

// CallLinkQueryAction is the optional action attribute on link_query.
//
// Source of truth: Cellar whatsapp-1057172481, WASmaxInVoipEnums.js:8-11
// and WASmaxVoipLinkQueryRPC.js:138-148.
type CallLinkQueryAction string

const (
	CallLinkQueryActionPreview CallLinkQueryAction = "preview"
	CallLinkQueryActionEdit    CallLinkQueryAction = "link_edit"
)

// BuildCallLinkCreate builds the service request that creates a call link.
func BuildCallLinkCreate(media CallLinkMedia, requestID string) (waBinary.Node, error) {
	return BuildCallLinkCreateWithOptions(media, requestID, CallLinkCreateOptions{})
}

// BuildCallLinkCreateWithOptions builds link_create with optional waiting-room
// and scheduled-event attributes.
func BuildCallLinkCreateWithOptions(
	media CallLinkMedia,
	requestID string,
	opts CallLinkCreateOptions,
) (waBinary.Node, error) {
	// Source of truth: Cellar whatsapp-1057172481, WASmaxVoipLinkCreateRPC.js:99-115.
	if err := validateCallLinkMedia(media); err != nil {
		return waBinary.Node{}, err
	}
	attrs := waBinary.Attrs{"media": string(media)}
	if opts.WaitingRoomEnabled {
		attrs["waiting_room_enabled"] = "1"
	}
	var children []waBinary.Node
	if opts.EventStartTime > 0 {
		children = append(children, waBinary.Node{
			Tag:   "event",
			Attrs: waBinary.Attrs{"start_time": strconv.FormatInt(opts.EventStartTime, 10)},
		})
	}
	return buildCallServiceRequest(requestID, waBinary.Node{Tag: "link_create", Attrs: attrs, Content: children})
}

// BuildCallLinkQuery builds the service request that previews a call link.
func BuildCallLinkQuery(token string, media CallLinkMedia, requestID string) (waBinary.Node, error) {
	return BuildCallLinkQueryWithAction(token, media, "", requestID)
}

// BuildCallLinkQueryWithAction builds link_query with an optional action
// ("preview" or "link_edit").
func BuildCallLinkQueryWithAction(
	token string,
	media CallLinkMedia,
	action CallLinkQueryAction,
	requestID string,
) (waBinary.Node, error) {
	// Source of truth: Cellar whatsapp-1057172481, WASmaxVoipLinkQueryRPC.js:138-148.
	if strings.TrimSpace(token) == "" {
		return waBinary.Node{}, fmt.Errorf("signaling: call-link token is required")
	}
	if err := validateCallLinkMedia(media); err != nil {
		return waBinary.Node{}, err
	}
	attrs := waBinary.Attrs{"token": token, "media": string(media)}
	switch action {
	case "":
	case CallLinkQueryActionPreview, CallLinkQueryActionEdit:
		attrs["action"] = string(action)
	default:
		return waBinary.Node{}, fmt.Errorf("signaling: invalid call-link query action %q", action)
	}
	return buildCallServiceRequest(requestID, waBinary.Node{
		Tag: "link_query", Attrs: attrs,
	})
}

// BuildCallLinkEdit builds the call-link edit RPC:
// <call to="call" id="..."><link_edit token="{token}" media="audio|video" waiting_room_enabled="0|1"/></call>
//
// Source of truth: WhatsApp macOS native wa-voip serialize_link_edit.
func BuildCallLinkEdit(
	token string,
	media CallLinkMedia,
	waitingRoomEnabled bool,
	requestID string,
) (waBinary.Node, error) {
	if strings.TrimSpace(token) == "" {
		return waBinary.Node{}, fmt.Errorf("signaling: call-link token is required")
	}
	if err := validateCallLinkMedia(media); err != nil {
		return waBinary.Node{}, err
	}
	value := "0"
	if waitingRoomEnabled {
		value = "1"
	}
	return buildCallServiceRequest(requestID, waBinary.Node{
		Tag: "link_edit",
		Attrs: waBinary.Attrs{
			"token":                token,
			"media":                string(media),
			"waiting_room_enabled": value,
		},
	})
}

// ParseCallLinkEditAck parses a link_edit ACK.
func ParseCallLinkEditAck(node *waBinary.Node) (*CallLink, error) {
	if err := validateCallLinkAckEnvelope(node, "link_edit"); err != nil {
		return nil, err
	}
	if errCode := node.AttrGetter().OptionalString("error"); errCode != "" {
		return nil, fmt.Errorf("signaling: link_edit failed with error %s", errCode)
	}
	child, ok := node.GetOptionalChildByTag("link_edit")
	if !ok {
		return &CallLink{}, nil
	}
	attrs := child.AttrGetter()
	media, err := parseCallLinkMedia(attrs.String("media"))
	if err != nil {
		return nil, err
	}
	link := &CallLink{Token: attrs.String("token"), Media: media}
	if err = attrs.Error(); err != nil {
		return nil, fmt.Errorf("signaling: parse link_edit ACK: %w", err)
	}
	if link.Token == "" {
		return nil, fmt.Errorf("signaling: parse link_edit ACK: missing token")
	}
	return link, nil
}

// BuildCallLinkWaitingRoomToggle builds the link-level waiting-room toggle RPC
// sent to the "call" domain JID before or outside an active call.
//
// Source of truth: Cellar whatsapp-1057172481, WASmaxVoipWaitingRoomToggleCallLinkRPC.js:93-103.
func BuildCallLinkWaitingRoomToggle(
	token string,
	media CallLinkMedia,
	enabled bool,
	requestID string,
) (waBinary.Node, error) {
	if strings.TrimSpace(token) == "" {
		return waBinary.Node{}, fmt.Errorf("signaling: call-link token is required")
	}
	if err := validateCallLinkMedia(media); err != nil {
		return waBinary.Node{}, err
	}
	value := "0"
	if enabled {
		value = "1"
	}
	return buildCallServiceRequest(requestID, waBinary.Node{
		Tag: "waiting_room_toggle",
		Attrs: waBinary.Attrs{
			"enabled":    value,
			"link-token": token,
			"media":      string(media),
		},
	})
}

// ParseCallLinkWaitingRoomToggleAck parses the ACK/NACK for a link-level
// waiting_room_toggle request and returns the echoed link token.
//
// Source of truth: Cellar whatsapp-1057172481, WASmaxVoipWaitingRoomToggleCallLinkRPC.js:35-92.
func ParseCallLinkWaitingRoomToggleAck(node *waBinary.Node) (string, error) {
	if err := validateCallLinkAckEnvelope(node, "waiting_room_toggle"); err != nil {
		return "", err
	}
	if errCode := node.AttrGetter().OptionalString("error"); errCode != "" {
		return "", fmt.Errorf("signaling: waiting_room_toggle failed with error %s", errCode)
	}
	child, ok := node.GetOptionalChildByTag("waiting_room_toggle")
	if !ok {
		return "", fmt.Errorf("signaling: parse waiting_room_toggle ACK: missing payload")
	}
	token := child.AttrGetter().String("link-token")
	if token == "" {
		return "", fmt.Errorf("signaling: parse waiting_room_toggle ACK: missing link-token")
	}
	return token, nil
}

// CallLinkJoinOptions are optional link_join attributes.
type CallLinkJoinOptions struct {
	// PushName is the display name other participants see. A call-link guest
	// has no profile name, so it must send one; a paired account may omit it.
	//
	// Unverified in WhatsApp Web JS: link_join is built by the native VoIP
	// module, which the stored bundles do not index. The attribute name
	// matches the roster's push_name (WAWebHandleVoipCall.js:52-63).
	PushName string
}

// BuildCallLinkJoin builds the media-capability request that joins a link.
func BuildCallLinkJoin(token string, media CallLinkMedia, requestID string) (waBinary.Node, error) {
	return BuildCallLinkJoinWithOptions(token, media, requestID, CallLinkJoinOptions{})
}

// BuildCallLinkJoinWithOptions builds a link_join request with optional attributes.
func BuildCallLinkJoinWithOptions(
	token string,
	media CallLinkMedia,
	requestID string,
	opts CallLinkJoinOptions,
) (waBinary.Node, error) {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/voip/call_link.go#L60-L94
	if strings.TrimSpace(token) == "" {
		return waBinary.Node{}, fmt.Errorf("signaling: call-link token is required")
	}
	if err := validateCallLinkMedia(media); err != nil {
		return waBinary.Node{}, err
	}
	children := []waBinary.Node{audioOpus("16000")}
	if media == CallLinkMediaVideo {
		children = append(children, waBinary.Node{
			Tag: "video", Attrs: waBinary.Attrs{"dec": "H264", "device_orientation": "0"},
		})
	}
	children = append(children,
		waBinary.Node{Tag: "net", Attrs: waBinary.Attrs{"medium": "2"}},
		waBinary.Node{Tag: "capability", Attrs: waBinary.Attrs{"ver": "1"}, Content: append([]byte(nil), CapabilityOffer...)},
	)
	attrs := waBinary.Attrs{"token": token, "media": string(media)}
	if name := strings.TrimSpace(opts.PushName); name != "" {
		attrs["push_name"] = name
	}
	return buildCallServiceRequest(requestID, waBinary.Node{
		Tag: "link_join", Attrs: attrs, Content: children,
	})
}

func validateCallLinkMedia(media CallLinkMedia) error {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/voip/call_link.go#L12-L19
	if media != CallLinkMediaAudio && media != CallLinkMediaVideo {
		return fmt.Errorf("signaling: invalid call-link media %q", media)
	}
	return nil
}

func buildCallServiceRequest(requestID string, action waBinary.Node) (waBinary.Node, error) {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/voip/call_link.go#L21-L30
	if requestID == "" {
		return waBinary.Node{}, fmt.Errorf("signaling: call-link request ID is required")
	}
	return waBinary.Node{
		Tag: "call", Attrs: waBinary.Attrs{"to": types.NewJID("", "call"), "id": requestID},
		Content: []waBinary.Node{action},
	}, nil
}

// BuildWaitingRoomToggle changes approval requirements for an active link call.
func BuildWaitingRoomToggle(callID string, creator types.JID, enabled bool, requestID string) waBinary.Node {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/voip/call_link.go#L124-L143
	value := "0"
	if enabled {
		value = "1"
	}
	return buildWaitingRoomRequest("waiting_room_toggle", callID, creator, requestID, waBinary.Attrs{"enabled": value}, nil)
}

// BuildWaitingRoomHeartbeat keeps a pending link join alive.
func BuildWaitingRoomHeartbeat(callID string, creator types.JID, requestID string) waBinary.Node {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/voip/call_link.go#L145-L155
	return buildWaitingRoomRequest("heartbeat", callID, creator, requestID, waBinary.Attrs{"type": "waiting_room"}, nil)
}

// BuildWaitingRoomAdmit admits one pending user.
func BuildWaitingRoomAdmit(callID string, creator, user types.JID, requestID string) waBinary.Node {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/voip/call_link.go#L157-L171
	return buildWaitingRoomRequest("waiting_room_admit", callID, creator, requestID, nil,
		[]waBinary.Node{{Tag: "user", Attrs: waBinary.Attrs{"jid": user}}})
}

// BuildWaitingRoomAdmitMany admits multiple pending users in a single
// <waiting_room_admit> stanza with multiple <user jid="..."/> children.
//
// Source of truth: WhatsApp macOS native wa-voip serialize_waiting_room_admit.
func BuildWaitingRoomAdmitMany(callID string, creator types.JID, users []types.JID, requestID string) (waBinary.Node, error) {
	if callID == "" || creator.IsEmpty() || requestID == "" || len(users) == 0 {
		return waBinary.Node{}, fmt.Errorf("signaling: build waiting_room_admit: incomplete identity or empty users")
	}
	children := make([]waBinary.Node, 0, len(users))
	seen := make(map[types.JID]struct{}, len(users))
	for _, user := range users {
		user = user.ToNonAD()
		if user.IsEmpty() {
			continue
		}
		if _, dup := seen[user]; dup {
			continue
		}
		seen[user] = struct{}{}
		children = append(children, waBinary.Node{Tag: "user", Attrs: waBinary.Attrs{"jid": user}})
	}
	if len(children) == 0 {
		return waBinary.Node{}, fmt.Errorf("signaling: build waiting_room_admit: no valid user JIDs")
	}
	return buildWaitingRoomRequest("waiting_room_admit", callID, creator, requestID, nil, children), nil
}

// BuildWaitingRoomLeave leaves a call-link waiting room before admission:
// <call to="{callId}@call" id="..."><waiting_room_leave call-id="..." call-creator="..."/></call>
//
// Source of truth: WhatsApp macOS native wa-voip serialize_waiting_room_leave.
func BuildWaitingRoomLeave(callID string, creator types.JID, requestID string) (waBinary.Node, error) {
	if callID == "" || creator.IsEmpty() || requestID == "" {
		return waBinary.Node{}, fmt.Errorf("signaling: build waiting_room_leave: incomplete identity")
	}
	return buildWaitingRoomRequest("waiting_room_leave", callID, creator, requestID, nil, nil), nil
}

// BuildWaitingRoomDeny denies one pending user.
func BuildWaitingRoomDeny(callID string, creator, user types.JID, requestID string) waBinary.Node {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/voip/call_link.go#L173-L187
	return buildWaitingRoomRequest("waiting_room_deny", callID, creator, requestID, nil,
		[]waBinary.Node{{Tag: "user", Attrs: waBinary.Attrs{"jid": user}}})
}

func buildWaitingRoomRequest(
	tag, callID string,
	creator types.JID,
	requestID string,
	extraAttrs waBinary.Attrs,
	children []waBinary.Node,
) waBinary.Node {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/voip/call_link.go#L96-L122
	attrs := waBinary.Attrs{"call-id": callID, "call-creator": creator}
	for key, value := range extraAttrs {
		attrs[key] = value
	}
	return waBinary.Node{
		Tag: "call", Attrs: waBinary.Attrs{"to": types.NewJID(callID, "call"), "id": requestID},
		Content: []waBinary.Node{{Tag: tag, Attrs: attrs, Content: children}},
	}
}

// ParseCallLinkCreateAck parses a link_create ACK.
func ParseCallLinkCreateAck(node *waBinary.Node) (*CallLink, error) {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/voip/call_link.go#L230-L252
	child, err := validateCallLinkAck(node, "link_create")
	if err != nil {
		return nil, err
	}
	attrs := child.AttrGetter()
	media, err := parseCallLinkMedia(attrs.String("media"))
	if err != nil {
		return nil, err
	}
	link := &CallLink{Token: attrs.String("token"), Media: media}
	if err = attrs.Error(); err != nil {
		return nil, fmt.Errorf("signaling: parse link_create ACK: %w", err)
	}
	if link.Token == "" {
		return nil, fmt.Errorf("signaling: parse link_create ACK: missing token")
	}
	return link, nil
}

// ParseCallLinkQueryAck parses a link_query ACK.
func ParseCallLinkQueryAck(node *waBinary.Node) (*CallLinkPreview, error) {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/voip/call_link.go#L254-L285
	child, err := validateCallLinkAck(node, "link_query")
	if err != nil {
		return nil, err
	}
	attrs := child.AttrGetter()
	media, err := parseCallLinkMedia(attrs.String("media"))
	if err != nil {
		return nil, err
	}
	preview := &CallLinkPreview{
		Token: attrs.String("token"), Media: media, Creator: attrs.JID("link_creator"),
		CreatorPN: attrs.OptionalJIDOrEmpty("link_creator_pn"),
	}
	if err = attrs.Error(); err != nil {
		return nil, fmt.Errorf("signaling: parse link_query ACK: %w", err)
	}
	waitingRoom, ok := child.GetOptionalChildByTag("waiting_room")
	if !ok {
		return nil, fmt.Errorf("signaling: parse link_query ACK: missing waiting_room")
	}
	wrAttrs := waitingRoom.AttrGetter()
	preview.WaitingRoomEnabled = wrAttrs.OptionalString("enabled") == "1"
	preview.IsAdmin = wrAttrs.OptionalString("is_admin") == "1"
	return preview, nil
}

// ParseCallLinkJoinAck parses either direct admission or waiting-room state.
func ParseCallLinkJoinAck(node *waBinary.Node) (*CallLinkJoin, error) {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/voip/call_link.go#L332-L373
	if err := validateCallLinkAckEnvelope(node, "link_join"); err != nil {
		return nil, err
	}
	var result CallLinkJoin
	waitingNode, hasWaiting := node.GetOptionalChildByTag("waiting_room")
	if hasWaiting {
		waiting, err := parseWaitingRoomNode(&waitingNode)
		if err != nil {
			return nil, err
		}
		result.Token, result.Media = waiting.LinkToken, waiting.Media
		result.CallID, result.CallCreator = waiting.CallID, waiting.CallCreator
		result.WaitingRoomEnabled, result.IsAdmin = waiting.Enabled, waiting.IsAdmin
	}
	group, hasGroup, err := ParseInitialGroupCallAck(node)
	if err != nil {
		return nil, err
	}
	if hasGroup {
		result.Group = group
		if result.CallID == "" {
			result.CallID, result.CallCreator = group.CallID, group.CallCreator
			result.Media = CallLinkMedia(group.Media)
		} else if result.CallID != group.CallID || result.CallCreator != group.CallCreator {
			return nil, fmt.Errorf("signaling: parse link_join ACK: identity mismatch")
		}
	}
	if !hasWaiting && !hasGroup {
		return nil, fmt.Errorf("signaling: parse link_join ACK: missing group_info and waiting_room")
	}
	result.InWaitingRoom = hasWaiting && result.WaitingRoomEnabled && !hasGroup
	return &result, nil
}

// ParseWaitingRoomUpdate parses one authoritative waiting-room update action.
func ParseWaitingRoomUpdate(node *waBinary.Node) (*WaitingRoom, error) {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/voip/call_link.go#L375-L398
	if node == nil || node.Tag != "waiting_room_update" {
		return nil, fmt.Errorf("signaling: parse waiting room update: unexpected node")
	}
	attrs := node.AttrGetter()
	callID, creator := attrs.String("call-id"), attrs.JID("call-creator")
	if err := attrs.Error(); err != nil {
		return nil, fmt.Errorf("signaling: parse waiting room update identity: %w", err)
	}
	child, ok := node.GetOptionalChildByTag("waiting_room")
	if !ok {
		return nil, fmt.Errorf("signaling: parse waiting room update: missing waiting_room")
	}
	room, err := parseWaitingRoomNode(&child)
	if err != nil {
		return nil, err
	}
	if room.CallID != callID || room.CallCreator != creator {
		return nil, fmt.Errorf("signaling: parse waiting room update: identity mismatch")
	}
	return room, nil
}

// BuildWaitingRoomUpdateAck builds the typed ACK required by a waiting-room update.
func BuildWaitingRoomUpdateAck(node *waBinary.Node) (waBinary.Node, error) {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/voip/call_link.go#L400-L424
	if node == nil || node.Tag != "call" {
		return waBinary.Node{}, fmt.Errorf("signaling: build waiting room ACK: unexpected node")
	}
	children := node.GetChildren()
	if len(children) != 1 || children[0].Tag != "waiting_room_update" {
		return waBinary.Node{}, fmt.Errorf("signaling: build waiting room ACK: missing update")
	}
	attrs := node.AttrGetter()
	to, id := attrs.JID("from"), attrs.String("id")
	if err := attrs.Error(); err != nil {
		return waBinary.Node{}, fmt.Errorf("signaling: build waiting room ACK: %w", err)
	}
	return waBinary.Node{Tag: "ack", Attrs: waBinary.Attrs{
		"to": to, "id": id, "class": "call", "type": "waiting_room_update",
	}}, nil
}

func parseWaitingRoomNode(node *waBinary.Node) (*WaitingRoom, error) {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/voip/call_link.go#L287-L330
	if node == nil || node.Tag != "waiting_room" {
		return nil, fmt.Errorf("signaling: parse waiting room: unexpected node")
	}
	attrs := node.AttrGetter()
	media, err := parseCallLinkMedia(attrs.String("media"))
	if err != nil {
		return nil, err
	}
	room := &WaitingRoom{
		CallID: attrs.String("call-id"), CallCreator: attrs.JID("call-creator"),
		LinkToken: attrs.String("link-token"), Media: media,
		Enabled: attrs.OptionalString("enabled") == "1", IsAdmin: attrs.OptionalString("is_admin") == "1",
	}
	if raw := attrs.OptionalString("transaction-id"); raw != "" {
		value, parseErr := strconv.ParseUint(raw, 10, 32)
		if parseErr != nil {
			return nil, fmt.Errorf("signaling: parse waiting room transaction ID: %w", parseErr)
		}
		room.TransactionID = uint32(value)
	}
	if err = attrs.Error(); err != nil {
		return nil, fmt.Errorf("signaling: parse waiting room: %w", err)
	}
	for _, child := range node.GetChildren() {
		if child.Tag != "user" {
			continue
		}
		userAttrs := child.AttrGetter()
		user := WaitingRoomUser{
			JID: userAttrs.JID("jid"), PN: userAttrs.OptionalJIDOrEmpty("user_pn"),
			State:       userAttrs.String("state"),
			AccountKind: userAttrs.OptionalString("account_kind"), Name: participantName(userAttrs),
		}
		if err = userAttrs.Error(); err != nil {
			return nil, fmt.Errorf("signaling: parse waiting room user: %w", err)
		}
		room.Users = append(room.Users, user)
	}
	return room, nil
}

func validateCallLinkAckEnvelope(node *waBinary.Node, expectedType string) error {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/voip/call_link.go#L189-L205
	if node == nil {
		return fmt.Errorf("signaling: parse %s ACK: nil node", expectedType)
	}
	attrs := node.AttrGetter()
	if node.Tag != "ack" || attrs.String("class") != "call" || attrs.String("type") != expectedType {
		return fmt.Errorf("signaling: parse %s ACK: unexpected envelope", expectedType)
	}
	return nil
}

func validateCallLinkAck(node *waBinary.Node, expectedType string) (*waBinary.Node, error) {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/voip/call_link.go#L207-L216
	if err := validateCallLinkAckEnvelope(node, expectedType); err != nil {
		return nil, err
	}
	child, ok := node.GetOptionalChildByTag(expectedType)
	if !ok {
		return nil, fmt.Errorf("signaling: parse %s ACK: missing payload", expectedType)
	}
	return &child, nil
}

func parseCallLinkMedia(value string) (CallLinkMedia, error) {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/voip/call_link.go#L218-L224
	media := CallLinkMedia(value)
	if err := validateCallLinkMedia(media); err != nil {
		return "", err
	}
	return media, nil
}
