package netutil

import (
	"errors"
	"net"
	"strings"
	"testing"
)

func TestIsTailscaleIPv4(t *testing.T) {
	cases := []struct {
		ip   string
		want bool
	}{
		{"100.64.0.1", true},
		{"100.100.100.100", true},
		{"100.127.255.254", true},
		{"100.63.255.255", false},
		{"100.128.0.1", false},
		{"192.168.42.129", false},
		{"10.0.0.1", false},
		{"127.0.0.1", false},
		{"fd7a:115c:a1e0::1", false},
	}
	for _, tc := range cases {
		got := IsTailscaleIPv4(net.ParseIP(tc.ip))
		if got != tc.want {
			t.Errorf("IsTailscaleIPv4(%s) = %v, want %v", tc.ip, got, tc.want)
		}
	}
}

func TestDetectTailscaleIPv4Priority(t *testing.T) {
	ifaces := []InterfaceAddrs{
		{Name: "wlan0", Up: true, Addrs: []net.IP{net.ParseIP("192.168.1.50")}},
		{Name: "rndis0", Up: true, Addrs: []net.IP{net.ParseIP("192.168.42.129")}},
		{Name: "tun0", Up: true, Addrs: []net.IP{net.ParseIP("100.88.12.34")}},
		{Name: "tailscale0", Up: true, Addrs: []net.IP{net.ParseIP("100.99.45.67")}},
	}
	got, err := DetectTailscaleIPv4FromInterfaces(ifaces)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "100.99.45.67" {
		t.Fatalf("got %s, want 100.99.45.67 (tailscale0 priority)", got)
	}

	// Android VPN uses tun0
	androidIfaces := []InterfaceAddrs{
		{Name: "wlan0", Up: true, Addrs: []net.IP{net.ParseIP("192.168.1.50")}},
		{Name: "tun0", Up: true, Addrs: []net.IP{net.ParseIP("100.77.8.9")}},
	}
	got, err = DetectTailscaleIPv4FromInterfaces(androidIfaces)
	if err != nil {
		t.Fatalf("unexpected error for tun0: %v", err)
	}
	if got != "100.77.8.9" {
		t.Fatalf("got %s, want 100.77.8.9", got)
	}

	// Down interface should be ignored
	downIfaces := []InterfaceAddrs{
		{Name: "tailscale0", Up: false, Addrs: []net.IP{net.ParseIP("100.99.45.67")}},
	}
	if _, err := DetectTailscaleIPv4FromInterfaces(downIfaces); err == nil {
		t.Fatal("expected error when tailscale0 is down")
	}
}

func TestResolveListenAddr(t *testing.T) {
	// Tailscale detected
	res, err := ResolveListenAddrWithDetector(":8443", true, func() (string, error) {
		return "100.101.102.103", nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ListenAddr != "100.101.102.103:8443" || !res.BoundToTS || res.TailscaleIP != "100.101.102.103" {
		t.Fatalf("unexpected resolve result: %+v", res)
	}

	// Tailscale missing -> safe fallback to loopback instead of wildcard
	res, err = ResolveListenAddrWithDetector(":8443", true, func() (string, error) {
		return "", errors.New("no tailscale0")
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ListenAddr != "127.0.0.1:8443" || res.BoundToTS || !strings.Contains(res.Warning, "falling back") {
		t.Fatalf("expected clean loopback fallback with warning, got: %+v", res)
	}

	// Explicit --listen without --bind-tailscale
	res, err = ResolveListenAddrWithDetector("127.0.0.1:9443", false, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ListenAddr != "127.0.0.1:9443" || res.BoundToTS {
		t.Fatalf("unexpected explicit listen result: %+v", res)
	}
}
