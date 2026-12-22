package meowcaller

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	waBinary "github.com/polymorfa/hypermeow/binary"
	"github.com/polymorfa/hypermeow/types"
	"github.com/purpshell/meowcaller/signaling"
)

func (e *engine) placeGroupCall(
	ctx context.Context,
	targets []string,
	opts GroupCallOptions,
) (*Call, error) {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/7cb6045001dafd2514f53e85cd8c3e419c13adbe/datasheets/voip-initial-group-call.md#L63-L101
	if err := e.requireRawCallAdapter(); err != nil {
		return nil, err
	}
	if opts.Lightweight && opts.Video {
		return nil, errors.New("meowcaller: lightweight voice chat calls are audio-only")
	}
	self := e.c.wa.Store.GetLID()
	if self.IsEmpty() {
		return nil, errors.New("meowcaller: no own LID on this session")
	}
	groupJID, err := parseOptionalGroupJID(opts.GroupJID)
	if err != nil {
		return nil, err
	}
	if opts.Lightweight && groupJID.IsEmpty() {
		return nil, errors.New("meowcaller: lightweight voice chat requires a group JID")
	}
	phash := strings.TrimSpace(opts.Phash)
	var selected []types.JID
	var participants []signaling.GroupCallParticipant
	if opts.Lightweight && opts.PhashOnly {
		if phash == "" {
			return nil, errors.New("meowcaller: phash-only voice chat requires a phash")
		}
		participants = []signaling.GroupCallParticipant{{
			JID: self.ToNonAD(),
			Devices: []signaling.GroupCallDevice{{
				JID:               self,
				CapabilityVersion: 1,
				Capability:        append([]byte(nil), signaling.CapabilityOffer...),
			}},
		}}
	} else {
		selected, err = e.resolveGroupTargets(ctx, targets, self, opts.Lightweight)
		if err != nil {
			return nil, err
		}
		if opts.Lightweight && phash == "" {
			allLIDs := append([]types.JID{self.ToNonAD()}, selected...)
			phash = signaling.ComputePhashV1(allLIDs)
		}
		participants, err = e.discoverGroupParticipants(ctx, append([]types.JID{self.ToNonAD()}, selected...))
		if err != nil {
			return nil, err
		}
	}
	callID := newCallID()
	node, err := signaling.BuildInitialGroupOffer(signaling.InitialGroupOfferParams{
		CallID: callID, CallCreator: self, GroupJID: groupJID,
		Participants: participants, Video: opts.Video,
		Lightweight: opts.Lightweight, Phash: phash,
	})
	if err != nil {
		return nil, err
	}
	node.Attrs["id"] = e.nextCallNodeID()
	peer := groupJID
	if len(selected) > 0 {
		peer = selected[0]
	}
	call := &Call{
		eng: e, id: callID, peer: peer, phase: CallPhaseCalling,
		groupState: selectedGroupCallState(selected),
		lightweight: opts.Lightweight, groupJID: groupJID,
	}
	e.mu.Lock()
	m := e.entry(callID)
	m.call = call
	m.selfLID = self.String()
	m.peerLID = peer.String()
	m.creator = self
	m.from = types.NewJID(callID, "call")
	m.direction = CallDirectionOutgoing
	m.group = true
	m.lightweight = opts.Lightweight
	m.groupJID = groupJID
	m.phash = phash
	m.localVideo = opts.Video
	m.remoteVideo = opts.Video
	m.inviteSelfDevice = groupCallDevice{
		JID: self, CapabilityVersion: 1,
		Capability: append([]byte(nil), signaling.CapabilityOffer...),
	}
	e.mu.Unlock()
	if err = e.transmitCallNode(ctx, node); err != nil {
		e.finishCall(callID, "offer_failed")
		return nil, fmt.Errorf("meowcaller: send group offer: %w", err)
	}
	e.c.log.Info().
		Str("call_id", callID).
		Int("target_count", len(selected)).
		Bool("video", opts.Video).
		Bool("lightweight", opts.Lightweight).
		Msg("group offer sent")
	return call, nil
}

func (e *engine) queryVoiceChatLobby(ctx context.Context, callID, callCreator string) (*GroupCallState, error) {
	// Source of truth: WhatsApp.app ARM64 native wa-voip make_and_send_lobby_query / handle_lobby_ack.
	if err := e.requireRawCallAdapter(); err != nil {
		return nil, err
	}
	callID = strings.TrimSpace(callID)
	if callID == "" {
		return nil, errors.New("meowcaller: voice chat call ID is required")
	}
	creator, err := types.ParseJID(strings.TrimSpace(callCreator))
	if err != nil || creator.IsEmpty() {
		return nil, errors.New("meowcaller: invalid voice chat call creator")
	}
	requestID := e.nextCallNodeID()
	node, err := signaling.BuildLobby(callID, creator, true, requestID)
	if err != nil {
		return nil, err
	}
	response, err := e.requestCall(ctx, node, requestID)
	if err != nil {
		return nil, fmt.Errorf("meowcaller: query voice chat lobby: %w", err)
	}
	snapshot, ok, err := signaling.ParseLobbyAck(response)
	if err != nil {
		return nil, fmt.Errorf("meowcaller: query voice chat lobby: %w", err)
	}
	if !ok || snapshot == nil {
		return nil, nil
	}
	state := groupCallStateFromUpdate(groupCallUpdateFromSignaling(*snapshot))
	return &state, nil
}

