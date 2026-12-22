package signaling

import (
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"testing"

	waBinary "github.com/polymorfa/hypermeow/binary"
	"github.com/polymorfa/hypermeow/types"
)

func TestSilenceReasonsAndHelpers(t *testing.T) {
	all := []string{
		SilenceReasonScheduled,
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
		SilenceReasonWave,
	}
	for _, r := range all {
		if !IsKnownSilenceReason(r) {
			t.Fatalf("IsKnownSilenceReason(%q) = false, want true", r)
		}
	}
	if IsKnownSilenceReason("unknown") || IsKnownSilenceReason("") {
		t.Fatal("unexpected unknown silence reason accepted")
	}
	for _, r := range []string{SilenceReasonLightweight, SilenceReasonVCInit, SilenceReasonVCWave, SilenceReasonVCWaveAll, SilenceReasonWave} {
		if !IsVoiceChatSilenceReason(r) {
			t.Fatalf("IsVoiceChatSilenceReason(%q) = false, want true", r)
		}
	}
	if IsVoiceChatSilenceReason(SilenceReasonPrivacy) {
		t.Fatal("privacy should not be classified as voice chat")
	}
	for _, r := range []string{SilenceReasonVCWave, SilenceReasonVCWaveAll, SilenceReasonWave} {
		if !IsWaveSilenceReason(r) {
			t.Fatalf("IsWaveSilenceReason(%q) = false, want true", r)
		}
	}
	if IsWaveSilenceReason(SilenceReasonVCInit) {
		t.Fatal("vc_init should not be classified as wave")
	}
}

func TestComputePhashV1(t *testing.T) {
	a := types.JID{User: "200", Device: 2, Server: types.HiddenUserServer}
	b := types.NewJID("100", types.HiddenUserServer)
	c := types.NewJID("200", types.HiddenUserServer) // duplicate of a after ToNonAD

	got := ComputePhashV1([]types.JID{a, b, c})
	sum := sha1.Sum([]byte("100@lid200@lid"))
	want := "1:" + base64.StdEncoding.EncodeToString(sum[:6])
	if got != want {
		t.Fatalf("ComputePhashV1 = %q, want %q", got, want)
	}
	if ComputePhashV1(nil) != "" {
		t.Fatal("ComputePhashV1(nil) should be empty")
	}
}

func TestBuildInitialGroupOfferLightweight(t *testing.T) {
	creator := types.NewADJID("100", 0, 1)
	groupJID := types.NewJID("120363000000000001", types.GroupServer)
	peer := types.NewJID("200", types.HiddenUserServer)
	participants := []GroupCallParticipant{
		{JID: creator.ToNonAD(), Devices: []GroupCallDevice{{JID: creator, CapabilityVersion: 1, Capability: CapabilityOffer}}},
		{JID: peer, Devices: []GroupCallDevice{{JID: peer}}},
	}

	// Voice-only enforcement
	if _, err := BuildInitialGroupOffer(InitialGroupOfferParams{
		CallID: "VC-1", CallCreator: creator, GroupJID: groupJID,
		Participants: participants, Video: true, Lightweight: true,
	}); err == nil {
		t.Fatal("expected error for lightweight video offer")
	}

	// Requires group JID
	if _, err := BuildInitialGroupOffer(InitialGroupOfferParams{
		CallID: "VC-1", CallCreator: creator, Participants: participants, Lightweight: true,
	}); err == nil {
		t.Fatal("expected error for lightweight offer without group-jid")
	}

	// Valid lightweight with 1 remote target (2 total participants)
	node, err := BuildInitialGroupOffer(InitialGroupOfferParams{
		CallID: "VC-1", CallCreator: creator, GroupJID: groupJID,
		Participants: participants, Lightweight: true, Phash: "1:abcdefgh",
	})
	if err != nil {
		t.Fatalf("BuildInitialGroupOffer lightweight: %v", err)
	}
	offer := node.GetChildren()[0]
	if offer.AttrGetter().String("lightweight") != "1" {
		t.Fatalf("lightweight attr = %q, want 1", offer.AttrGetter().String("lightweight"))
	}
	if offer.AttrGetter().JID("group-jid") != groupJID {
		t.Fatalf("group-jid = %s, want %s", offer.AttrGetter().JID("group-jid"), groupJID)
	}
	if offer.AttrGetter().String("phash") != "1:abcdefgh" {
		t.Fatalf("phash = %q, want 1:abcdefgh", offer.AttrGetter().String("phash"))
	}
	if OfferHasVideo(&offer) {
		t.Fatal("lightweight offer must not include <video>")
	}

	// Phash-only lightweight offer (0 participants)
	phashNode, err := BuildInitialGroupOffer(InitialGroupOfferParams{
		CallID: "VC-2", CallCreator: creator, GroupJID: groupJID,
		Lightweight: true, Phash: "1:abcdefgh",
	})
	if err != nil {
		t.Fatalf("BuildInitialGroupOffer phash-only: %v", err)
	}
	phashOffer := phashNode.GetChildren()[0]
	if _, hasGroupInfo := phashOffer.GetOptionalChildByTag("group_info"); hasGroupInfo {
		t.Fatal("phash-only lightweight offer should omit empty <group_info>")
	}

	// 40-participant (33+) lightweight offer succeeds with no upper cap
	large := make([]GroupCallParticipant, 0, 40)
	large = append(large, GroupCallParticipant{JID: creator.ToNonAD(), Devices: []GroupCallDevice{{JID: creator}}})
	for i := 1; i < 40; i++ {
		jid := types.NewJID(fmt.Sprintf("%d", 1000+i), types.HiddenUserServer)
		large = append(large, GroupCallParticipant{JID: jid, Devices: []GroupCallDevice{{JID: jid}}})
	}
	if _, err := BuildInitialGroupOffer(InitialGroupOfferParams{
		CallID: "VC-40", CallCreator: creator, GroupJID: groupJID,
		Participants: large, Lightweight: true,
	}); err != nil {
		t.Fatalf("BuildInitialGroupOffer 40 participants: %v", err)
	}
}

