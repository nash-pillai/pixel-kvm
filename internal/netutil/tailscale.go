package netutil

import (
	"fmt"
	"net"
	"strings"
)

// tailscaleCIDR is RFC 6598 Carrier-Grade NAT (100.64.0.0/10) used by Tailscale IPv4.
var tailscaleCIDR = mustParseCIDR("100.64.0.0/10")

func mustParseCIDR(cidr string) *net.IPNet {
	_, n, err := net.ParseCIDR(cidr)
	if err != nil {
		panic(err)
	}
	return n
}

// InterfaceAddrs represents a network interface and its assigned IP addresses.
// Exposed for deterministic unit testing without depending on host interfaces.
type InterfaceAddrs struct {
	Name  string
	Up    bool
	Addrs []net.IP
}

// IsTailscaleIPv4 reports whether ip is an IPv4 address in Tailscale's 100.64.0.0/10 range.
func IsTailscaleIPv4(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	return tailscaleCIDR.Contains(v4)
}

// DetectTailscaleIPv4 inspects the host's active network interfaces and returns the
// Tailscale IPv4 address (preferring tailscale0, then tun0, then any up interface
// carrying a 100.64.0.0/10 address).
func DetectTailscaleIPv4() (string, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "", fmt.Errorf("list network interfaces: %w", err)
	}
	var list []InterfaceAddrs
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		var ips []net.IP
		for _, a := range addrs {
			switch v := a.(type) {
			case *net.IPNet:
				ips = append(ips, v.IP)
			case *net.IPAddr:
				ips = append(ips, v.IP)
			}
		}
		list = append(list, InterfaceAddrs{
			Name:  iface.Name,
			Up:    iface.Flags&net.FlagUp != 0,
			Addrs: ips,
		})
	}
	return DetectTailscaleIPv4FromInterfaces(list)
}

// DetectTailscaleIPv4FromInterfaces selects the best Tailscale IPv4 from a slice of interfaces.
func DetectTailscaleIPv4FromInterfaces(ifaces []InterfaceAddrs) (string, error) {
	// Priority 1: explicit tailscale* interface
	for _, iface := range ifaces {
		if !iface.Up {
			continue
		}
		if strings.HasPrefix(iface.Name, "tailscale") {
			for _, ip := range iface.Addrs {
				if IsTailscaleIPv4(ip) {
					return ip.To4().String(), nil
				}
			}
		}
	}
	// Priority 2: Android VPN tunnel interface (tun0 / tun*)
	for _, iface := range ifaces {
		if !iface.Up {
			continue
		}
		if strings.HasPrefix(iface.Name, "tun") {
			for _, ip := range iface.Addrs {
				if IsTailscaleIPv4(ip) {
					return ip.To4().String(), nil
				}
			}
		}
	}
	// Priority 3: any active interface with a 100.64.0.0/10 IPv4 address
	for _, iface := range ifaces {
		if !iface.Up {
			continue
		}
		for _, ip := range iface.Addrs {
			if IsTailscaleIPv4(ip) {
				return ip.To4().String(), nil
			}
		}
	}
	return "", fmt.Errorf("no active Tailscale IPv4 (100.64.0.0/10) found on tailscale0/tun0 or host interfaces")
}

// ResolveResult describes the resolved listen address and Tailscale binding outcome.
type ResolveResult struct {
	ListenAddr  string
	TailscaleIP string
	BoundToTS   bool
	Warning     string
}

// ResolveListenAddr resolves the HTTP/HTTPS bind address.
// When bindTailscale is true, it replaces the host portion of listen with the detected
// Tailscale IPv4 address. If no Tailscale interface is active, it falls back cleanly
// to listen (or 127.0.0.1:<port> if listen had an empty/wildcard host) and populates Warning.
func ResolveListenAddr(listen string, bindTailscale bool) (ResolveResult, error) {
	return ResolveListenAddrWithDetector(listen, bindTailscale, DetectTailscaleIPv4)
}

// ResolveListenAddrWithDetector is the testable version of ResolveListenAddr.
func ResolveListenAddrWithDetector(listen string, bindTailscale bool, detect func() (string, error)) (ResolveResult, error) {
	if strings.TrimSpace(listen) == "" {
		listen = ":8443"
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return ResolveResult{}, fmt.Errorf("invalid listen address %q: %w", listen, err)
	}
	if !bindTailscale {
		return ResolveResult{
			ListenAddr: listen,
			BoundToTS:  false,
		}, nil
	}

	tsIP, err := detect()
	if err == nil && tsIP != "" {
		return ResolveResult{
			ListenAddr:  net.JoinHostPort(tsIP, port),
			TailscaleIP: tsIP,
			BoundToTS:   true,
		}, nil
	}

	fallback := listen
	if host == "" || host == "0.0.0.0" || host == "::" {
		fallback = net.JoinHostPort("127.0.0.1", port)
	}
	return ResolveResult{
		ListenAddr: fallback,
		BoundToTS:  false,
		Warning:    fmt.Sprintf("Tailscale IPv4 not detected (%v); falling back to %s", err, fallback),
	}, nil
}