func (e *engine) joinVoiceChat(ctx context.Context, params JoinVoiceChatParams) (*Call, error) {
	// Source of truth: WhatsApp.app ARM64 native wa-voip make_and_send_lobby_msg / handle_lobby_ack
	// and whatsapp-rust facade.rs join_voice_chat_direct (<lobby/> -> <group_info> -> <preaccept> -> <accept>).
	if err := e.requireRawCallAdapter(); err != nil {
		return nil, err
	}
	callID := strings.TrimSpace(params.CallID)
	if callID == "" {
		return nil, errors.New("meowcaller: voice chat call ID is required")
	}
	if existing := e.lookup(callID); existing != nil && existing.call != nil && existing.call.State() == CallPhaseRinging {
		if err := existing.call.Answer(); err != nil {
			return nil, err
		}
		return existing.call, nil
	}
	self := e.c.wa.Store.GetLID()
	if self.IsEmpty() {
		return nil, errors.New("meowcaller: no own LID on this session")
	}
	rawCreator := strings.TrimSpace(params.CallCreator)
	if rawCreator == "" {
		return nil, errors.New("meowcaller: voice chat call creator is required")
	}
	creator, err := types.ParseJID(rawCreator)
	if err != nil || creator.IsEmpty() {
		return nil, errors.New("meowcaller: invalid voice chat call creator")
	}
	groupJID, err := parseOptionalGroupJID(params.GroupJID)
	if err != nil {
		return nil, err
	}
	requestID := e.nextCallNodeID()
	lobbyNode, err := signaling.BuildLobby(callID, creator, false, requestID)
	if err != nil {
		return nil, err
	}
	response, err := e.requestCall(ctx, lobbyNode, requestID)
	if err != nil {
		return nil, fmt.Errorf("meowcaller: join voice chat lobby: %w", err)
	}
	snapshot, ok, err := signaling.ParseLobbyAck(response)
	if err != nil {
		return nil, fmt.Errorf("meowcaller: join voice chat lobby: %w", err)
	}
	if !ok || snapshot == nil {
		return nil, errors.New("meowcaller: lobby ACK contained no group snapshot")
	}
	if groupJID.IsEmpty() && !snapshot.GroupJID.IsEmpty() {
		groupJID = snapshot.GroupJID
	}
	call := &Call{
		eng: e, id: callID, peer: creator, phase: CallPhaseConnecting,
		lightweight: true, groupJID: groupJID,
	}
	e.mu.Lock()
	delete(e.announcedVoiceChats, callID)
	m := e.entry(callID)
	m.call = call
	m.selfLID = self.String()
	m.peerLID = creator.String()
	m.creator = creator
	m.from = types.NewJID(callID, "call")
	m.direction = CallDirectionIncoming
	m.group = true
	m.lightweight = true
	m.groupJID = groupJID
	m.phash = strings.TrimSpace(params.Phash)
	m.localVideo = false
	m.remoteVideo = false
	m.inviteSelfDevice = groupCallDevice{
		JID: self, CapabilityVersion: 1,
		Capability: append([]byte(nil), signaling.CapabilityOffer...),
	}
	e.mu.Unlock()
	e.applyGroupUpdate(groupCallUpdateFromSignaling(*snapshot))

	preaccept, err := signaling.BuildActiveGroupPreaccept(callID, creator, e.nextCallNodeID(), false)
	if err != nil {
		e.finishCall(callID, "join_failed")
		return nil, fmt.Errorf("meowcaller: join voice chat preaccept: %w", err)
	}
	if err = e.transmitCallNode(ctx, preaccept); err != nil {
		e.finishCall(callID, "join_failed")
		return nil, fmt.Errorf("meowcaller: join voice chat preaccept: %w", err)
	}
	accept, err := signaling.BuildActiveGroupAccept(callID, creator, e.nextCallNodeID(), false)
	if err != nil {
		e.finishCall(callID, "join_failed")
		return nil, fmt.Errorf("meowcaller: join voice chat accept: %w", err)
	}
	if err = e.transmitCallNode(ctx, accept); err != nil {
		e.finishCall(callID, "join_failed")
		return nil, fmt.Errorf("meowcaller: join voice chat accept: %w", err)
	}
	return call, nil
}

func (e *engine) inviteParticipant(ctx context.Context, callID, target string) error {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/25eda415afb0f926112ca375c5892b95b4bd6f60/datasheets/voip-group-invite-offer.md#L81-L106
	if err := e.requireRawCallAdapter(); err != nil {
		return err
	}
	targetLID, err := resolvePeerLID(ctx, e.c.wa, target)
	if err != nil {
		return err
	}
	targetLID = targetLID.ToNonAD()
	self := e.c.wa.Store.GetLID()
	if targetLID == self.ToNonAD() {
		return errors.New("meowcaller: cannot add this client to its own call")
	}
	creator, participants, video, err := e.groupInviteRoster(callID)
	if err != nil {
		return err
	}
	for _, participant := range participants {
		if participant.JID.ToNonAD() == targetLID {
			return errors.New("meowcaller: participant is already in the call roster")
		}
	}
	targetDevices, err := e.discoverTargetDevices(ctx, targetLID)
	if err != nil {
		return err
	}
	node, err := signaling.BuildGroupInviteOffer(signaling.GroupInviteOfferParams{
		CallID: callID, To: targetLID, CallCreator: creator,
		TargetDevices: targetDevices, Participants: participants, Video: video,
	})
	if err != nil {
		return err
	}
	node.Attrs["id"] = e.nextCallNodeID()
	if err = e.transmitCallNode(ctx, node); err != nil {
		return fmt.Errorf("meowcaller: add participant: %w", err)
	}
	return nil
}

