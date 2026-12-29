package meowcaller

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	waBinary "github.com/polymorfa/hypermeow/binary"
	"github.com/polymorfa/hypermeow/proto/waE2E"
	"github.com/polymorfa/hypermeow/types"
	"github.com/purpshell/meowcaller/signaling"
	"google.golang.org/protobuf/proto"
)

func (e *engine) onUnknownCallEvent(node *waBinary.Node) {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/48c2391ce9f7dcc2b3f223f72f1b5f0c627ad943/datasheets/voip-group-update-ingest.md#L105-L148
	envelope, err := signaling.ParseCallControlEnvelope(node)
	if err != nil {
		return
	}
	switch envelope.Action.Tag {
	case "group_update":
		parsed, parseErr := signaling.ParseGroupUpdate(&envelope.Action)
		if parseErr != nil {
			e.c.log.Warn().Err(parseErr).Str("call_id", envelope.CallID).Msg("parse group update failed")
			return
		}
		update := groupCallUpdateFromSignaling(*parsed)
		if e.deferPendingLinkUpdate(node, update) {
			return
		}
		e.applyGroupUpdate(update)
		if update.RekeyRequested {
			e.answerGroupRekey(context.Background(), update.CallID, update.TransactionID, nil)
		}
	case "waiting_room_update":
		room, parseErr := signaling.ParseWaitingRoomUpdate(&envelope.Action)
		if parseErr != nil {
			e.c.log.Warn().Err(parseErr).Str("call_id", envelope.CallID).Msg("parse waiting room update failed")
			return
		}
		e.applyWaitingRoomUpdate(*room)
	case "user_action":
		raised, parseErr := signaling.ParseRaiseHand(&envelope.Action)
		if parseErr != nil {
			e.c.log.Warn().Err(parseErr).Str("call_id", envelope.CallID).Msg("parse hand state failed")
			return
		}
		e.dispatchRemoteHandState(envelope, raised)
	case "screen_share":
		screenShare, parseErr := signaling.ParseScreenShare(&envelope.Action)
		if parseErr != nil {
			e.c.log.Warn().Err(parseErr).Str("call_id", envelope.CallID).Msg("parse screen share failed")
			return
		}
		e.dispatchRemoteScreenShare(envelope, *screenShare)
	case "enc_rekey":
		e.c.log.Debug().
			Str("call_id", envelope.CallID).
			Msg("group rekey received")
		if err = e.ingestGroupEpoch(context.Background(), envelope); err != nil {
			e.c.log.Warn().Err(err).Str("call_id", envelope.CallID).Msg("group rekey ingest failed")
			return
		}
		e.c.log.Debug().
			Str("call_id", envelope.CallID).
			Msg("group rekey installed")
	}
}

func (e *engine) applyWaitingRoomUpdate(room signaling.WaitingRoom) {
	// Source of truth: https://github.com/tulir/whatsmeow/blob/3775fbadf88fdf44ada62ae5c5db5d7cc6f26259/call_link.go#L388-L441
	state := WaitingRoomState{
		Enabled: room.Enabled, IsAdmin: room.IsAdmin,
		TransactionID: room.TransactionID,
		Users:         make([]WaitingRoomUser, len(room.Users)),
	}
	for i, user := range room.Users {
		state.Users[i] = WaitingRoomUser{
			JID: user.JID, PN: user.PN, State: user.State,
			Guest: user.IsGuest(), Name: user.Name,
		}
	}
	e.mu.Lock()
	m := e.calls[room.CallID]
	if m != nil && m.call != nil {
		current, ok := m.call.WaitingRoomState()
		state.InWaitingRoom = ok && current.InWaitingRoom
	}
	var call *Call
	if m != nil {
		call = m.call
	}
	e.mu.Unlock()
	if call != nil {
		call.setWaitingRoomState(state)
	}
}

func (e *engine) dispatchRemoteHandState(envelope *signaling.CallControlEnvelope, raised bool) {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/36d54857c74e45ccb08f6444a32d2afa13f20be9/datasheets/group-video-reactions.md#L31-L43
	if envelope == nil {
		return
	}
	participant := callControlParticipant(envelope)
	e.mu.Lock()
	m := e.calls[envelope.CallID]
	var call *Call
	if m != nil {
		call = m.call
	}
	e.mu.Unlock()
	if call != nil {
		call.dispatchHandRaise(HandRaiseState{Participant: participant, Raised: raised})
	}
}

