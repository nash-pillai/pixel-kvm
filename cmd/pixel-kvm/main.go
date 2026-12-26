// pixel-kvm turns a rooted Android phone into a USB KVM reachable only over Tailscale.
//
// On the phone it (1) adds a boot keyboard + mouse to Android's USB gadget,
// (2) joins your tailnet as its own node with tsnet (no Tailscale app needed),
// and (3) serves a web UI that streams the camera bridge app's MJPEG feed and
// forwards keyboard/mouse input. Only the tailnet user who logged the node in
// (plus any --allow users) can connect.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/tsnet"

	"github.com/nash-pillai/pixel-kvm/internal/bridge"
	"github.com/nash-pillai/pixel-kvm/internal/drive"
	"github.com/nash-pillai/pixel-kvm/internal/hid"
	"github.com/nash-pillai/pixel-kvm/internal/server"
	"github.com/nash-pillai/pixel-kvm/internal/sysinfo"
)

func main() {
	var (
		dev       = flag.String("dev", "", "Local dev mode: serve on this address (e.g. 127.0.0.1:8080) with mock HID and camera, no Tailscale")
		stateDir  = flag.String("state-dir", "/data/adb/pixel-kvm", "Directory for Tailscale state")
		hostname  = flag.String("hostname", "pixel-kvm", "Tailscale machine name")
		allow     = flag.String("allow", "", "Comma-separated extra Tailscale logins allowed to connect (the node's owner is always allowed); '*' allows the whole tailnet")
		gadgetDir = flag.String("gadget", "/config/usb_gadget/g1", "configfs USB gadget to add HID functions to")
		noMTP     = flag.Bool("no-mtp", false, "Remove Android's file-transfer (MTP/PTP) function from USB; needed on phones whose kernel breaks it, like the LG V35")
		bridgeURL = flag.String("bridge-url", "http://127.0.0.1:18080", "Camera bridge app address")
		bridgeAPK = flag.String("bridge-apk", "", "Camera bridge APK to install/update automatically (the module passes its copy)")
		adbPort   = flag.Int("adb-port", 5555, "Expose adb on this tailnet port (0 disables); same access rules as the web UI")
		exitNode  = flag.Bool("exit-node", false, "Offer this phone as a Tailscale exit node (approve it in the admin console)")
		idle      = flag.Duration("idle-release", 30*time.Second, "Release held keys after this long without input")
	)
	flag.Parse()
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if *dev != "" {
		runDev(ctx, *dev, *idle)
		return
	}

	if *exitNode && needPrivateEtc() {
		log.Printf("[exit-node] %v; DNS won't work for devices using this exit node", enterPrivateEtc(*stateDir))
	}

	// Go's Linux build doesn't look where Android keeps CA certs (Android 14+
	// moved them to the conscrypt APEX); without them the Let's Encrypt cert for
	// :443 can't be fetched.
	if os.Getenv("SSL_CERT_DIR") == "" {
		dirs := "/system/etc/security/cacerts"
		if _, err := os.Stat("/apex/com.android.conscrypt/cacerts"); err == nil {
			dirs = "/apex/com.android.conscrypt/cacerts:" + dirs
		}
		os.Setenv("SSL_CERT_DIR", dirs)
	}
	// Android has no /etc/resolv.conf; give Go's resolver a real DNS server.
	// (With --exit-node there is one, but it's for Tailscale's DNS proxy.)
	if _, err := os.Stat(resolvConf); err != nil || os.Getenv(privateEtcEnv) != "" {
		net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, "1.1.1.1:53")
		}}
	}
	// Tailscale panics if it finds nowhere to keep its log state, which happens
	// on phones where / is read-only and TMPDIR is unset (seen on Android 9).
	if os.Getenv("TS_LOGS_DIR") == "" {
		dir := filepath.Join(*stateDir, "tailscale")
		if err := os.MkdirAll(dir, 0o700); err == nil {
			os.Setenv("TS_LOGS_DIR", dir)
		}
	}
	holdWakelock()
	go sysinfo.LimitCharge(ctx)

	// Before touching HID: enabling adb over TCP may re-bind the USB gadget.
	adbOK := true
	if err := setupADBTCP(*adbPort); err != nil {
		log.Printf("[adb] %v; remote adb disabled", err)
		adbOK = false
	}

	g := hid.Gadget{Root: *gadgetDir, NoMTP: *noMTP}
	kbd, mouse, err := g.Ensure()
	if err != nil {
		log.Fatalf("USB gadget: %v", err)
	}
	w, err := hid.OpenDevices(kbd, mouse)
	if err != nil {
		log.Fatalf("HID: %v", err)
	}
	defer w.Close()
	log.Printf("HID keyboard %s, mouse %s", kbd, mouse)
	go keepGadget(ctx, g)

	ts := &tsnet.Server{
		Hostname: *hostname,
		Dir:      filepath.Join(*stateDir, "tailscale"),
		AuthKey:  os.Getenv("TS_AUTHKEY"),
		Logf:     func(string, ...any) {}, // tsnet is very chatty
		UserLogf: func(f string, a ...any) {
			msg := fmt.Sprintf(f, a...)
			log.Print("tailscale: " + msg)
			if i := strings.Index(msg, "https://login.tailscale.com/"); i >= 0 {
				_ = os.WriteFile(filepath.Join(*stateDir, "login-url"), []byte(strings.Fields(msg[i:])[0]+"\n"), 0o600)
			}
		},
	}
	defer ts.Close()
	if err := ts.Start(); err != nil {
		log.Fatalf("tailscale: %v", err)
	}
	if *exitNode {
		if err := forwardInternet(ts); err != nil {
			log.Printf("[exit-node] %v; not offering an exit node", err)
			*exitNode = false
		}
	}
	lc, err := ts.LocalClient()
	if err != nil {
		log.Fatalf("tailscale: %v", err)
	}
	st, err := ts.Up(ctx) // blocks until logged in; prints the login URL first
	if err != nil {
		log.Fatalf("tailscale: %v", err)
	}
	_ = os.Remove(filepath.Join(*stateDir, "login-url"))
	ips := st.TailscaleIPs
	fqdn := strings.TrimSuffix(st.Self.DNSName, ".")
	log.Printf("tailscale up: http://%s/ (%v)", fqdn, ips)

	if err := setExitNode(ctx, lc, *exitNode); err != nil {
		log.Printf("[exit-node] %v", err)
	}

	allowed := splitList(*allow)
	authz := authorizer(lc, allowed)
	if *adbPort > 0 && adbOK {
		go serveADB(ctx, ts, *adbPort, authz)
	}
	br := bridge.New(*bridgeURL, bridge.AndroidStarter(*bridgeAPK, *stateDir))
	health := sysinfo.New()
	if err := drive.AllowKernelRead(); err != nil {
		log.Printf("[drive] %v; the target will get read errors from the virtual drive", err)
	}
	cdLUN, diskLUN := g.StorageLUNs()
	drv, err := drive.New(cdLUN, diskLUN, filepath.Join(*stateDir, "images"))
	if err != nil {
		log.Printf("[drive] disabled: %v", err)
		drv = nil
	}
	h := server.Handler(server.Options{
		HID:         w,
		Bridge:      br,
		Drive:       drv,
		IdleRelease: *idle,
		Authorize:   func(r *http.Request) (string, error) { return authz(r.Context(), r.RemoteAddr) },
		AllowHost: func(host string) bool {
			if ip := net.ParseIP(host); ip != nil {
				return true // literal tailnet IPs can't be DNS-rebound
			}
			return strings.EqualFold(host, *hostname) || strings.EqualFold(host, fqdn)
		},
		Status: func() map[string]any {
			return map[string]any{"hostname": fqdn, "usbHost": g.HostState(), "hid": g.Linked(), "system": health.Read()}
		},
	})

	ln, err := ts.Listen("tcp", ":80")
	if err != nil {
		log.Fatalf("listen: %v", err)
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		// HTTPS works only if HTTPS certificates are enabled for the tailnet.
		if tln, err := ts.ListenTLS("tcp", ":443"); err == nil {
			_ = srv.Serve(tln)
		}
	}()
	go func() { <-ctx.Done(); _ = srv.Close() }()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("serve: %v", err)
	}
	_ = w.ReleaseAll()
}