func TestBuildGroupInviteOfferWaveAndVoiceOnly(t *testing.T) {
	creator := types.NewADJID("100", 0, 1)
	target := types.NewJID("200", types.HiddenUserServer)
	roster := []GroupCallParticipant{
		{JID: creator.ToNonAD(), State: "connected", Devices: []GroupCallDevice{{JID: creator}}},
	}

	if _, err := BuildGroupInviteOffer(GroupInviteOfferParams{
		CallID: "VC-1", To: target, CallCreator: creator,
		TargetDevices: []types.JID{target}, Participants: roster,
		Video: true, Lightweight: true, SilenceReason: SilenceReasonVCWave,
	}); err == nil {
		t.Fatal("expected error for lightweight video wave offer")
	}

	node, err := BuildGroupInviteOffer(GroupInviteOfferParams{
		CallID: "VC-1", To: target, CallCreator: creator,
		TargetDevices: []types.JID{target}, Participants: roster,
		Lightweight: true, SilenceReason: SilenceReasonVCWaveAll,
	})
	if err != nil {
		t.Fatalf("BuildGroupInviteOffer wave: %v", err)
	}
	offer := node.GetChildren()[0]
	meta := ParseOfferMetadata(&offer)
	if !meta.Lightweight || meta.SilenceReason != SilenceReasonVCWaveAll || meta.HasVideo {
		t.Fatalf("parsed wave metadata = %+v", meta)
	}
	if !OfferUsesAckInsteadOfReceipt(&offer) {
		t.Fatal("silenced wave offer must use ack instead of receipt")
	}
}

func TestParseGroupInviteSnapshotLightweightWithoutGroupInfo(t *testing.T) {
	creator := types.NewADJID("100", 0, 1)
	groupJID := types.NewJID("120363000000000001", types.GroupServer)
	offer := waBinary.Node{
		Tag: "offer",
		Attrs: waBinary.Attrs{
			"call-id": "VC-9", "call-creator": creator,
			"group-jid": groupJID, "lightweight": "1",
		},
		Content: []waBinary.Node{
			{Tag: "silence", Attrs: waBinary.Attrs{"reason": SilenceReasonVCInit}},
		},
	}
	update, ok, err := ParseGroupInviteSnapshot(&offer)
	if err != nil || !ok {
		t.Fatalf("ParseGroupInviteSnapshot = (%+v, %v, %v)", update, ok, err)
	}
	if !update.Lightweight || update.SilenceReason != SilenceReasonVCInit || update.GroupJID != groupJID {
		t.Fatalf("parsed lightweight update = %+v", update)
	}
}

