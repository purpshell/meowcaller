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
	gi, hasGI := offer.GetOptionalChildByTag("group_info")
	if !hasGI || gi.AttrGetter().String("phash") != "1:abcdefgh" {
		t.Fatalf("group_info phash = %+v, want 1:abcdefgh", gi)
	}
	if offer.AttrGetter().OptionalString("phash") != "" {
		t.Fatalf("phash should be on <group_info>, not <offer>: %+v", offer)
	}
	if OfferHasVideo(&offer) {
		t.Fatal("lightweight offer must not include <video>")
	}

	// Phash-only lightweight offer (self-only in <group_info phash="1:..."/>)
	selfOnly := []GroupCallParticipant{
		{JID: creator.ToNonAD(), Devices: []GroupCallDevice{{JID: creator, CapabilityVersion: 1, Capability: CapabilityOffer}}},
	}
	phashNode, err := BuildInitialGroupOffer(InitialGroupOfferParams{
		CallID: "VC-2", CallCreator: creator, GroupJID: groupJID,
		Participants: selfOnly, Lightweight: true, Phash: "1:abcdefgh",
	})
	if err != nil {
		t.Fatalf("BuildInitialGroupOffer phash-only: %v", err)
	}
	phashOffer := phashNode.GetChildren()[0]
	phashGI, hasGroupInfo := phashOffer.GetOptionalChildByTag("group_info")
	if !hasGroupInfo || phashGI.AttrGetter().String("phash") != "1:abcdefgh" || len(phashGI.GetChildren()) != 1 {
		t.Fatalf("phash-only <group_info> = %+v, want self-only with phash", phashGI)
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

func TestNativeParityStanzas(t *testing.T) {
	creator := types.JID{User: "100", Device: 1, Server: types.HiddenUserServer}
	peerDev := types.JID{User: "200", Device: 2, Server: types.HiddenUserServer}
	peerUser := peerDev.ToNonAD()
	groupJID := types.NewJID("120363000000000099", types.GroupServer)

	// Wave All offer
	waveAll, err := BuildWaveAllOffer(WaveAllOfferParams{
		CallID:      "VC-ALL",
		CallCreator: creator,
		GroupJID:    groupJID,
		Phash:       "1:phashval",
		Participants: []GroupCallParticipant{
			{JID: creator.ToNonAD(), State: "connected", Devices: []GroupCallDevice{{JID: creator}}},
		},
	})
	if err != nil {
		t.Fatalf("BuildWaveAllOffer: %v", err)
	}
	if waveAll.AttrGetter().JID("to") != types.NewJID("VC-ALL", "call") {
		t.Fatalf("waveAll to = %s", waveAll.AttrGetter().JID("to"))
	}
	waveOffer := waveAll.GetChildren()[0]
	meta := ParseOfferMetadata(&waveOffer)
	if !meta.Lightweight || meta.GroupJID != groupJID || meta.Phash != "1:phashval" || meta.SilenceReason != SilenceReasonVCWaveAll || meta.HasVideo {
		t.Fatalf("waveAll meta = %+v", meta)
	}
	netNode, hasNet := waveOffer.GetOptionalChildByTag("net")
	if !hasNet || netNode.AttrGetter().String("medium") != "3" {
		t.Fatalf("waveAll net = %+v", netNode)
	}

	// Mute peer request
	muteReq, err := BuildMutePeerRequest("CALL-1", peerDev, creator, "REQ-M1")
	if err != nil {
		t.Fatalf("BuildMutePeerRequest: %v", err)
	}
	if muteReq.AttrGetter().JID("to") != peerDev || muteReq.AttrGetter().String("id") != "REQ-M1" {
		t.Fatalf("muteReq envelope = %+v", muteReq)
	}
	muteChild := muteReq.GetChildren()[0]
	if muteChild.Tag != "mute_v2" || muteChild.AttrGetter().String("request-state") != "1" || muteChild.AttrGetter().String("call-id") != "CALL-1" {
		t.Fatalf("muteReq child = %+v", muteChild)
	}

	// Remove user
	rmNode, err := BuildRemoveUser("CALL-1", creator, peerDev, "REQ-R1")
	if err != nil {
		t.Fatalf("BuildRemoveUser: %v", err)
	}
	if rmNode.AttrGetter().JID("to") != types.NewJID("CALL-1", "call") || rmNode.AttrGetter().String("id") != "REQ-R1" {
		t.Fatalf("remove_user envelope = %+v", rmNode)
	}
	rmChild := rmNode.GetChildren()[0]
	if rmChild.Tag != "remove_user" || rmChild.AttrGetter().JID("jid") != peerUser {
		t.Fatalf("remove_user child = %+v", rmChild)
	}

	// Cancel offer
	cancelNode, err := BuildCancelOffer("CALL-1", peerUser, creator, []types.JID{peerDev}, "REQ-C1")
	if err != nil {
		t.Fatalf("BuildCancelOffer: %v", err)
	}
	if cancelNode.AttrGetter().JID("to") != peerUser || cancelNode.AttrGetter().String("id") != "REQ-C1" {
		t.Fatalf("cancel_offer envelope = %+v", cancelNode)
	}
	cancelChild := cancelNode.GetChildren()[0]
	dest, hasDest := cancelChild.GetOptionalChildByTag("destination")
	if cancelChild.Tag != "cancel_offer" || !hasDest || len(dest.GetChildren()) != 1 || dest.GetChildren()[0].AttrGetter().JID("jid") != peerDev {
		t.Fatalf("cancel_offer child = %+v", cancelChild)
	}

	// Waiting room leave
	leaveNode, err := BuildWaitingRoomLeave("CALL-1", creator, "REQ-L1")
	if err != nil {
		t.Fatalf("BuildWaitingRoomLeave: %v", err)
	}
	if leaveNode.AttrGetter().JID("to") != types.NewJID("CALL-1", "call") || leaveNode.GetChildren()[0].Tag != "waiting_room_leave" {
		t.Fatalf("waiting_room_leave = %+v", leaveNode)
	}

	// Waiting room admit many (single stanza with multiple <user jid="..."/>)
	u2 := types.NewJID("300", types.HiddenUserServer)
	admitMany, err := BuildWaitingRoomAdmitMany("CALL-1", creator, []types.JID{peerUser, u2, peerUser}, "REQ-A1")
	if err != nil {
		t.Fatalf("BuildWaitingRoomAdmitMany: %v", err)
	}
	admitChild := admitMany.GetChildren()[0]
	if admitChild.Tag != "waiting_room_admit" || len(admitChild.GetChildren()) != 2 {
		t.Fatalf("admitMany child = %+v, want 2 deduplicated <user> children", admitChild)
	}

	// Call link edit
	editNode, err := BuildCallLinkEdit("TOK99", CallLinkMediaVideo, true, "REQ-E1")
	if err != nil {
		t.Fatalf("BuildCallLinkEdit: %v", err)
	}
	editChild := editNode.GetChildren()[0]
	if editNode.AttrGetter().JID("to") != types.NewJID("", "call") ||
		editChild.Tag != "link_edit" ||
		editChild.AttrGetter().String("token") != "TOK99" ||
		editChild.AttrGetter().String("media") != "video" ||
		editChild.AttrGetter().String("waiting_room_enabled") != "1" {
		t.Fatalf("link_edit = %+v", editNode)
	}
	editAck := &waBinary.Node{
		Tag:     "ack",
		Attrs:   waBinary.Attrs{"class": "call", "type": "link_edit", "id": "REQ-E1"},
		Content: []waBinary.Node{{Tag: "link_edit", Attrs: waBinary.Attrs{"token": "TOK99", "media": "video"}}},
	}
	edited, err := ParseCallLinkEditAck(editAck)
	if err != nil || edited.Token != "TOK99" || edited.Media != CallLinkMediaVideo {
		t.Fatalf("ParseCallLinkEditAck = (%+v, %v)", edited, err)
	}

	// Lobby enter & query stanzas + ACK parsing
	lobbyEnter, err := BuildLobby("VC-LOBBY", creator, false, "REQ-LB1")
	if err != nil {
		t.Fatalf("BuildLobby(enter): %v", err)
	}
	if lobbyEnter.AttrGetter().JID("to") != types.NewJID("VC-LOBBY", "call") || lobbyEnter.AttrGetter().String("id") != "REQ-LB1" {
		t.Fatalf("lobbyEnter envelope = %+v", lobbyEnter)
	}
	lbChild := lobbyEnter.GetChildren()[0]
	if lbChild.Tag != "lobby" || lbChild.AttrGetter().String("call-id") != "VC-LOBBY" || lbChild.AttrGetter().JID("call-creator") != creator || lbChild.AttrGetter().OptionalString("query") != "" {
		t.Fatalf("lobbyEnter child = %+v", lbChild)
	}
	lobbyQuery, err := BuildLobby("VC-LOBBY", creator, true, "REQ-LB2")
	if err != nil {
		t.Fatalf("BuildLobby(query): %v", err)
	}
	if lobbyQuery.GetChildren()[0].AttrGetter().String("query") != "1" {
		t.Fatalf("lobbyQuery missing query=1: %+v", lobbyQuery)
	}
	lobbyAck := &waBinary.Node{
		Tag:   "ack",
		Attrs: waBinary.Attrs{"class": "call", "type": "lobby", "id": "REQ-LB1"},
		Content: []waBinary.Node{{
			Tag: "group_info",
			Attrs: waBinary.Attrs{
				"call-id": "VC-LOBBY", "call-creator": creator,
				"group-jid": groupJID, "transaction-id": "4", "media": "audio",
			},
			Content: []waBinary.Node{{
				Tag:   "user",
				Attrs: waBinary.Attrs{"jid": creator.ToNonAD(), "state": "connected"},
				Content: []waBinary.Node{{
					Tag:   "device",
					Attrs: waBinary.Attrs{"jid": creator},
				}},
			}},
		}},
	}
	snap, ok, err := ParseLobbyAck(lobbyAck)
	if err != nil || !ok || snap == nil || snap.CallID != "VC-LOBBY" || snap.TransactionID != 4 || len(snap.Participants) != 1 {
		t.Fatalf("ParseLobbyAck = (%+v, %v, %v)", snap, ok, err)
	}
	lobbyErr := &waBinary.Node{
		Tag:   "ack",
		Attrs: waBinary.Attrs{"class": "call", "type": "lobby", "id": "REQ-LB1", "error": "403"},
	}
	if _, _, err := ParseLobbyAck(lobbyErr); err == nil {
		t.Fatal("expected error for lobby error ACK")
	}
}