func (e *engine) dispatchRemoteScreenShare(
	envelope *signaling.CallControlEnvelope,
	screenShare signaling.ScreenShare,
) {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/36d54857c74e45ccb08f6444a32d2afa13f20be9/datasheets/group-video-reactions.md#L44-L56
	if envelope == nil {
		return
	}
	e.mu.Lock()
	m := e.calls[envelope.CallID]
	var call *Call
	if m != nil {
		call = m.call
	}
	e.mu.Unlock()
	if call != nil {
		call.dispatchScreenShare(ScreenShareState{
			Participant:      callControlParticipant(envelope),
			Active:           screenShare.State == signaling.ScreenShareStarted,
			Version:          screenShare.Version,
			ScreenShareID:    screenShare.ScreenShareID,
			HasScreenShareID: screenShare.HasScreenShareID,
		})
	}
}

func callControlParticipant(envelope *signaling.CallControlEnvelope) types.JID {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/36d54857c74e45ccb08f6444a32d2afa13f20be9/datasheets/group-video-reactions.md#L31-L56
	if envelope == nil {
		return types.EmptyJID
	}
	if !envelope.Participant.IsEmpty() {
		return envelope.Participant.ToNonAD()
	}
	return envelope.From.ToNonAD()
}

func (e *engine) applyGroupUpdate(update groupCallUpdate) bool {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/65b1dbf33f365db7392e438c3e3bf3651decb6cf/datasheets/group-media-receive.md#L83-L100
	return e.applyGroupUpdateFor(update, nil)
}

func (e *engine) applyGroupUpdateFor(update groupCallUpdate, expected *Call) bool {
	// Source of truth: https://github.com/purpshell/meowcaller/pull/51
	if update.CallID == "" {
		return false
	}
	e.mu.Lock()
	m := e.calls[update.CallID]
	if m == nil || (expected != nil && m.call != expected) {
		e.mu.Unlock()
		e.c.log.Debug().
			Str("call_id", update.CallID).
			Uint32("transaction_id", update.TransactionID).
			Msg("dropping group update for unknown or ended call")
		return false
	}
	if m.groupUpdate != nil && update.TransactionID <= m.groupUpdate.TransactionID {
		completed, ok := completeGroupSnapshot(*m.groupUpdate, update)
		if !ok {
			e.mu.Unlock()
			return false
		}
		m.groupUpdate = &completed
		call := m.call
		e.mu.Unlock()
		e.c.log.Debug().
			Str("call_id", update.CallID).
			Uint32("transaction_id", update.TransactionID).
			Bool("has_relay", completed.Relay != nil).
			Msg("group update completed the committed roster")
		if call != nil {
			call.setGroupState(groupCallStateFromUpdate(completed))
		}
		e.nudgeGroupRelay(update.CallID)
		e.maybeStartMediaFor(update.CallID, call)
		return true
	}
	stored := cloneGroupCallUpdate(update)
	receivers := m.groupReceivers
	call := m.call

	var waitingRoomCancel context.CancelFunc
	installed := false
	applyLocked := func(commit func()) error {
		current := e.calls[update.CallID]
		if current != m || current.call != call || current.groupReceivers != receivers ||
			(current.groupUpdate != nil && update.TransactionID <= current.groupUpdate.TransactionID) {
			return errors.New("meowcaller: group update target changed")
		}
		commit()
		current.group = true
		current.groupUpdate = &stored
		if !update.CallCreator.IsEmpty() {
			current.creator = update.CallCreator
		}
		current.from = types.NewJID(update.CallID, "call")
		waitingRoomCancel = current.waitingRoomCancel
		current.waitingRoomCancel = nil
		installed = true
		return nil
	}
	var err error
	if receivers != nil {
		e.mu.Unlock()
		err = receivers.ApplyGroupUpdateTransaction(stored, func(commit func()) error {
			e.mu.Lock()
			defer e.mu.Unlock()
			return applyLocked(commit)
		})
	} else {
		err = applyLocked(func() {})
		e.mu.Unlock()
	}
	if err != nil {
		e.c.log.Warn().Err(err).Str("call_id", update.CallID).Msg("apply group media roster failed")
		return false
	}
	if !installed {
		return false
	}
	e.c.log.Debug().
		Str("call_id", update.CallID).
		Uint32("transaction_id", update.TransactionID).
		Bool("has_relay", stored.Relay != nil).
		Bool("rekey_requested", update.RekeyRequested).
		Msg("group update installed")

	if waitingRoomCancel != nil {
		waitingRoomCancel()
	}
	if call != nil {
		if call.State() == CallPhaseWaitingRoom {
			call.setPhase(CallPhaseConnecting)
			if state, ok := call.WaitingRoomState(); ok {
				state.InWaitingRoom = false
				call.setWaitingRoomState(state)
			}
		}
		call.setGroupState(groupCallStateFromUpdate(stored))
	}
	if stored.Relay != nil {
		e.nudgeGroupRelay(update.CallID)
	}
	e.maybeStartMediaFor(update.CallID, call)
	return true
}