func (e *engine) ringParticipant(ctx context.Context, callID, target string) error {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/25eda415afb0f926112ca375c5892b95b4bd6f60/datasheets/voip-group-invite-offer.md#L81-L106
	if err := e.requireRawCallAdapter(); err != nil {
		return err
	}
	targetLID, err := resolvePeerLID(ctx, e.c.wa, target)
	if err != nil {
		return err
	}
	targetLID = targetLID.ToNonAD()
	creator, participants, video, err := e.groupInviteRoster(callID)
	if err != nil {
		return err
	}
	found := false
	connected := make([]signaling.GroupCallParticipant, 0, len(participants))
	for _, participant := range participants {
		if participant.JID.ToNonAD() != targetLID {
			if participant.State == "connected" {
				connected = append(connected, participant)
			}
			continue
		}
		if participant.State == "connected" {
			return errors.New("meowcaller: participant is already connected")
		}
		found = true
	}
	if !found {
		return errors.New("meowcaller: participant is not in the call roster")
	}
	if len(connected) == 0 {
		return errors.New("meowcaller: group call has no connected participant roster")
	}
	targetDevices, err := e.discoverTargetDevices(ctx, targetLID)
	if err != nil {
		return err
	}
	node, err := signaling.BuildGroupInviteOffer(signaling.GroupInviteOfferParams{
		CallID: callID, To: targetLID, CallCreator: creator,
		TargetDevices: targetDevices, Participants: connected, Video: video,
	})
	if err != nil {
		return err
	}
	node.Attrs["id"] = e.nextCallNodeID()
	if err = e.transmitCallNode(ctx, node); err != nil {
		return fmt.Errorf("meowcaller: ring participant: %w", err)
	}
	return nil
}

func (e *engine) waveParticipant(ctx context.Context, callID, target string) error {
	return e.sendWaveToTarget(ctx, callID, target, signaling.SilenceReasonVCWave)
}

func (e *engine) waveAll(ctx context.Context, callID string) error {
	// Source of truth: WhatsApp macOS native wa-voip in_call_actions.cc
	// (wa_call_wave_internal -> make_and_send_offer with silence_reason = 8).
	if err := e.requireRawCallAdapter(); err != nil {
		return err
	}
	creator, groupJID, phash, connected, err := e.waveRoster(callID)
	if err != nil {
		return err
	}
	node, err := signaling.BuildWaveAllOffer(signaling.WaveAllOfferParams{
		CallID:       callID,
		CallCreator:  creator,
		GroupJID:     groupJID,
		Phash:        phash,
		Participants: connected,
	})
	if err != nil {
		return err
	}
	node.Attrs["id"] = e.nextCallNodeID()
	if err = e.transmitCallNode(ctx, node); err != nil {
		return fmt.Errorf("meowcaller: wave all: %w", err)
	}
	return nil
}

func (e *engine) sendWaveToTarget(ctx context.Context, callID, target, silenceReason string) error {
	if err := e.requireRawCallAdapter(); err != nil {
		return err
	}
	targetLID, err := resolvePeerLID(ctx, e.c.wa, target)
	if err != nil {
		return err
	}
	targetLID = targetLID.ToNonAD()
	self := e.c.wa.Store.GetLID()
	if targetLID == self.ToNonAD() {
		return errors.New("meowcaller: cannot wave at this client")
	}
	creator, _, _, connected, err := e.waveRoster(callID)
	if err != nil {
		return err
	}
	for _, participant := range connected {
		if participant.JID.ToNonAD() == targetLID {
			return errors.New("meowcaller: participant is already connected")
		}
	}
	targetDevices, err := e.discoverTargetDevices(ctx, targetLID)
	if err != nil {
		return err
	}
	node, err := signaling.BuildGroupInviteOffer(signaling.GroupInviteOfferParams{
		CallID:        callID,
		To:            targetLID,
		CallCreator:   creator,
		TargetDevices: targetDevices,
		Participants:  connected,
		Video:         false,
		Lightweight:   true,
		SilenceReason: silenceReason,
	})
	if err != nil {
		return err
	}
	node.Attrs["id"] = e.nextCallNodeID()
	if err = e.transmitCallNode(ctx, node); err != nil {
		return fmt.Errorf("meowcaller: wave participant: %w", err)
	}
	return nil
}

func (e *engine) waveRoster(
	callID string,
) (types.JID, types.JID, string, []signaling.GroupCallParticipant, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	m := e.calls[callID]
	if m == nil || m.call == nil || m.call.State() == CallPhaseEnded {
		return types.EmptyJID, types.EmptyJID, "", nil, errors.New("meowcaller: call is not active")
	}
	if m.creator.IsEmpty() {
		return types.EmptyJID, types.EmptyJID, "", nil, errors.New("meowcaller: call creator is unavailable")
	}
	var connected []signaling.GroupCallParticipant
	if m.groupUpdate != nil {
		for _, participant := range signalingParticipantsFromUpdate(*m.groupUpdate) {
			if participant.State == "connected" && len(participant.Devices) > 0 {
				connected = append(connected, participant)
			}
		}
	}
	if len(connected) == 0 {
		self := e.c.wa.Store.GetLID()
		if self.IsEmpty() {
			return types.EmptyJID, types.EmptyJID, "", nil, errors.New("meowcaller: local call identity is unavailable")
		}
		selfDev := signalingDeviceFromInternal(m.inviteSelfDevice)
		if selfDev.JID.IsEmpty() {
			selfDev = signaling.GroupCallDevice{
				JID: self, CapabilityVersion: 1,
				Capability: append([]byte(nil), signaling.CapabilityOffer...),
			}
		}
		connected = []signaling.GroupCallParticipant{{
			JID: self.ToNonAD(), State: "connected",
			Devices: []signaling.GroupCallDevice{selfDev},
		}}
	}
	return m.creator, m.groupJID, m.phash, connected, nil
}

