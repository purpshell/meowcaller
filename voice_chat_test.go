package meowcaller

import (
	"context"
	"fmt"
	"testing"

	"github.com/polymorfa/hypermeow"
	waBinary "github.com/polymorfa/hypermeow/binary"
	"github.com/polymorfa/hypermeow/store"
	"github.com/polymorfa/hypermeow/types"
	waLog "github.com/polymorfa/hypermeow/util/log"
	"github.com/polymorfa/libsignal-protocol-go/keys/prekey"
	"github.com/purpshell/meowcaller/signaling"
	"github.com/rs/zerolog"
)

func testVoiceChatClient(self types.JID) (*Client, *[]waBinary.Node) {
	wa := whatsmeow.NewClient(&store.Device{LID: self}, waLog.Noop)
	c := &Client{
		wa:  wa,
		log: zerolog.Nop(),
		ownGroupJIDs: func() []types.JID {
			return []types.JID{self}
		},
	}
	c.eng = newEngine(c)
	var sent []waBinary.Node
	c.eng.sendCallNode = func(_ context.Context, node waBinary.Node) error {
		sent = append(sent, node)
		return nil
	}
	return c, &sent
}

func TestStartVoiceChat33PlusGroupUsesPhashAndVoiceOnly(t *testing.T) {
	self := types.JID{User: "100", Device: 1, Server: types.HiddenUserServer}
	c, sent := testVoiceChatClient(self)
	groupJID := types.NewJID("120363000000000040", types.GroupServer)

	members := make([]types.GroupParticipant, 0, 40)
	members = append(members, types.GroupParticipant{JID: self.ToNonAD(), LID: self.ToNonAD()})
	for i := 1; i < 40; i++ {
		lid := types.NewJID(fmt.Sprintf("%d", 2000+i), types.HiddenUserServer)
		members = append(members, types.GroupParticipant{JID: lid, LID: lid})
	}
	c.getGroupInfo = func(_ context.Context, jid types.JID) (*types.GroupInfo, error) {
		return &types.GroupInfo{JID: jid, Participants: members}, nil
	}

	// Standard ringing group call still enforces the 31-remote cap.
	if _, err := c.GroupCallByID(context.Background(), groupJID.String()); err == nil {
		t.Fatal("expected standard 40-member GroupCallByID to fail cap check")
	}

	// Lightweight voice chat with video is rejected.
	if _, err := c.GroupCallByIDWithOptions(context.Background(), groupJID.String(), GroupCallOptions{
		Lightweight: true, Video: true,
	}); err == nil {
		t.Fatal("expected lightweight video GroupCallByIDWithOptions to fail")
	}

	// StartVoiceChat succeeds for 40-member (33+) group, voice-only with phash.
	call, err := c.StartVoiceChat(context.Background(), groupJID.String())
	if err != nil {
		t.Fatalf("StartVoiceChat(40-member group): %v", err)
	}
	if !call.IsLightweight() || call.GroupJID() != groupJID {
		t.Fatalf("call lightweight=%v groupJID=%s", call.IsLightweight(), call.GroupJID())
	}
	if len(*sent) != 1 {
		t.Fatalf("sent %d nodes, want 1", len(*sent))
	}
	offer := (*sent)[0].GetChildren()[0]
	meta := signaling.ParseOfferMetadata(&offer)
	if !meta.Lightweight || meta.GroupJID != groupJID || meta.Phash == "" || meta.HasVideo {
		t.Fatalf("voice chat offer metadata = %+v", meta)
	}

	// Voice-only enforcement on active lightweight Call.
	if err := call.StartVideo(); err == nil {
		t.Fatal("StartVideo must fail on lightweight voice chat")
	}
	if err := call.SetVideoEnabled(true); err == nil {
		t.Fatal("SetVideoEnabled(true) must fail on lightweight voice chat")
	}
	if err := call.StartScreenShare(nil); err == nil {
		t.Fatal("StartScreenShare must fail on lightweight voice chat")
	}
}

