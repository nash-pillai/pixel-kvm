package webrtc

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	pion "github.com/pion/webrtc/v4"

	"github.com/honey-raccoon/pixel-kvm/internal/camera"
)

// OfferRequest is the JSON payload accepted by POST /api/webrtc/offer.
type OfferRequest struct {
	SDP  string `json:"sdp"`
	Type string `json:"type"`
}

// AnswerResponse is returned by POST /api/webrtc/offer.
type AnswerResponse struct {
	PeerID                string          `json:"peerId"`
	SDP                   string          `json:"sdp"`
	Type                  string          `json:"type"`
	DegradationPreference string          `json:"degradationPreference"`
	Controls              camera.Controls `json:"controls"`
}

// Manager coordinates Pion WebRTC peer connections sharing a single video track.
type Manager struct {
	videoTrack *pion.TrackLocalStaticSample
	ctrl       *camera.Controller
	iceServers []pion.ICEServer

	mu    sync.Mutex
	peers map[string]*pion.PeerConnection
}

// NewManager creates a WebRTC Manager with a shared VP8 video track.
func NewManager(ctrl *camera.Controller) (*Manager, error) {
	track, err := pion.NewTrackLocalStaticSample(
		pion.RTPCodecCapability{MimeType: pion.MimeTypeVP8},
		"pixel-kvm-video",
		"pixel-kvm",
	)
	if err != nil {
		return nil, fmt.Errorf("create VP8 video track: %w", err)
	}
	return &Manager{
		videoTrack: track,
		ctrl:       ctrl,
		// Over Tailscale, direct host candidates work without external STUN, so
		// default to empty ICE servers for zero external network leakage.
		iceServers: nil,
		peers:      make(map[string]*pion.PeerConnection),
	}, nil
}

// VideoTrack returns the shared local VP8 track fed by the active camera source.
func (m *Manager) VideoTrack() *pion.TrackLocalStaticSample {
	return m.videoTrack
}

// ActivePeers returns the count of currently tracked peer connections.
func (m *Manager) ActivePeers() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.peers)
}

// HandleOffer negotiates a WebRTC SDP offer and returns the gathered SDP answer.
func (m *Manager) HandleOffer(ctx context.Context, req OfferRequest) (AnswerResponse, error) {
	if req.SDP == "" {
		return AnswerResponse{}, fmt.Errorf("offer sdp is required")
	}
	sdpType := pion.SDPTypeOffer
	if req.Type != "" && req.Type != "offer" {
		return AnswerResponse{}, fmt.Errorf("expected sdp type 'offer', got %q", req.Type)
	}

	se := pion.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	api := pion.NewAPI(pion.WithSettingEngine(se))
	pc, err := api.NewPeerConnection(pion.Configuration{
		ICEServers: m.iceServers,
	})
	if err != nil {
		return AnswerResponse{}, fmt.Errorf("new peer connection: %w", err)
	}

	rtpSender, err := pc.AddTrack(m.videoTrack)
	if err != nil {
		_ = pc.Close()
		return AnswerResponse{}, fmt.Errorf("add video track: %w", err)
	}

	// Drain incoming RTCP packets so Pion interceptors (NACK/PLI/REMB) stay healthy.
	go func() {
		rtcpBuf := make([]byte, 1500)
		for {
			if _, _, readErr := rtpSender.Read(rtcpBuf); readErr != nil {
				return
			}
		}
	}()

	peerID := uuid.NewString()
	m.mu.Lock()
	m.peers[peerID] = pc
	m.mu.Unlock()

	pc.OnConnectionStateChange(func(state pion.PeerConnectionState) {
		switch state {
		case pion.PeerConnectionStateFailed, pion.PeerConnectionStateClosed:
			m.removePeer(peerID)
		}
	})

	if err := pc.SetRemoteDescription(pion.SessionDescription{
		Type: sdpType,
		SDP:  req.SDP,
	}); err != nil {
		m.removePeer(peerID)
		return AnswerResponse{}, fmt.Errorf("set remote description: %w", err)
	}

	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		m.removePeer(peerID)
		return AnswerResponse{}, fmt.Errorf("create answer: %w", err)
	}

	gatherComplete := pion.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		m.removePeer(peerID)
		return AnswerResponse{}, fmt.Errorf("set local description: %w", err)
	}

	select {
	case <-gatherComplete:
	case <-ctx.Done():
		m.removePeer(peerID)
		return AnswerResponse{}, ctx.Err()
	case <-time.After(5 * time.Second):
	}

	localDesc := pc.LocalDescription()
	if localDesc == nil {
		m.removePeer(peerID)
		return AnswerResponse{}, fmt.Errorf("local description unavailable")
	}

	var ctrl camera.Controls
	if m.ctrl != nil {
		ctrl = m.ctrl.Get()
	}

	return AnswerResponse{
		PeerID:                peerID,
		SDP:                   localDesc.SDP,
		Type:                  localDesc.Type.String(),
		DegradationPreference: camera.DegradationMaintainResolution,
		Controls:              ctrl,
	}, nil
}

func (m *Manager) removePeer(id string) {
	m.mu.Lock()
	pc, ok := m.peers[id]
	if ok {
		delete(m.peers, id)
	}
	m.mu.Unlock()
	if ok && pc != nil {
		_ = pc.Close()
	}
}

// Close terminates all active peer connections.
func (m *Manager) Close() error {
	m.mu.Lock()
	peers := make([]*pion.PeerConnection, 0, len(m.peers))
	for id, pc := range m.peers {
		peers = append(peers, pc)
		delete(m.peers, id)
	}
	m.mu.Unlock()

	for _, pc := range peers {
		_ = pc.Close()
	}
	return nil
}