// authorizer allows the node's owner, anyone in allowed, or everyone if allowed
// has "*". It returns the caller's login name.
func authorizer(lc *local.Client, allowed []string) func(ctx context.Context, remoteAddr string) (string, error) {
	return func(ctx context.Context, remoteAddr string) (string, error) {
		who, err := lc.WhoIs(ctx, remoteAddr)
		if err != nil {
			return "", fmt.Errorf("unknown tailnet peer: %w", err)
		}
		login := who.UserProfile.LoginName
		if slices.Contains(allowed, "*") || slices.Contains(allowed, strings.ToLower(login)) {
			return login, nil
		}
		st, err := lc.StatusWithoutPeers(ctx)
		if err == nil && st.Self != nil && who.Node.User == st.Self.UserID && !who.Node.IsTagged() {
			return login, nil
		}
		return "", fmt.Errorf("%s is not allowed (add with --allow)", login)
	}
}

// keepGadget re-adds the HID functions if Android's USB HAL rebuilds the gadget
// (e.g. after toggling USB modes in Settings).
func keepGadget(ctx context.Context, g hid.Gadget) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if !g.Ready() {
				log.Printf("Android changed the USB functions; re-adding ours")
				if _, _, err := g.Ensure(); err != nil {
					log.Printf("USB gadget: %v", err)
				}
			}
		}
	}
}

// holdWakelock keeps the CPU awake so the KVM stays reachable with the screen off.
func holdWakelock() {
	if err := os.WriteFile("/sys/power/wake_lock", []byte("pixel_kvm"), 0o644); err != nil {
		log.Printf("wakelock: %v", err)
	}
}

func runDev(ctx context.Context, addr string, idle time.Duration) {
	mock := hid.NewMockWriter(2000)
	mockLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	br := bridge.New("http://"+mockLn.Addr().String(), nil)
	go http.Serve(mockLn, bridge.NewMock(br.Key))
	health := &sysinfo.Sampler{DataPath: "/"}
	tmp, err := os.MkdirTemp("", "pixel-kvm-dev")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	cdLUN, diskLUN, err := drive.MockLUNs(tmp)
	if err != nil {
		log.Fatal(err)
	}
	drv, err := drive.New(cdLUN, diskLUN, filepath.Join(tmp, "images"))
	if err != nil {
		log.Fatal(err)
	}
	h := server.Handler(server.Options{
		HID: mock, MockHID: mock, Bridge: br, Drive: drv, IdleRelease: idle,
		AllowHost: func(host string) bool { return host == "localhost" || net.ParseIP(host) != nil },
		Status: func() map[string]any {
			return map[string]any{"hostname": "dev", "usbHost": "mock", "hid": true, "system": health.Read()}
		},
	})
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); _ = srv.Close() }()
	log.Printf("dev mode: http://%s/ (mock HID + camera)", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.ToLower(strings.TrimSpace(p)); p != "" {
			out = append(out, p)
		}
	}
	return out
}
