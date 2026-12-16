package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"tailscale.com/tsnet"
)

// serveADB makes adb reachable at <hostname>:port on the tailnet by forwarding
// connections from authorized users to adbd's loopback TCP port (see
// setupADBTCP). adb's own RSA key check still applies on top.
func serveADB(ctx context.Context, ts *tsnet.Server, port int, authz func(context.Context, string) (string, error)) {
	go keepFirewall(ctx, port)
	ln, err := ts.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		log.Printf("[adb] listen: %v", err)
		return
	}
	go func() { <-ctx.Done(); ln.Close() }()
	log.Printf("[adb] adb connect <this host>:%d", port)
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			user, err := authz(ctx, c.RemoteAddr().String())
			if err != nil {
				log.Printf("[adb] denied %s: %v", c.RemoteAddr(), err)
				return
			}
			up, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 3*time.Second)
			if err != nil {
				log.Printf("[adb] adbd: %v", err)
				return
			}
			defer up.Close()
			log.Printf("[adb] %s connected", user)
			done := make(chan struct{}, 2)
			go func() { io.Copy(up, c); done <- struct{}{} }()
			go func() { io.Copy(c, up); done <- struct{}{} }()
			<-done
			log.Printf("[adb] %s disconnected", user)
		}()
	}
}

const adbPortProp = "persist.adb.tcp.port"

// setupADBTCP makes adbd also listen on TCP port (in addition to USB) and
// firewalls that port to loopback only, since adbd binds every interface
// including Wi-Fi. port 0 turns it back off (from the next adbd restart).
//
// The port is stored in a persistent property so adbd listens from boot. Only
// the very first time does adbd need a restart, which makes Android's USB HAL
// re-bind the gadget. That must happen before any HID device is touched (see
// hid.DeviceWriter), so call this before setting up HID.
func setupADBTCP(port int) error {
	if port == 0 {
		out, _ := exec.Command("getprop", adbPortProp).Output()
		if old, _ := strconv.Atoi(strings.TrimSpace(string(out))); old > 0 {
			// Keep it closed until adbd restarts without TCP.
			_ = firewall(old)
			_ = exec.Command("setprop", adbPortProp, "0").Run()
		}
		return nil
	}
	// Firewall first so adbd is never reachable from Wi-Fi, even briefly.
	if err := firewall(port); err != nil {
		return fmt.Errorf("firewall: %w", err)
	}
	if adbListening(port) {
		return nil
	}
	log.Printf("[adb] enabling adbd on TCP port %d (restarts adbd once)", port)
	for _, args := range [][]string{
		{"setprop", adbPortProp, strconv.Itoa(port)},
		{"setprop", "ctl.restart", "adbd"},
	} {
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			return fmt.Errorf("%v: %v: %s", args, err, out)
		}
	}
	for i := 0; i < 50; i++ {
		if adbListening(port) {
			// Give the USB HAL time to finish re-binding the gadget.
			time.Sleep(3 * time.Second)
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("adbd did not start listening on port %d", port)
}

func adbListening(port int) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// firewall drops TCP to port on every interface except loopback (IPv4 + IPv6).
func firewall(port int) error {
	rule := []string{"INPUT", "-p", "tcp", "--dport", strconv.Itoa(port), "!", "-i", "lo", "-j", "DROP"}
	for _, ipt := range []string{"iptables", "ip6tables"} {
		if exec.Command(ipt, append([]string{"-w", "-C"}, rule...)...).Run() == nil {
			continue
		}
		if out, err := exec.Command(ipt, append([]string{"-w", "-I"}, rule...)...).CombinedOutput(); err != nil {
			return fmt.Errorf("%s: %v: %s", ipt, err, out)
		}
	}
	return nil
}

// keepFirewall re-applies the rule in case netd rebuilds the tables.
func keepFirewall(ctx context.Context, port int) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := firewall(port); err != nil {
				log.Printf("[adb] firewall: %v", err)
			}
		}
	}
}