func (e *engine) requestPeerMute(ctx context.Context, callID, target string) error {
	// Source of truth: WhatsApp macOS native wa-voip serialize_mute_v2.
	if err := e.requireRawCallAdapter(); err != nil {
		return err
	}
	targetLID, err := resolvePeerLID(ctx, e.c.wa, target)
	if err != nil {
		return err
	}
	targetLID = targetLID.ToNonAD()
	self := e.c.wa.Store.GetLID()
	if targetLID == self.ToNonAD() {
		return errors.New("meowcaller: cannot request peer mute for this client")
	}
	creator, devices, err := e.activePeerDevices(ctx, callID, targetLID)
	if err != nil {
		return err
	}
	for _, device := range devices {
		node, buildErr := signaling.BuildMutePeerRequest(callID, device, creator, e.nextCallNodeID())
		if buildErr != nil {
			return buildErr
		}
		if sendErr := e.transmitCallNode(ctx, node); sendErr != nil {
			return fmt.Errorf("meowcaller: request peer mute: %w", sendErr)
		}
	}
	return nil
}

func (e *engine) removeParticipant(ctx context.Context, callID, target string) error {
	// Source of truth: WhatsApp macOS native wa-voip serialize_remove_user.
	if err := e.requireRawCallAdapter(); err != nil {
		return err
	}
	creator, err := e.callControlCreator(callID)
	if err != nil {
		return err
	}
	targetLID, err := resolvePeerLID(ctx, e.c.wa, target)
	if err != nil {
		return err
	}
	targetLID = targetLID.ToNonAD()
	if targetLID == e.c.wa.Store.GetLID().ToNonAD() {
		return errors.New("meowcaller: cannot remove this client; use Hangup instead")
	}
	node, err := signaling.BuildRemoveUser(callID, creator, targetLID, e.nextCallNodeID())
	if err != nil {
		return err
	}
	if err = e.transmitCallNode(ctx, node); err != nil {
		return fmt.Errorf("meowcaller: remove participant: %w", err)
	}
	return nil
}

func (e *engine) cancelInvite(ctx context.Context, callID, target string) error {
	// Source of truth: WhatsApp macOS native wa-voip serialize_cancel_offer.
	if err := e.requireRawCallAdapter(); err != nil {
		return err
	}
	creator, err := e.callControlCreator(callID)
	if err != nil {
		return err
	}
	targetLID, err := resolvePeerLID(ctx, e.c.wa, target)
	if err != nil {
		return err
	}
	targetLID = targetLID.ToNonAD()
	_, devices, err := e.activePeerDevices(ctx, callID, targetLID)
	if err != nil {
		return err
	}
	node, err := signaling.BuildCancelOffer(callID, targetLID, creator, devices, e.nextCallNodeID())
	if err != nil {
		return err
	}
	if err = e.transmitCallNode(ctx, node); err != nil {
		return fmt.Errorf("meowcaller: cancel invite: %w", err)
	}
	return nil
}

func (e *engine) activePeerDevices(ctx context.Context, callID string, targetLID types.JID) (types.JID, []types.JID, error) {
	e.mu.Lock()
	m := e.calls[callID]
	if m == nil || m.call == nil || m.call.State() == CallPhaseEnded || m.creator.IsEmpty() {
		e.mu.Unlock()
		return types.EmptyJID, nil, errors.New("meowcaller: call is not active")
	}
	creator := m.creator
	var devices []types.JID
	if m.groupUpdate != nil {
		for _, participant := range m.groupUpdate.Participants {
			if participant.JID.ToNonAD() == targetLID {
				for _, dev := range participant.Devices {
					if !dev.JID.IsEmpty() {
						devices = append(devices, dev.JID)
					}
				}
			}
		}
	}
	if len(devices) == 0 && !m.invitePeerDevice.JID.IsEmpty() && m.invitePeerDevice.JID.ToNonAD() == targetLID {
		devices = append(devices, m.invitePeerDevice.JID)
	}
	e.mu.Unlock()
	if len(devices) == 0 {
		discovered, err := e.discoverTargetDevices(ctx, targetLID)
		if err != nil {
			return types.EmptyJID, nil, err
		}
		devices = discovered
	}
	return creator, devices, nil
}

func (e *engine) leaveWaitingRoom(ctx context.Context, callID string) error {
	// Source of truth: WhatsApp macOS native wa-voip serialize_waiting_room_leave.
	if err := e.requireRawCallAdapter(); err != nil {
		return err
	}
	creator, err := e.callControlCreator(callID)
	if err != nil {
		return err
	}
	e.mu.Lock()
	var cancelHeartbeat context.CancelFunc
	if m := e.calls[callID]; m != nil {
		cancelHeartbeat = m.waitingRoomCancel
		m.waitingRoomCancel = nil
	}
	e.mu.Unlock()
	if cancelHeartbeat != nil {
		cancelHeartbeat()
	}
	node, err := signaling.BuildWaitingRoomLeave(callID, creator, e.nextCallNodeID())
	if err != nil {
		return err
	}
	if err = e.transmitCallNode(ctx, node); err != nil {
		return fmt.Errorf("meowcaller: leave waiting room: %w", err)
	}
	e.finishCall(callID, "waiting_room_left")
	return nil
}