// nudgeGroupRelay wakes a running media loop's relay refresh.
func (e *engine) nudgeGroupRelay(callID string) {
	e.mu.Lock()
	var nudge chan struct{}
	if m := e.calls[callID]; m != nil {
		nudge = m.relayNudge
	}
	e.mu.Unlock()
	if nudge == nil {
		return
	}
	select {
	case nudge <- struct{}{}:
	default:
	}
}

// completeGroupSnapshot merges what an update at or below the committed
// transaction may still add: a newer relay allocation, and for the same
// transaction the PIDs of connected devices the committed roster lacks. It never
// replaces the roster. ok is false when nothing changed.
func completeGroupSnapshot(current, update groupCallUpdate) (groupCallUpdate, bool) {
	// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/d3437534914af0dd56cfbb3148e2671389cdaaac/wacore/src/voip_control/group.rs#L152-L171
	completed := cloneGroupCallUpdate(current)
	changed := false
	if update.TransactionID == current.TransactionID {
		changed = fillMissingGroupPIDs(&completed, update)
	}
	if update.Relay != nil && (current.Relay == nil || update.Relay.TransactionID > current.Relay.TransactionID) {
		completed.Relay = cloneGroupCallUpdate(groupCallUpdate{Relay: update.Relay}).Relay
		changed = true
	}
	return completed, changed
}

// fillMissingGroupPIDs copies PIDs from a same-transaction update onto connected
// devices of current that have none. A PID current already holds is never reused.
func fillMissingGroupPIDs(current *groupCallUpdate, update groupCallUpdate) bool {
	// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/d3437534914af0dd56cfbb3148e2671389cdaaac/wacore/src/voip_control/group.rs#L567-L598
	offered := make(map[types.JID]uint32)
	for _, participant := range update.Participants {
		if participant.State != "connected" {
			continue
		}
		for _, device := range participant.Devices {
			if device.HasPID {
				offered[device.JID] = device.PID
			}
		}
	}
	held := make(map[uint32]struct{})
	for _, participant := range current.Participants {
		for _, device := range participant.Devices {
			if device.HasPID {
				held[device.PID] = struct{}{}
			}
		}
	}
	filled := false
	for i := range current.Participants {
		participant := &current.Participants[i]
		if participant.State != "connected" {
			continue
		}
		for j := range participant.Devices {
			device := &participant.Devices[j]
			if device.HasPID {
				continue
			}
			pid, ok := offered[device.JID]
			if !ok {
				continue
			}
			if _, taken := held[pid]; taken {
				continue
			}
			device.PID, device.HasPID = pid, true
			held[pid] = struct{}{}
			filled = true
		}
	}
	return filled
}

// claimGroupRekey claims the epoch fan-out that answers a rekey requested at
// transactionID and returns the committed roster to fan out to. It succeeds at
// most once per transaction, only while the committed roster is at exactly that
// transaction, and not when an epoch for it is already installed.
func (e *engine) claimGroupRekey(callID string, transactionID uint32, expected *Call) (groupCallUpdate, bool) {
	// Source of truth: https://github.com/oxidezap/whatsapp-rust/blob/d3437534914af0dd56cfbb3148e2671389cdaaac/wacore/src/voip_control/registry.rs#L1144-L1167
	e.mu.Lock()
	defer e.mu.Unlock()
	m := e.calls[callID]
	if m == nil || (expected != nil && m.call != expected) || !m.group || m.groupUpdate == nil || m.groupUpdate.TransactionID != transactionID {
		return groupCallUpdate{}, false
	}
	if m.hasGroupEpoch && m.groupEpochTxID >= transactionID {
		return groupCallUpdate{}, false
	}
	if m.hasGroupRekeyClaim && m.groupRekeyClaimTxID >= transactionID {
		return groupCallUpdate{}, false
	}
	m.hasGroupRekeyClaim = true
	m.groupRekeyClaimTxID = transactionID
	return cloneGroupCallUpdate(*m.groupUpdate), true
}

// answerGroupRekey fans a fresh epoch out to the committed roster when a rekey
// requested at transactionID has not been answered yet. A call-link join's
// group_update repeats the join ack's transaction with rekey='1', so the request
// is answered from the committed roster rather than only from a new one.
func (e *engine) answerGroupRekey(ctx context.Context, callID string, transactionID uint32, expected *Call) {
	roster, ok := e.claimGroupRekey(callID, transactionID, expected)
	if !ok {
		e.c.log.Debug().
			Str("call_id", callID).
			Uint32("transaction_id", transactionID).
			Msg("group rekey request already answered or stale")
		return
	}
	if err := e.distributeRequestedGroupEpochFor(ctx, roster, expected); err != nil {
		e.c.log.Warn().Err(err).Str("call_id", callID).Msg("group rekey fanout failed")
	}
}

