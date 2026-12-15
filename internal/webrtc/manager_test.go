package webrtc

import (
	"context"
	"strings"
	"testing"

	pion "github.com/pion/webrtc/v4"

	"github.com/honey-raccoon/pixel-kvm/internal/camera"
)

func TestHandleOfferNegotiation(t *testing.T) {
	ctrl := camera.NewController("mock", "auto", 10, "")
	mgr, err := NewManager(ctrl)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	defer mgr.Close()

	// Create a client PeerConnection requesting recvonly video.
	clientPC, err := pion.NewPeerConnection(pion.Configuration{})
	if err != nil {
		t.Fatalf("client NewPeerConnection failed: %v", err)
	}
	defer clientPC.Close()

	if _, err := clientPC.AddTransceiverFromKind(pion.RTPCodecTypeVideo, pion.RTPTransceiverInit{
		Direction: pion.RTPTransceiverDirectionRecvonly,
	}); err != nil {
		t.Fatalf("AddTransceiverFromKind failed: %v", err)
	}

	offer, err := clientPC.CreateOffer(nil)
	if err != nil {
		t.Fatalf("CreateOffer failed: %v", err)
	}
	if err := clientPC.SetLocalDescription(offer); err != nil {
		t.Fatalf("SetLocalDescription failed: %v", err)
	}

	ans, err := mgr.HandleOffer(context.Background(), OfferRequest{
		SDP:  offer.SDP,
		Type: offer.Type.String(),
	})
	if err != nil {
		t.Fatalf("HandleOffer failed: %v", err)
	}
	if ans.Type != "answer" {
		t.Fatalf("expected answer type, got %q", ans.Type)
	}
	if !strings.Contains(ans.SDP, "m=video") || !strings.Contains(ans.SDP, "VP8") {
		t.Fatalf("answer SDP missing VP8 video section:\n%s", ans.SDP)
	}
	if ans.DegradationPreference != camera.DegradationMaintainResolution {
		t.Fatalf("expected degradationPreference maintain-resolution, got %q", ans.DegradationPreference)
	}
	if mgr.ActivePeers() != 1 {
		t.Fatalf("expected 1 active peer, got %d", mgr.ActivePeers())
	}

	if err := clientPC.SetRemoteDescription(pion.SessionDescription{
		Type: pion.SDPTypeAnswer,
		SDP:  ans.SDP,
	}); err != nil {
		t.Fatalf("client SetRemoteDescription failed: %v", err)
	}

	if err := mgr.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if mgr.ActivePeers() != 0 {
		t.Fatalf("expected 0 active peers after Close, got %d", mgr.ActivePeers())
	}
}