func (e *engine) groupInviteRoster(
	callID string,
) (types.JID, []signaling.GroupCallParticipant, bool, error) {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/1ebd064663ac336ff3d1fc65d9baa974148fe73e/datasheets/voip-group-participant-invite.md#L36-L72
	e.mu.Lock()
	defer e.mu.Unlock()
	m := e.calls[callID]
	if m == nil || m.call == nil || m.call.State() == CallPhaseEnded {
		return types.EmptyJID, nil, false, errors.New("meowcaller: call is not active")
	}
	if m.call.State() != CallPhaseActive {
		return types.EmptyJID, nil, false, errors.New("meowcaller: call is not connected")
	}
	if m.creator.IsEmpty() {
		return types.EmptyJID, nil, false, errors.New("meowcaller: call creator is unavailable")
	}
	video := m.localVideo || m.remoteVideo
	if m.groupUpdate != nil {
		return m.creator, signalingParticipantsFromUpdate(*m.groupUpdate), video, nil
	}
	if m.inviteSelfDevice.JID.IsEmpty() || len(m.inviteSelfDevice.Capability) == 0 {
		return types.EmptyJID, nil, false, errors.New("meowcaller: local active device capability is unavailable")
	}
	if m.invitePeerDevice.JID.IsEmpty() || len(m.invitePeerDevice.Capability) == 0 {
		return types.EmptyJID, nil, false, errors.New("meowcaller: peer active device capability is unavailable")
	}
	self, err := types.ParseJID(m.selfLID)
	if err != nil || self.IsEmpty() {
		return types.EmptyJID, nil, false, errors.New("meowcaller: local call identity is unavailable")
	}
	peer, err := types.ParseJID(m.peerLID)
	if err != nil || peer.IsEmpty() {
		return types.EmptyJID, nil, false, errors.New("meowcaller: peer call identity is unavailable")
	}
	participants := []signaling.GroupCallParticipant{
		{
			JID: self.ToNonAD(), State: "connected",
			Devices: []signaling.GroupCallDevice{signalingDeviceFromInternal(m.inviteSelfDevice)},
		},
		{
			JID: peer.ToNonAD(), State: "connected",
			Devices: []signaling.GroupCallDevice{signalingDeviceFromInternal(m.invitePeerDevice)},
		},
	}
	return m.creator, participants, video, nil
}

func signalingParticipantsFromUpdate(update groupCallUpdate) []signaling.GroupCallParticipant {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/1ebd064663ac336ff3d1fc65d9baa974148fe73e/datasheets/voip-group-participant-invite.md#L36-L72
	participants := make([]signaling.GroupCallParticipant, len(update.Participants))
	for i, participant := range update.Participants {
		participants[i] = signaling.GroupCallParticipant{
			JID: participant.JID, PN: participant.PN,
			State: participant.State, Type: participant.Type,
			AccountKind: participant.AccountKind, Name: participant.Name,
			Devices: make([]signaling.GroupCallDevice, len(participant.Devices)),
		}
		for j, device := range participant.Devices {
			participants[i].Devices[j] = signalingDeviceFromInternal(device)
		}
	}
	return participants
}

func signalingDeviceFromInternal(device groupCallDevice) signaling.GroupCallDevice {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/1ebd064663ac336ff3d1fc65d9baa974148fe73e/datasheets/voip-group-participant-invite.md#L36-L72
	return signaling.GroupCallDevice{
		JID: device.JID, Platform: device.Platform,
		PID: device.PID, HasPID: device.HasPID,
		CapabilityVersion: device.CapabilityVersion,
		Capability:        append([]byte(nil), device.Capability...),
	}
}

func (e *engine) discoverTargetDevices(ctx context.Context, target types.JID) ([]types.JID, error) {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/25eda415afb0f926112ca375c5892b95b4bd6f60/datasheets/voip-group-invite-offer.md#L81-L106
	devices, err := e.c.wa.GetUserDevices(ctx, []types.JID{target})
	if err != nil {
		return nil, fmt.Errorf("meowcaller: call invite device discovery: %w", err)
	}
	if len(devices) == 0 {
		return nil, fmt.Errorf("meowcaller: call invite target %s has no devices", target)
	}
	return devices, nil
}

func (e *engine) resolveGroupTargets(
	ctx context.Context,
	targets []string,
	self types.JID,
	lightweight bool,
) ([]types.JID, error) {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/ceaa2156015e8f24e09328fb7a9c89203295efff/datasheets/api-initial-group-call.md#L82-L99
	selected := make([]types.JID, 0, len(targets))
	seen := make(map[types.JID]struct{}, len(targets))
	for i, target := range targets {
		participant, err := resolvePeerLID(ctx, e.c.wa, target)
		if err != nil {
			return nil, fmt.Errorf("meowcaller: resolve group target %d: %w", i, err)
		}
		participant = participant.ToNonAD()
		if participant == self.ToNonAD() {
			return nil, fmt.Errorf("meowcaller: group target %d is this client", i)
		}
		if _, exists := seen[participant]; exists {
			continue
		}
		seen[participant] = struct{}{}
		selected = append(selected, participant)
	}
	if lightweight {
		if len(selected) < 1 {
			return nil, errors.New("meowcaller: voice chat requires at least one distinct remote target")
		}
		return selected, nil
	}
	if len(selected) < 2 {
		return nil, errors.New("meowcaller: group call requires at least two distinct remote targets")
	}
	if len(selected) > 31 {
		return nil, errors.New("meowcaller: group call supports at most 31 remote targets")
	}
	return selected, nil
}