func (e *engine) ingestGroupEpoch(ctx context.Context, envelope *signaling.CallControlEnvelope) error {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/747c6a1b8a0370358ef18bbaa5e029b960c2f836/datasheets/voip-group-enc-rekey-ingest.md#L39-L123
	if envelope == nil {
		return errors.New("meowcaller: group rekey envelope is nil")
	}
	rekey, err := signaling.ParseGroupCallEncRekey(&envelope.Action)
	if err != nil {
		return err
	}
	enc, ok := envelope.Action.GetOptionalChildByTag("enc")
	if !ok {
		return errors.New("meowcaller: group rekey has no encrypted payload")
	}
	plaintext, _, err := e.c.wa.DangerousInternals().DecryptDM(
		ctx,
		&enc,
		envelope.From,
		rekey.EncryptionType == "pkmsg",
		envelope.Timestamp,
	)
	if err != nil {
		return fmt.Errorf("meowcaller: decrypt group rekey: %w", err)
	}
	defer clear(plaintext)
	var message waE2E.Message
	if err = proto.Unmarshal(plaintext, &message); err != nil {
		return fmt.Errorf("meowcaller: decode group rekey: %w", err)
	}
	rawKey := message.GetCall().GetCallKey()
	if len(rawKey) != 32 {
		return fmt.Errorf("meowcaller: group rekey key is %d bytes, want 32", len(rawKey))
	}
	defer clear(rawKey)
	return e.installGroupEpoch(rekey.CallID, rekey.TransactionID, rawKey)
}

func (e *engine) installGroupEpoch(callID string, transactionID uint32, rawKey []byte) error {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/d9df3eb9d96ea5260ffcd4036b6669499a1c1bc2/datasheets/voip-group-key-epoch-fanout.md#L85-L143
	return e.installGroupEpochFor(callID, transactionID, rawKey, nil)
}

func (e *engine) installGroupEpochFor(callID string, transactionID uint32, rawKey []byte, expected *Call) error {
	// Source of truth: https://github.com/purpshell/meowcaller/pull/51
	if callID == "" || transactionID == 0 || len(rawKey) != 32 {
		return errors.New("meowcaller: invalid group key epoch")
	}
	e.mu.Lock()
	m := e.calls[callID]
	if m == nil || !m.group || (expected != nil && m.call != expected) {
		e.mu.Unlock()
		return fmt.Errorf("meowcaller: unknown group call %s", callID)
	}
	if m.hasGroupEpoch {
		switch {
		case transactionID < m.groupEpochTxID:
			e.mu.Unlock()
			return nil
		case transactionID == m.groupEpochTxID && bytes.Equal(m.groupRawEpoch, rawKey):
			e.mu.Unlock()
			return nil
		case transactionID == m.groupEpochTxID:
			e.mu.Unlock()
			return fmt.Errorf("meowcaller: conflicting group epoch for transaction %d", transactionID)
		}
	}
	receivers := m.groupReceivers
	call := m.call
	applyLocked := func(commit func() error) error {
		current := e.calls[callID]
		if current != m || current.call != call || current.groupReceivers != receivers || !current.group {
			return fmt.Errorf("meowcaller: group call %s changed during rekey", callID)
		}
		if current.hasGroupEpoch {
			switch {
			case transactionID < current.groupEpochTxID:
				return nil
			case transactionID == current.groupEpochTxID && bytes.Equal(current.groupRawEpoch, rawKey):
				return nil
			case transactionID == current.groupEpochTxID:
				return fmt.Errorf("meowcaller: conflicting group epoch for transaction %d", transactionID)
			}
		}
		if err := commit(); err != nil {
			return err
		}
		clear(current.groupRawEpoch)
		current.groupRawEpoch = bytes.Clone(rawKey)
		current.groupEpochTxID = transactionID
		current.hasGroupEpoch = true
		return nil
	}
	var err error
	if receivers != nil {
		e.mu.Unlock()
		err = receivers.applyGroupRawEpochTransaction(transactionID, rawKey, func(commit func() error) error {
			e.mu.Lock()
			defer e.mu.Unlock()
			return applyLocked(commit)
		})
	} else {
		err = applyLocked(func() error { return nil })
		e.mu.Unlock()
	}
	if err != nil {
		return err
	}
	e.maybeStartMediaFor(callID, call)
	return nil
}