func TestIncomingSilencedVoiceChatOfferUsesTypedAckAndSkipsPreaccept(t *testing.T) {
	self := types.NewADJID("100", 0, 1)
	creator := types.NewADJID("200", 0, 2)
	groupJID := types.NewJID("120363000000000040", types.GroupServer)
	c, sent := testVoiceChatClient(self)

	var gated IncomingOffer
	c.offerGate = func(o IncomingOffer) bool {
		gated = o
		return true
	}
	var incoming *Call
	c.OnIncomingCall(func(call *Call) { incoming = call })

	rawOffer := &waBinary.Node{
		Tag: "call",
		Attrs: waBinary.Attrs{
			"from": creator,
			"id":   "STANZA-VC-1",
			"t":    "1700000000",
		},
		Content: []waBinary.Node{{
			Tag: "offer",
			Attrs: waBinary.Attrs{
				"call-id":      "VC-CALL-1",
				"call-creator": creator,
				"group-jid":    groupJID,
				"lightweight":  "1",
			},
			Content: []waBinary.Node{
				{Tag: "silence", Attrs: waBinary.Attrs{"reason": signaling.SilenceReasonVCInit}},
			},
		}},
	}

	if !c.eng.onCallRaw(rawOffer) {
		t.Fatal("silenced offer should be handled by onCallRaw")
	}
	if len(*sent) != 1 {
		t.Fatalf("sent %d stanzas (want only typed ack, no preaccept): %+v", len(*sent), *sent)
	}
	ack := (*sent)[0]
	if ack.Tag != "ack" || ack.AttrGetter().String("class") != "call" || ack.AttrGetter().String("type") != "offer" {
		t.Fatalf("ack = %+v, want typed call offer ack", ack)
	}
	if !gated.Lightweight || gated.SilenceReason != signaling.SilenceReasonVCInit || gated.GroupJID != groupJID {
		t.Fatalf("gated IncomingOffer = %+v", gated)
	}
	if incoming == nil || !incoming.IsLightweight() || incoming.SilenceReason() != signaling.SilenceReasonVCInit || incoming.GroupJID() != groupJID {
		t.Fatalf("incoming call = %+v", incoming)
	}

	// Wave arriving for the already-tracked voice chat triggers OnWave instead of replacing the call.
	var waved WaveEvent
	incoming.OnWave(func(ev WaveEvent) { waved = ev })
	waveOffer := &waBinary.Node{
		Tag:   "call",
		Attrs: waBinary.Attrs{"from": creator, "id": "STANZA-WAVE-1"},
		Content: []waBinary.Node{{
			Tag: "offer",
			Attrs: waBinary.Attrs{
				"call-id":      "VC-CALL-1",
				"call-creator": creator,
				"group-jid":    groupJID,
				"lightweight":  "1",
			},
			Content: []waBinary.Node{
				{Tag: "silence", Attrs: waBinary.Attrs{"reason": signaling.SilenceReasonVCWave}},
			},
		}},
	}
	if !c.eng.onCallRaw(waveOffer) {
		t.Fatal("wave offer should be handled by onCallRaw")
	}
	if waved.CallID != "VC-CALL-1" || waved.Reason != signaling.SilenceReasonVCWave || waved.Sender != creator.ToNonAD() {
		t.Fatalf("waved event = %+v", waved)
	}

	// JoinOngoingVoiceChat on already-ringing call answers it audio-only.
	joined, err := c.JoinOngoingVoiceChat(context.Background(), JoinVoiceChatParams{
		CallID:      "VC-CALL-1",
		CallCreator: creator.String(),
		GroupJID:    groupJID.String(),
	})
	if err != nil {
		t.Fatalf("JoinOngoingVoiceChat(ringing): %v", err)
	}
	if joined != incoming {
		t.Fatal("expected JoinOngoingVoiceChat to return existing ringing Call")
	}
	last := (*sent)[len(*sent)-1]
	accept := last.GetChildren()[0]
	if accept.Tag != "accept" || signaling.OfferHasVideo(&accept) {
		t.Fatalf("accept stanza = %+v, want audio-only accept", last)
	}
}