func (e *engine) discoverGroupParticipants(
	ctx context.Context,
	users []types.JID,
) ([]signaling.GroupCallParticipant, error) {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/7cb6045001dafd2514f53e85cd8c3e419c13adbe/datasheets/voip-initial-group-call.md#L63-L101
	devices, err := e.c.wa.GetUserDevices(ctx, users)
	if err != nil {
		return nil, fmt.Errorf("meowcaller: group device discovery: %w", err)
	}
	byUser := make(map[types.JID][]types.JID, len(users))
	for _, device := range devices {
		user := device.ToNonAD()
		byUser[user] = append(byUser[user], device)
	}
	self := e.c.wa.Store.GetLID()
	byUser[self.ToNonAD()] = []types.JID{self}
	participants := make([]signaling.GroupCallParticipant, 0, len(users))
	for _, user := range users {
		user = user.ToNonAD()
		userDevices := byUser[user]
		if len(userDevices) == 0 {
			return nil, fmt.Errorf("meowcaller: participant %s has no reachable devices", user)
		}
		participant := signaling.GroupCallParticipant{JID: user}
		for _, device := range userDevices {
			groupDevice := signaling.GroupCallDevice{JID: device}
			if device == self {
				groupDevice.CapabilityVersion = 1
				groupDevice.Capability = append([]byte(nil), signaling.CapabilityOffer...)
			}
			participant.Devices = append(participant.Devices, groupDevice)
		}
		participants = append(participants, participant)
	}
	return participants, nil
}

func parseOptionalGroupJID(raw string) (types.JID, error) {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/ceaa2156015e8f24e09328fb7a9c89203295efff/datasheets/api-initial-group-call.md#L82-L96
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return types.EmptyJID, nil
	}
	return parseGroupCallID(raw)
}

func selectedGroupCallState(targets []types.JID) *GroupCallState {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/ceaa2156015e8f24e09328fb7a9c89203295efff/datasheets/api-initial-group-call.md#L97-L104
	state := &GroupCallState{Participants: make([]GroupCallParticipant, len(targets))}
	for i, target := range targets {
		state.Participants[i] = GroupCallParticipant{JID: target, State: "outgoing"}
	}
	return state
}

func (e *engine) createPublicCallLink(
	ctx context.Context,
	media callLinkMedia,
	opts signaling.CallLinkCreateOptions,
) (*callLinkCreateResult, error) {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/call_link.go#L17-L50
	if err := e.requireRawCallAdapter(); err != nil {
		return nil, err
	}
	requestID := e.nextCallNodeID()
	node, err := signaling.BuildCallLinkCreateWithOptions(signaling.CallLinkMedia(media), requestID, opts)
	if err != nil {
		return nil, err
	}
	response, err := e.requestCall(ctx, node, requestID)
	if err != nil {
		return nil, err
	}
	link, err := signaling.ParseCallLinkCreateAck(response)
	if err != nil {
		return nil, err
	}
	return &callLinkCreateResult{Token: link.Token, Media: callLinkMedia(link.Media)}, nil
}

func (e *engine) previewPublicCallLink(
	ctx context.Context,
	token string,
	media callLinkMedia,
	action signaling.CallLinkQueryAction,
) (*callLinkPreviewResult, error) {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/call_link.go#L52-L74
	if err := e.requireRawCallAdapter(); err != nil {
		return nil, err
	}
	requestID := e.nextCallNodeID()
	node, err := signaling.BuildCallLinkQueryWithAction(token, signaling.CallLinkMedia(media), action, requestID)
	if err != nil {
		return nil, err
	}
	response, err := e.requestCall(ctx, node, requestID)
	if err != nil {
		return nil, err
	}
	preview, err := signaling.ParseCallLinkQueryAck(response)
	if err != nil {
		return nil, err
	}
	return &callLinkPreviewResult{
		Token: preview.Token, Media: callLinkMedia(preview.Media),
		Creator: preview.Creator, CreatorPN: preview.CreatorPN,
		WaitingRoomEnabled: preview.WaitingRoomEnabled, IsAdmin: preview.IsAdmin,
	}, nil
}

func (e *engine) editPublicCallLink(
	ctx context.Context,
	token string,
	media callLinkMedia,
	waitingRoomEnabled bool,
) (*callLinkCreateResult, error) {
	// Source of truth: WhatsApp macOS native wa-voip serialize_link_edit.
	if err := e.requireRawCallAdapter(); err != nil {
		return nil, err
	}
	requestID := e.nextCallNodeID()
	node, err := signaling.BuildCallLinkEdit(token, signaling.CallLinkMedia(media), waitingRoomEnabled, requestID)
	if err != nil {
		return nil, err
	}
	response, err := e.requestCall(ctx, node, requestID)
	if err != nil {
		return nil, fmt.Errorf("meowcaller: edit call link: %w", err)
	}
	link, err := signaling.ParseCallLinkEditAck(response)
	if err != nil {
		return nil, fmt.Errorf("meowcaller: edit call link: %w", err)
	}
	resToken := link.Token
	if resToken == "" {
		resToken = token
	}
	resMedia := callLinkMedia(link.Media)
	if resMedia == "" {
		resMedia = media
	}
	return &callLinkCreateResult{Token: resToken, Media: resMedia}, nil
}