func TestShouldAutoAckCallTag(t *testing.T) {
	noAutoAck := []string{"", "offer", "accept", "reject", "enc_rekey", "terminate"}
	for _, tag := range noAutoAck {
		if ShouldAutoAckCallTag(tag) {
			t.Fatalf("ShouldAutoAckCallTag(%q) = true, want false", tag)
		}
	}
	autoAck := []string{"mute_v2", "mute", "video", "group_update", "waiting_room_update", "user_action", "raise_hand", "screen_share", "reminder", "interruption", "flowcontrol", "ready", "relay_info_update", "switchable"}
	for _, tag := range autoAck {
		if !ShouldAutoAckCallTag(tag) {
			t.Fatalf("ShouldAutoAckCallTag(%q) = false, want true", tag)
		}
	}
}

func TestCallLinkWaitingRoomToggleAndCreateEditOptions(t *testing.T) {
	toggleNode, err := BuildCallLinkWaitingRoomToggle("TOKEN123", CallLinkMediaAudio, true, "REQ-1")
	if err != nil {
		t.Fatalf("BuildCallLinkWaitingRoomToggle: %v", err)
	}
	if toggleNode.Tag != "call" || toggleNode.AttrGetter().JID("to") != types.NewJID("", "call") {
		t.Fatalf("toggle envelope = %+v", toggleNode)
	}
	child := toggleNode.GetChildren()[0]
	if child.Tag != "waiting_room_toggle" ||
		child.AttrGetter().String("enabled") != "1" ||
		child.AttrGetter().String("link-token") != "TOKEN123" ||
		child.AttrGetter().String("media") != "audio" {
		t.Fatalf("toggle child = %+v", child)
	}

	ack := &waBinary.Node{
		Tag:   "ack",
		Attrs: waBinary.Attrs{"class": "call", "type": "waiting_room_toggle", "id": "REQ-1"},
		Content: []waBinary.Node{{
			Tag:   "waiting_room_toggle",
			Attrs: waBinary.Attrs{"link-token": "TOKEN123"},
		}},
	}
	tok, err := ParseCallLinkWaitingRoomToggleAck(ack)
	if err != nil || tok != "TOKEN123" {
		t.Fatalf("ParseCallLinkWaitingRoomToggleAck = (%q, %v)", tok, err)
	}

	nack := &waBinary.Node{
		Tag:   "ack",
		Attrs: waBinary.Attrs{"class": "call", "type": "waiting_room_toggle", "id": "REQ-1", "error": "403"},
	}
	if _, err := ParseCallLinkWaitingRoomToggleAck(nack); err == nil {
		t.Fatal("expected error for waiting_room_toggle nack")
	}

	createNode, err := BuildCallLinkCreateWithOptions(CallLinkMediaVideo, "REQ-2", CallLinkCreateOptions{
		WaitingRoomEnabled: true,
		EventStartTime:     1700000000,
	})
	if err != nil {
		t.Fatalf("BuildCallLinkCreateWithOptions: %v", err)
	}
	createChild := createNode.GetChildren()[0]
	if createChild.AttrGetter().String("waiting_room_enabled") != "1" {
		t.Fatalf("missing waiting_room_enabled=1: %+v", createChild)
	}
	ev, hasEvent := createChild.GetOptionalChildByTag("event")
	if !hasEvent || ev.AttrGetter().String("start_time") != "1700000000" {
		t.Fatalf("missing event start_time: %+v", createChild)
	}

	queryNode, err := BuildCallLinkQueryWithAction("TOKEN123", CallLinkMediaAudio, CallLinkQueryActionEdit, "REQ-3")
	if err != nil {
		t.Fatalf("BuildCallLinkQueryWithAction: %v", err)
	}
	if queryNode.GetChildren()[0].AttrGetter().String("action") != "link_edit" {
		t.Fatalf("query action = %q, want link_edit", queryNode.GetChildren()[0].AttrGetter().String("action"))
	}
}

func TestParseStandaloneRaiseHand(t *testing.T) {
	creator := types.NewADJID("100", 0, 1)
	node := &waBinary.Node{
		Tag: "raise_hand",
		Attrs: waBinary.Attrs{
			"call-id": "C1", "call-creator": creator, "raise-hand-state": "1",
		},
	}
	raised, err := ParseRaiseHand(node)
	if err != nil || !raised {
		t.Fatalf("ParseRaiseHand standalone = (%v, %v), want (true, nil)", raised, err)
	}
}