func TestJoinOngoingVoiceChatDirectAndAutoAck(t *testing.T) {
	self := types.NewADJID("100", 0, 1)
	creator := types.NewADJID("200", 0, 2)
	groupJID := types.NewJID("120363000000000040", types.GroupServer)
	c, sent := testVoiceChatClient(self)

	call, err := c.JoinOngoingVoiceChat(context.Background(), JoinVoiceChatParams{
		CallID:      "VC-ONGOING",
		CallCreator: creator.String(),
		GroupJID:    groupJID.String(),
		Phash:       "1:abc12345",
	})
	if err != nil {
		t.Fatalf("JoinOngoingVoiceChat(ongoing): %v", err)
	}
	if !call.IsLightweight() || call.State() != CallPhaseConnecting {
		t.Fatalf("ongoing join call lightweight=%v phase=%v", call.IsLightweight(), call.State())
	}
	accept := (*sent)[0].GetChildren()[0]
	if accept.Tag != "accept" || accept.AttrGetter().String("lightweight") != "1" || accept.AttrGetter().String("phash") != "1:abc12345" {
		t.Fatalf("ongoing voice chat accept = %+v", accept)
	}

	// Auto-ack check for mute_v2 and reminder tags.
	var mutedObserved bool
	call.OnMuteState(func(m bool) { mutedObserved = m })
	muteNode := &waBinary.Node{
		Tag:   "call",
		Attrs: waBinary.Attrs{"from": creator, "id": "MUTE-1"},
		Content: []waBinary.Node{{
			Tag:   "mute_v2",
			Attrs: waBinary.Attrs{"call-id": "VC-ONGOING", "call-creator": creator, "mute-state": "1"},
		}},
	}
	if !c.eng.onCallRaw(muteNode) {
		t.Fatal("mute_v2 should be auto-acked and handled by onCallRaw")
	}
	if !mutedObserved {
		t.Fatal("mute_v2 callback did not fire")
	}
	muteAck := (*sent)[len(*sent)-1]
	if muteAck.Tag != "ack" || muteAck.AttrGetter().String("type") != "mute_v2" {
		t.Fatalf("mute_v2 ack = %+v", muteAck)
	}

	reminderNode := &waBinary.Node{
		Tag:     "call",
		Attrs:   waBinary.Attrs{"from": types.NewJID("VC-ONGOING", "call"), "id": "REM-1"},
		Content: []waBinary.Node{{Tag: "reminder", Attrs: waBinary.Attrs{"call-id": "VC-ONGOING"}}},
	}
	if !c.eng.onCallRaw(reminderNode) {
		t.Fatal("reminder should be auto-acked by onCallRaw")
	}
	remAck := (*sent)[len(*sent)-1]
	if remAck.Tag != "ack" || remAck.AttrGetter().String("type") != "reminder" {
		t.Fatalf("reminder ack = %+v", remAck)
	}
}

func TestAdmitAllParticipantsAndCallLinkWaitingRoomToggle(t *testing.T) {
	self := types.NewADJID("100", 0, 1)
	creator := self
	u1 := types.NewJID("201", types.HiddenUserServer)
	u2 := types.NewJID("202", types.HiddenUserServer)
	u3 := types.NewJID("203", types.HiddenUserServer)
	c, _ := testVoiceChatClient(self)

	var requests []waBinary.Node
	c.eng.requestCallNode = func(_ context.Context, node waBinary.Node, id string) (*waBinary.Node, error) {
		requests = append(requests, node)
		child := node.GetChildren()[0]
		if child.Tag == "waiting_room_toggle" && node.AttrGetter().JID("to") == types.NewJID("", "call") {
			return &waBinary.Node{
				Tag:   "ack",
				Attrs: waBinary.Attrs{"class": "call", "type": "waiting_room_toggle", "id": id, "from": types.NewJID("", "call")},
				Content: []waBinary.Node{{
					Tag:   "waiting_room_toggle",
					Attrs: waBinary.Attrs{"link-token": child.AttrGetter().String("link-token")},
				}},
			}, nil
		}
		return &waBinary.Node{
			Tag:   "ack",
			Attrs: waBinary.Attrs{"class": "call", "type": child.Tag, "id": id, "from": node.AttrGetter().JID("to")},
		}, nil
	}

	// Pre-call call-link waiting room toggle
	if err := c.SetCallLinkApprovalRequired(context.Background(), "https://call.whatsapp.com/voice/LINKTOK", CallLinkOptions{}, true); err != nil {
		t.Fatalf("SetCallLinkApprovalRequired: %v", err)
	}
	if len(requests) != 1 || requests[0].GetChildren()[0].Tag != "waiting_room_toggle" {
		t.Fatalf("toggle requests = %+v", requests)
	}

	// AdmitAllParticipants admits pending users (u1, u2) and skips already admitted u3.
	call := &Call{eng: c.eng, id: "CALL-WR", phase: CallPhaseActive}
	call.setWaitingRoomState(WaitingRoomState{
		Enabled: true, IsAdmin: true, TransactionID: 1,
		Users: []WaitingRoomUser{
			{JID: u1, State: "waiting_room_joined"},
			{JID: u2, State: "waiting_room_joined"},
			{JID: u3, State: "admitted"},
		},
	})
	c.eng.mu.Lock()
	m := c.eng.entry("CALL-WR")
	m.call = call
	m.creator = creator
	m.group = true
	c.eng.mu.Unlock()

	if err := call.AdmitAllParticipants(context.Background()); err != nil {
		t.Fatalf("AdmitAllParticipants: %v", err)
	}
	if len(requests) != 3 {
		t.Fatalf("total requests = %d, want 3 (1 toggle + 2 admits)", len(requests))
	}
	for _, req := range requests[1:] {
		if req.GetChildren()[0].Tag != "waiting_room_admit" {
			t.Fatalf("unexpected admit tag: %+v", req)
		}
	}
}

type waveTestRelay struct {
	devices map[types.JID][]types.JID
}