func (e *engine) setCallLinkApprovalRequired(
	ctx context.Context,
	token string,
	media callLinkMedia,
	enabled bool,
) error {
	if err := e.requireRawCallAdapter(); err != nil {
		return err
	}
	requestID := e.nextCallNodeID()
	node, err := signaling.BuildCallLinkWaitingRoomToggle(token, signaling.CallLinkMedia(media), enabled, requestID)
	if err != nil {
		return err
	}
	response, err := e.requestCall(ctx, node, requestID)
	if err != nil {
		return fmt.Errorf("meowcaller: toggle call-link waiting room: %w", err)
	}
	if _, err = signaling.ParseCallLinkWaitingRoomToggleAck(response); err != nil {
		return fmt.Errorf("meowcaller: toggle call-link waiting room: %w", err)
	}
	return nil
}

func (e *engine) joinPublicCallLink(
	ctx context.Context,
	token string,
	opts CallLinkOptions,
) (*Call, error) {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/call_link.go#L76-L155
	if err := e.requireRawCallAdapter(); err != nil {
		return nil, err
	}
	media := selectedCallLinkMedia(opts)
	requestID := e.nextCallNodeID()
	node, err := signaling.BuildCallLinkJoinWithOptions(
		token, signaling.CallLinkMedia(media), requestID,
		signaling.CallLinkJoinOptions{PushName: opts.DisplayName},
	)
	if err != nil {
		return nil, err
	}
	response, err := e.requestCall(ctx, node, requestID)
	if err != nil {
		return nil, err
	}
	joined, err := signaling.ParseCallLinkJoinAck(response)
	if err != nil {
		return nil, err
	}
	if joined.CallID == "" {
		return nil, errors.New("meowcaller: call-link join returned no call ID")
	}
	result := callLinkJoinResult{
		Token: joined.Token, Media: callLinkMedia(joined.Media),
		CallID: joined.CallID, CallCreator: joined.CallCreator,
		WaitingRoomEnabled: joined.WaitingRoomEnabled,
		InWaitingRoom:      joined.InWaitingRoom, IsAdmin: joined.IsAdmin,
	}
	if joined.Group != nil {
		update := groupCallUpdateFromSignaling(*joined.Group)
		result.Group = &update
	}
	phase := CallPhaseConnecting
	if result.InWaitingRoom {
		phase = CallPhaseWaitingRoom
	}
	call := &Call{eng: e, id: result.CallID, peer: result.CallCreator, phase: phase}
	call.setWaitingRoomState(waitingRoomStateFromJoin(&result))

	e.mu.Lock()
	m := e.entry(result.CallID)
	m.call = call
	m.group = true
	m.selfLID = e.c.wa.Store.GetLID().String()
	m.peerLID = result.CallCreator.String()
	m.creator = result.CallCreator
	m.from = types.NewJID(result.CallID, "call")
	m.direction = CallDirectionOutgoing
	m.localVideo = opts.Video
	m.remoteVideo = opts.Video
	self := e.c.wa.Store.GetLID()
	m.inviteSelfDevice = groupCallDevice{
		JID: self, CapabilityVersion: 1,
		Capability: append([]byte(nil), signaling.CapabilityOffer...),
	}
	e.mu.Unlock()
	if result.Group != nil {
		e.applyGroupUpdate(*result.Group)
		if result.Group.RekeyRequested && !result.InWaitingRoom {
			e.answerGroupRekey(ctx, result.CallID, result.Group.TransactionID)
		}
	}
	if result.InWaitingRoom {
		e.startWaitingRoomHeartbeat(result.CallID)
	}
	return call, nil
}

func (e *engine) requestCall(ctx context.Context, node waBinary.Node, requestID string) (*waBinary.Node, error) {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/e9a033b24933681519c70b9237db3e91e93e4265/client.go#L745-L759
	if e.requestCallNode == nil {
		return nil, errors.New("meowcaller: call request transport is unavailable")
	}
	return e.requestCallNode(ctx, node, requestID)
}

func (e *engine) setApprovalRequired(ctx context.Context, callID string, enabled bool) error {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/call_link.go#L316-L386
	if err := e.requireRawCallAdapter(); err != nil {
		return err
	}
	creator, err := e.callControlCreator(callID)
	if err != nil {
		return err
	}
	node := signaling.BuildWaitingRoomToggle(callID, creator, enabled, e.nextCallNodeID())
	return e.requestWaitingRoomControl(ctx, node)
}

func (e *engine) controlWaitingParticipant(
	ctx context.Context,
	callID, user string,
	admit bool,
) error {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/call_link.go#L321-L386
	if err := e.requireRawCallAdapter(); err != nil {
		return err
	}
	creator, err := e.callControlCreator(callID)
	if err != nil {
		return err
	}
	jid, err := parseCallTarget(user)
	if err != nil {
		return err
	}
	var node = signaling.BuildWaitingRoomDeny(callID, creator, jid.ToNonAD(), e.nextCallNodeID())
	if admit {
		node = signaling.BuildWaitingRoomAdmit(callID, creator, jid.ToNonAD(), e.nextCallNodeID())
	}
	return e.requestWaitingRoomControl(ctx, node)
}

func (e *engine) admitAllWaitingParticipants(ctx context.Context, callID string) error {
	// Source of truth: WhatsApp macOS native wa-voip serialize_waiting_room_admit
	// (single <waiting_room_admit> stanza carrying multiple <user jid="..."/> children).
	if err := e.requireRawCallAdapter(); err != nil {
		return err
	}
	creator, err := e.callControlCreator(callID)
	if err != nil {
		return err
	}
	e.mu.Lock()
	m := e.calls[callID]
	var call *Call
	if m != nil {
		call = m.call
	}
	e.mu.Unlock()
	if call == nil || call.State() == CallPhaseEnded {
		return errors.New("meowcaller: group call is not active")
	}
	state, ok := call.WaitingRoomState()
	if !ok {
		return nil
	}
	var users []types.JID
	for _, user := range state.Users {
		if user.State != "waiting_room_joined" && user.State != "pending" && user.State != "" {
			continue
		}
		if !user.JID.IsEmpty() {
			users = append(users, user.JID.ToNonAD())
		}
	}
	if len(users) == 0 {
		return nil
	}
	node, err := signaling.BuildWaitingRoomAdmitMany(callID, creator, users, e.nextCallNodeID())
	if err != nil {
		return err
	}
	return e.requestWaitingRoomControl(ctx, node)
}

