package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/honey-raccoon/pixel-kvm/internal/auth"
	"github.com/honey-raccoon/pixel-kvm/internal/camera"
	"github.com/honey-raccoon/pixel-kvm/internal/hid"
	"github.com/honey-raccoon/pixel-kvm/internal/netutil"
	"github.com/honey-raccoon/pixel-kvm/internal/server"
	"github.com/honey-raccoon/pixel-kvm/internal/webrtc"
)

func main() {
	var (
		listen          = flag.String("listen", ":8443", "HTTP/HTTPS listen address (host:port)")
		bindTailscale   = flag.Bool("bind-tailscale", false, "Auto-detect and bind to Tailscale IPv4 (100.64.0.0/10 on tailscale0/tun0)")
		token           = flag.String("token", os.Getenv("PIXEL_KVM_TOKEN"), "Bearer auth token (or set PIXEL_KVM_TOKEN)")
		devInsecure     = flag.Bool("dev-insecure", false, "Allow starting without a Bearer token (local development only)")
		tlsCert         = flag.String("tls-cert", "", "Path to TLS server certificate PEM")
		tlsKey          = flag.String("tls-key", "", "Path to TLS server private key PEM")
		tlsClientCA     = flag.String("tls-client-ca", "", "Path to client CA PEM for mutual TLS (mTLS)")
		hidKbd          = flag.String("hid-kbd", "/dev/hidg0", "USB ConfigFS HID keyboard device path")
		hidMouse        = flag.String("hid-mouse", "/dev/hidg1", "USB ConfigFS HID mouse device path")
		mockHID         = flag.Bool("mock-hid", false, "Use in-memory mock HID sink instead of /dev/hidg0 and /dev/hidg1")
		cameraBackend   = flag.String("camera-backend", "bridge", "Camera video backend: bridge, ffmpeg, or mock")
		mockCamera      = flag.Bool("mock-camera", false, "Shorthand for --camera-backend=mock (synthetic UEFI/BIOS feed)")
		cameraInput     = flag.String("camera-input", "", "Input URL or device for ffmpeg backend (e.g. http://127.0.0.1:18080/stream)")
		cameraBridgeURL = flag.String("camera-bridge-url", "http://127.0.0.1:18080", "Localhost URL of Android Camera2 bridge")
		resolution      = flag.String("resolution", camera.DefaultResolution, "Initial camera resolution (auto, 2160p, 1440p, 1080p, 720p)")
		fps             = flag.Int("fps", camera.DefaultFPS, "Initial target FPS (5, 10, 15, 20, 30)")
		idleRelease     = flag.Duration("idle-release", 30*time.Second, "Key-Release Watchdog idle timeout")
	)
	flag.Parse()

	// 1. Validate authentication & optional mTLS
	authCfg := auth.Config{
		Token:       *token,
		DevInsecure: *devInsecure,
		TLSCertFile: *tlsCert,
		TLSKeyFile:  *tlsKey,
		TLSClientCA: *tlsClientCA,
	}
	authenticator, err := auth.New(authCfg)
	if err != nil {
		log.Fatalf("[pixel-kvm] auth error: %v", err)
	}
	tlsCfg, err := authCfg.BuildTLSConfig()
	if err != nil {
		log.Fatalf("[pixel-kvm] tls error: %v", err)
	}

	// 2. Resolve Tailscale-only or explicit listen address
	listenRes, err := netutil.ResolveListenAddr(*listen, *bindTailscale)
	if err != nil {
		log.Fatalf("[pixel-kvm] listen address error: %v", err)
	}
	if listenRes.Warning != "" {
		log.Printf("[pixel-kvm] WARN: %s", listenRes.Warning)
	}

	// 3. Initialize HID writer (/dev/hidg0 + /dev/hidg1 or --mock-hid)
	var (
		hidWriter hid.Writer
		mockSink  *hid.MockWriter
		hidMode   = "device"
	)
	if *mockHID {
		mockSink = hid.NewMockWriter(2000)
		hidWriter = mockSink
		hidMode = "mock"
		log.Printf("[pixel-kvm] HID mode: mock (in-memory sink)")
	} else {
		dw, err := hid.OpenDevices(*hidKbd, *hidMouse)
		if err != nil {
			log.Fatalf("[pixel-kvm] failed to open HID devices (%s, %s): %v", *hidKbd, *hidMouse, err)
		}
		hidWriter = dw
		log.Printf("[pixel-kvm] HID mode: device (%s, %s)", *hidKbd, *hidMouse)
	}
	defer func() {
		if err := hidWriter.Close(); err != nil {
			log.Printf("[pixel-kvm] HID close error: %v", err)
		}
	}()

	// 4. Initialize Resolution-First Camera Controller, Video Source & Pion WebRTC Manager
	backend := *cameraBackend
	if *mockCamera {
		backend = "mock"
	}
	bridgeURL := *cameraBridgeURL
	if backend == "mock" {
		bridgeURL = ""
	}
	camCtrl := camera.NewController(backend, *resolution, *fps, bridgeURL)

	var videoSrc camera.VideoSource
	switch backend {
	case "mock":
		videoSrc = camera.NewMockSource(camCtrl)
	case "ffmpeg", "bridge":
		videoSrc = camera.NewFFmpegSource(camCtrl, *cameraInput, bridgeURL)
	default:
		log.Fatalf("[pixel-kvm] unknown --camera-backend %q (valid: mock, ffmpeg, bridge)", backend)
	}

	rtcMgr, err := webrtc.NewManager(camCtrl)
	if err != nil {
		log.Fatalf("[pixel-kvm] webrtc manager init failed: %v", err)
	}
	defer rtcMgr.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		if err := videoSrc.Start(ctx, rtcMgr.VideoTrack()); err != nil && ctx.Err() == nil {
			log.Printf("[pixel-kvm] video source stopped: %v", err)
		}
	}()

	// 5. Start HTTP/HTTPS Server
	kvmServer := server.New(server.Options{
		Auth:          authenticator,
		HIDWriter:     hidWriter,
		MockHID:       mockSink,
		CameraCtrl:    camCtrl,
		VideoSource:   videoSrc,
		WebRTC:        rtcMgr,
		IdleRelease:   *idleRelease,
		TailscaleIP:   listenRes.TailscaleIP,
		TailscaleBind: listenRes.BoundToTS,
		HIDMode:       hidMode,
		CameraBackend: backend,
	})

	httpSrv := &http.Server{
		Addr:              listenRes.ListenAddr,
		Handler:           kvmServer.Handler(),
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		<-ctx.Done()
		log.Printf("[pixel-kvm] shutting down cleanly and releasing all HID keys...")
		_ = hidWriter.ReleaseAll()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
	}()

	scheme := "http"
	if tlsCfg != nil {
		scheme = "https"
	}
	ctrlNow := camCtrl.Get()
	log.Printf("[pixel-kvm] listening on %s://%s (tailscale=%v, camera=%s %s %dx%d@%dfps %s, auth=%v)",
		scheme, listenRes.ListenAddr, listenRes.BoundToTS, backend,
		ctrlNow.Resolution, ctrlNow.Width, ctrlNow.Height, ctrlNow.FPS,
		ctrlNow.DegradationPreference, authenticator.Enabled(),
	)

	var serveErr error
	if tlsCfg != nil {
		serveErr = httpSrv.ListenAndServeTLS(*tlsCert, *tlsKey)
	} else {
		serveErr = httpSrv.ListenAndServe()
	}
	if serveErr != nil && serveErr != http.ErrServerClosed {
		log.Fatalf("[pixel-kvm] server error: %v", serveErr)
	}
}