func (waveTestRelay) SendNode(context.Context, []byte) error { return nil }
func (waveTestRelay) DecryptDM(context.Context, *waBinary.Node, types.JID, bool) ([]byte, *[32]byte, error) {
	return nil, nil, nil
}
func (waveTestRelay) EncryptForDevice(context.Context, []byte, types.JID, *prekey.Bundle, waBinary.Attrs) (*waBinary.Node, bool, error) {
	return nil, false, nil
}
func (waveTestRelay) FetchPreKeys(context.Context, []types.JID) (map[types.JID]*prekey.Bundle, error) {
	return nil, nil
}
func (r waveTestRelay) GetUserDevices(_ context.Context, jids []types.JID) ([]types.JID, error) {
	var out []types.JID
	for _, j := range jids {
		if devs, ok := r.devices[j.ToNonAD()]; ok {
			out = append(out, devs...)
		} else {
			out = append(out, j.ToNonAD())
		}
	}
	return out, nil
}
func (waveTestRelay) GetUserInfo(context.Context, []types.JID) (map[types.JID]types.UserInfo, error) {
	return nil, nil
}
func (waveTestRelay) ResolveLID(_ context.Context, jid types.JID) (types.JID, error) {
	return jid.ToNonAD(), nil
}
func (waveTestRelay) GetPrivacyToken(context.Context, types.JID) (*store.PrivacyToken, error) {
	return nil, nil
}

func TestWaveParticipantAndWaveAll(t *testing.T) {
	self := types.NewADJID("100", 0, 1)
	peerConnected := types.NewADJID("200", 0, 2)
	peerPending1 := types.NewJID("300", types.HiddenUserServer)
	peerPending2 := types.NewJID("400", types.HiddenUserServer)

	relay := waveTestRelay{
		devices: map[types.JID][]types.JID{
			peerPending1: {types.NewADJID("300", 0, 3)},
			peerPending2: {types.NewADJID("400", 0, 4)},
		},
	}
	wa := whatsmeow.NewShadowClient(&store.Device{LID: self}, relay, waLog.Noop)
	c := &Client{wa: wa, log: zerolog.Nop()}
	c.eng = newEngine(c)
	var sent []waBinary.Node
	c.eng.sendCallNode = func(_ context.Context, node waBinary.Node) error {
		sent = append(sent, node)
		return nil
	}

	call := &Call{eng: c.eng, id: "VC-WAVE", phase: CallPhaseActive, lightweight: true}
	c.eng.mu.Lock()
	m := c.eng.entry("VC-WAVE")
	m.call = call
	m.creator = self
	m.group = true
	m.lightweight = true
	m.groupUpdate = &groupCallUpdate{
		CallID: "VC-WAVE", CallCreator: self, TransactionID: 2,
		Participants: []groupCallParticipant{
			{JID: self.ToNonAD(), State: "connected", Devices: []groupCallDevice{{JID: self, CapabilityVersion: 1, Capability: signaling.CapabilityOffer}}},
			{JID: peerConnected.ToNonAD(), State: "connected", Devices: []groupCallDevice{{JID: peerConnected}}},
			{JID: peerPending1, State: "invited", Devices: []groupCallDevice{{JID: peerPending1}}},
			{JID: peerPending2, State: "ringing", Devices: []groupCallDevice{{JID: peerPending2}}},
		},
	}
	c.eng.mu.Unlock()

	if err := call.WaveParticipant(context.Background(), peerPending1.String()); err != nil {
		t.Fatalf("WaveParticipant: %v", err)
	}
	if len(sent) != 1 {
		t.Fatalf("WaveParticipant sent %d nodes, want 1", len(sent))
	}
	wOffer := sent[0].GetChildren()[0]
	wMeta := signaling.ParseOfferMetadata(&wOffer)
	if !wMeta.Lightweight || wMeta.SilenceReason != signaling.SilenceReasonVCWave || wMeta.HasVideo {
		t.Fatalf("WaveParticipant offer meta = %+v", wMeta)
	}

	// Connected participant cannot be waved.
	if err := call.WaveParticipant(context.Background(), peerConnected.ToNonAD().String()); err == nil {
		t.Fatal("expected error waving already-connected participant")
	}

	// WaveAll waves both non-connected participants (peerPending1 + peerPending2) with vc_wave_all.
	sent = nil
	if err := call.WaveAll(context.Background()); err != nil {
		t.Fatalf("WaveAll: %v", err)
	}
	if len(sent) != 2 {
		t.Fatalf("WaveAll sent %d nodes, want 2", len(sent))
	}
	for i, node := range sent {
		offer := node.GetChildren()[0]
		meta := signaling.ParseOfferMetadata(&offer)
		if !meta.Lightweight || meta.SilenceReason != signaling.SilenceReasonVCWaveAll || meta.HasVideo {
			t.Fatalf("WaveAll[%d] offer meta = %+v", i, meta)
		}
	}
}