func (e *engine) distributeRequestedGroupEpoch(ctx context.Context, update groupCallUpdate) error {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/d9df3eb9d96ea5260ffcd4036b6669499a1c1bc2/datasheets/voip-group-key-epoch-fanout.md#L99-L162
	return e.distributeRequestedGroupEpochFor(ctx, update, nil)
}

func (e *engine) distributeRequestedGroupEpochFor(ctx context.Context, update groupCallUpdate, expected *Call) error {
	// Source of truth: https://github.com/purpshell/meowcaller/pull/51
	check := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		if m := e.calls[update.CallID]; expected != nil && (m == nil || m.call != expected) {
			return errors.New("meowcaller: group rekey target changed")
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	self := e.c.wa.Store.GetLID()
	recipients := groupRekeyRecipients(update, self)
	if len(recipients) == 0 {
		return errors.New("meowcaller: group rekey has no remote connected devices")
	}
	rawKey := make([]byte, 32)
	if _, err := rand.Read(rawKey); err != nil {
		return err
	}
	nodes := make([]waBinary.Node, len(recipients))
	for i, recipient := range recipients {
		ciphertext, encType, _, err := encryptCallKeyForDevice(ctx, e.c.wa, recipient, rawKey)
		if err != nil {
			clear(rawKey)
			return fmt.Errorf("meowcaller: encrypt group epoch for %s: %w", recipient, err)
		}
		node, err := signaling.BuildGroupEncRekey(signaling.GroupEncRekeyParams{
			CallID: update.CallID, To: recipient, CallCreator: update.CallCreator,
			TransactionID: update.TransactionID, RequestID: e.nextCallNodeID(),
			DeviceKey: signaling.OfferDeviceKey{
				DeviceJid: recipient, Ciphertext: ciphertext, EncType: encType,
			},
		})
		if err != nil {
			clear(rawKey)
			return err
		}
		nodes[i] = node
	}
	var fanoutErrors []error
	for i, node := range nodes {
		if err := check(); err != nil {
			clear(rawKey)
			return err
		}
		if err := e.transmitCallNode(ctx, node); err != nil {
			fanoutErrors = append(
				fanoutErrors,
				fmt.Errorf("meowcaller: send group epoch to %s: %w", recipients[i], err),
			)
		}
	}
	if err := e.installGroupEpochFor(update.CallID, update.TransactionID, rawKey, expected); err != nil {
		fanoutErrors = append(fanoutErrors, fmt.Errorf("meowcaller: install local group epoch: %w", err))
	}
	clear(rawKey)
	return errors.Join(fanoutErrors...)
}

func groupRekeyRecipients(update groupCallUpdate, self types.JID) []types.JID {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/d9df3eb9d96ea5260ffcd4036b6669499a1c1bc2/datasheets/voip-group-key-epoch-fanout.md#L145-L162
	seen := make(map[types.JID]struct{})
	var recipients []types.JID
	for _, participant := range update.Participants {
		if participant.State != "connected" {
			continue
		}
		for _, device := range participant.Devices {
			if !device.HasPID || device.JID.IsEmpty() || device.JID == self {
				continue
			}
			if _, exists := seen[device.JID]; exists {
				continue
			}
			seen[device.JID] = struct{}{}
			recipients = append(recipients, device.JID)
		}
	}
	return recipients
}

func cloneGroupCallUpdate(update groupCallUpdate) groupCallUpdate {
	// Source of truth: https://github.com/purpshell/meowcaller/blob/a9e4195fb846a730f30ce98c26a7d1c03993fdb2/datasheets/group-media-relay-refresh.md#L59-L69
	out := update
	out.Participants = make([]groupCallParticipant, len(update.Participants))
	for i, participant := range update.Participants {
		out.Participants[i] = participant
		out.Participants[i].Devices = make([]groupCallDevice, len(participant.Devices))
		for j, device := range participant.Devices {
			out.Participants[i].Devices[j] = device
			out.Participants[i].Devices[j].Capability = bytes.Clone(device.Capability)
		}
	}
	if update.Relay != nil {
		relay := *update.Relay
		relay.Key = bytes.Clone(update.Relay.Key)
		relay.HBHKey = bytes.Clone(update.Relay.HBHKey)
		relay.Tokens = cloneByteSlices(update.Relay.Tokens)
		relay.AuthTokens = cloneByteSlices(update.Relay.AuthTokens)
		relay.Endpoints = append([]groupCallRelayEndpoint(nil), update.Relay.Endpoints...)
		out.Relay = &relay
	}
	return out
}
