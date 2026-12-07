package meowcaller

import (
	"context"
	"testing"

	waBinary "github.com/polymorfa/hypermeow/binary"
	"github.com/polymorfa/hypermeow/types"
	"github.com/purpshell/meowcaller/signaling"
)

func testEngineWithGroupCall(media string) (*engine, *Call, *[]waBinary.Node) {
	eng, call := testEngineWithOutgoingCall()
	m := eng.calls["CID"]
	m.group = true
	m.from = types.NewJID("CID", "call")
	m.localVideo = false
	m.groupUpdate = &groupCallUpdate{CallID: "CID", Media: media}
	m.videoTx = &videoSender{}
	var sent []waBinary.Node
	eng.sendCallNode = func(_ context.Context, node waBinary.Node) error {
		sent = append(sent, node)
		return nil
	}
	return eng, call, &sent
}

func TestGroupStartVideoAnnouncesEnabledWithoutUpgradeHandshake(t *testing.T) {
	eng, call, sent := testEngineWithGroupCall("video")
	if err := call.StartVideo(); err != nil {
		t.Fatalf("StartVideo: %v", err)
	}
	if len(*sent) != 1 {
		t.Fatalf("sent %d stanzas, want 1", len(*sent))
	}
	video := (*sent)[0].GetChildren()[0]
	if video.AttrGetter().Int("state") != signaling.VideoStateEnabled {
		t.Fatalf("group StartVideo sent state %v, want %d (enabled), not an upgrade request", video.Attrs["state"], signaling.VideoStateEnabled)
	}
	if to := (*sent)[0].AttrGetter().JID("to"); to.Server != "call" {
		t.Fatalf("group video state to %v, want the call JID", to)
	}
	if active, gated := senderVideoState(eng.calls["CID"].videoTx); !active || gated {
		t.Fatalf("group sender active:%v gated:%v, want active and ungated", active, gated)
	}
	if !call.IsSendingVideo() {
		t.Fatal("call not marked as sending video")
	}
}

func TestAudioGroupStartVideoIsRefused(t *testing.T) {
	_, call, sent := testEngineWithGroupCall("audio")
	if err := call.StartVideo(); err == nil {
		t.Fatal("StartVideo in an audio group succeeded")
	}
	if len(*sent) != 0 {
		t.Fatalf("audio group StartVideo sent %d stanzas", len(*sent))
	}
}
