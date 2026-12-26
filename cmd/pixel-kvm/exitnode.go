package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"syscall"

	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tsnet"
	"tailscale.com/types/nettype"
	"tailscale.com/wgengine/netstack"
)

const (
	resolvConf = "/etc/resolv.conf"
	// privateEtcEnv marks a process that already runs with its own /etc.
	privateEtcEnv = "PIXEL_KVM_PRIVATE_ETC"
)

// needPrivateEtc reports whether /etc/resolv.conf is missing. Tailscale needs
// it to answer DNS for the devices using this exit node, and Android has none.
func needPrivateEtc() bool {
	if os.Getenv(privateEtcEnv) != "" {
		return false
	}
	_, err := os.Stat(resolvConf)
	return err != nil
}

// enterPrivateEtc restarts this process (same PID) in its own mount namespace,
// where a resolv.conf is overlaid on /etc. The rest of the phone doesn't see
// it. It only returns on failure.
func enterPrivateEtc(stateDir string) error {
	dir := filepath.Join(stateDir, "etc")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	etc, err := filepath.EvalSymlinks("/etc")
	if err != nil {
		return err
	}
	// The namespace belongs to this thread, and exec keeps it. On failure the
	// thread stays locked, so no other goroutine runs in the half-made one.
	runtime.LockOSThread()
	if err := syscall.Unshare(syscall.CLONE_NEWNS); err != nil {
		return fmt.Errorf("unshare: %w", err)
	}
	if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("make mounts private: %w", err)
	}
	if err := syscall.Mount("tmpfs", dir, "tmpfs", 0, "mode=755,size=64k"); err != nil {
		return fmt.Errorf("mount tmpfs: %w", err)
	}
	if err := writeResolvConf(dir, "1.1.1.1"); err != nil {
		return err
	}
	if err := syscall.Mount("overlay", etc, "overlay", syscall.MS_RDONLY, "lowerdir="+dir+":"+etc); err != nil {
		return fmt.Errorf("overlay %s: %w", etc, err)
	}
	return fmt.Errorf("restart: %w", syscall.Exec(exe, os.Args, append(os.Environ(), privateEtcEnv+"="+dir)))
}

func writeResolvConf(dir, nameserver string) error {
	return os.WriteFile(filepath.Join(dir, "resolv.conf"), []byte("nameserver "+nameserver+"\n"), 0o644)
}

// setExitNode offers this phone as a Tailscale exit node, or withdraws the
// offer. The node must also be approved in the Tailscale admin console.
func setExitNode(ctx context.Context, lc *local.Client, on bool) error {
	if dir := os.Getenv(privateEtcEnv); on && dir != "" {
		// 100.100.100.100 makes Tailscale use the tailnet's own nameservers;
		// without any, keep the public one.
		if cfg, err := lc.DNSConfig(ctx); err != nil {
			log.Printf("[exit-node] tailnet DNS settings: %v; using 1.1.1.1", err)
		} else if len(cfg.Resolvers) > 0 {
			if err := writeResolvConf(dir, "100.100.100.100"); err != nil {
				return err
			}
		}
	}
	prefs, err := lc.GetPrefs(ctx)
	if err != nil {
		return err
	}
	if prefs.AdvertisesExitNode() == on {
		return nil
	}
	prefs.SetAdvertiseExitNode(on)
	_, err = lc.EditPrefs(ctx, &ipn.MaskedPrefs{
		Prefs:              ipn.Prefs{AdvertiseRoutes: prefs.AdvertiseRoutes},
		AdvertiseRoutesSet: true,
	})
	return err
}

// forwardInternet makes ts pass connections for internet addresses on to the
// internet. tsnet rejects everything not meant for the node itself, even when
// it offers an exit node. Call it right after ts.Start.
func forwardInternet(ts *tsnet.Server) error {
	ns, ok := ts.Sys().Netstack.Get().(*netstack.Impl)
	if !ok {
		return fmt.Errorf("unexpected Tailscale network stack %T", ts.Sys().Netstack.Get())
	}
	// Returning intercept=false selects netstack's own forwarding.
	tcp, udp := ns.GetTCPHandlerForFlow, ns.GetUDPHandlerForFlow
	ns.GetTCPHandlerForFlow = func(src, dst netip.AddrPort) (func(net.Conn), bool) {
		if forwardable(dst.Addr(), ownAddrs()) {
			return nil, false
		}
		return tcp(src, dst)
	}
	ns.GetUDPHandlerForFlow = func(src, dst netip.AddrPort) (func(nettype.ConnPacketConn), bool) {
		if forwardable(dst.Addr(), ownAddrs()) {
			return nil, false
		}
		return udp(src, dst)
	}
	return nil
}

// forwardable reports whether ip is out on the internet: not on the phone, its
// local network or the tailnet. The phone's own services (adbd, the camera
// app) trust local connections, so they must never be reachable this way.
func forwardable(ip netip.Addr, own []net.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || tsaddr.IsTailscaleIP(ip) || tsaddr.CGNATRange().Contains(ip) {
		return false
	}
	for _, a := range own {
		if n, ok := a.(*net.IPNet); !ok || n.Contains(ip.AsSlice()) {
			return false
		}
	}
	return true
}

// ownAddrs lists the phone's addresses and their subnets. If it can't, it
// returns an entry that makes forwardable refuse everything.
func ownAddrs() []net.Addr {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return []net.Addr{nil}
	}
	return addrs
}