func (e *engine) setHandRaised(callID string, raised bool) error {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/36d54857c74e45ccb08f6444a32d2afa13f20be9/datasheets/group-video-reactions.md#L31-L43
	if err := e.requireRawCallAdapter(); err != nil {
		return err
	}
	creator, err := e.callControlCreator(callID)
	if err != nil {
		return err
	}
	node := signaling.BuildRaiseHand(
		callID,
		types.NewJID(callID, "call"),
		creator,
		e.nextCallNodeID(),
		raised,
	)
	if err = e.transmitCallNode(context.Background(), node); err != nil {
		return err
	}
	e.mu.Lock()
	var call *Call
	if current := e.calls[callID]; current != nil {
		call = current.call
	}
	participant := e.c.wa.Store.GetLID().ToNonAD()
	e.mu.Unlock()
	if call != nil {
		call.dispatchHandRaise(HandRaiseState{Participant: participant, Raised: raised})
	}
	return nil
}

func (e *engine) setScreenShare(callID string, active bool, screenShareID *uint32) error {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/36d54857c74e45ccb08f6444a32d2afa13f20be9/datasheets/group-video-reactions.md#L44-L56
	if err := e.requireRawCallAdapter(); err != nil {
		return err
	}
	if active {
		e.mu.Lock()
		lw := e.calls[callID] != nil && e.calls[callID].lightweight
		e.mu.Unlock()
		if lw {
			return errors.New("meowcaller: lightweight voice chat calls are audio-only")
		}
	}
	creator, err := e.callControlCreator(callID)
	if err != nil {
		return err
	}
	state := signaling.ScreenShareStopped
	if active {
		state = signaling.ScreenShareStarted
	}
	node := signaling.BuildScreenShare(
		callID,
		types.NewJID(callID, "call"),
		creator,
		e.nextCallNodeID(),
		state,
		screenShareID,
	)
	if err = e.transmitCallNode(context.Background(), node); err != nil {
		return err
	}
	e.mu.Lock()
	var call *Call
	if current := e.calls[callID]; current != nil {
		call = current.call
	}
	participant := e.c.wa.Store.GetLID().ToNonAD()
	e.mu.Unlock()
	if call != nil {
		call.dispatchScreenShare(ScreenShareState{
			Participant: participant, Active: active, Version: 2,
			ScreenShareID: valueOrZero(screenShareID), HasScreenShareID: screenShareID != nil,
		})
		if active {
			call.requestVideoKeyframe()
		}
	}
	return nil
}

func (e *engine) callControlCreator(callID string) (types.JID, error) {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/699185f41519da3177c17ea6a10f9d4aa48b6941/datasheets/voip-group-call-state.md#L62-L68
	e.mu.Lock()
	defer e.mu.Unlock()
	m := e.calls[callID]
	if m == nil || m.call == nil || m.call.State() == CallPhaseEnded || m.creator.IsEmpty() {
		return types.EmptyJID, errors.New("meowcaller: group call is not active")
	}
	return m.creator, nil
}

func (e *engine) startWaitingRoomHeartbeat(callID string) {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/call_link.go#L215-L259
	e.mu.Lock()
	m := e.calls[callID]
	if m == nil || m.call == nil {
		e.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.waitingRoomCancel = cancel
	creator := m.creator
	e.mu.Unlock()
	interval := e.waitingRoomHeartbeatInterval
	if interval <= 0 {
		interval = waitingRoomHeartbeatInterval
	}
	go func() {
		// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/694e8185d12493f7f3d5f09082e647da8b0f91ec/src/client/voip.rs#L2020-L2085
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		failures := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				node := signaling.BuildWaitingRoomHeartbeat(callID, creator, e.nextCallNodeID())
				err := e.transmitCallNode(ctx, node)
				if ctx.Err() != nil {
					return
				}
				if err == nil {
					failures = 0
					continue
				}
				failures++
				e.c.log.Warn().Err(err).Str("call_id", callID).Int("consecutive_failures", failures).
					Msg("waiting-room heartbeat failed")
				if failures >= waitingRoomHeartbeatMaxFailures {
					e.finishCall(callID, "waiting_room_heartbeat_failed")
					return
				}
			}
		}
	}()
}

const (
	// waitingRoomHeartbeatInterval is WA Web's heartbeat_interval_s default
	// (WAWebABPropsConfigs, bundle 1057172481: heartbeat_interval_s [1430, "int", 10]).
	waitingRoomHeartbeatInterval = 10 * time.Second
	// waitingRoomHeartbeatMaxFailures consecutive send failures end the pending
	// join instead of leaving it waiting with no heartbeat reaching the server.
	waitingRoomHeartbeatMaxFailures = 3
)

func valueOrZero(value *uint32) uint32 {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/36d54857c74e45ccb08f6444a32d2afa13f20be9/datasheets/group-video-reactions.md#L44-L56
	if value == nil {
		return 0
	}
	return *value
}
