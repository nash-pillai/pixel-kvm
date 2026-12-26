package main

import (
	"net"
	"net/netip"
	"testing"
)

func TestForwardable(t *testing.T) {
	var own []net.Addr
	for _, s := range []string{"127.0.0.1/8", "10.90.150.213/17", "2610:148:205a:8000::5/64"} {
		ip, n, err := net.ParseCIDR(s)
		if err != nil {
			t.Fatal(err)
		}
		own = append(own, &net.IPNet{IP: ip, Mask: n.Mask})
	}
	for ip, want := range map[string]bool{
		"1.1.1.1":               true,
		"2606:4700:4700::1111":  true,
		"127.0.0.1":             false,
		"::1":                   false,
		"::ffff:127.0.0.1":      false,
		"0.0.0.0":               false,
		"10.90.150.213":         false,
		"192.168.1.1":           false,
		"169.254.1.1":           false,
		"fe80::1":               false,
		"224.0.0.1":             false,
		"255.255.255.255":       false,
		"100.74.172.72":         false,
		"100.100.100.100":       false,
		"fd7a:115c:a1e0::1":     false,
		"2610:148:205a:8000::5": false, // the phone's own public address
		"2610:148:205a:8000::9": false, // its neighbours
	} {
		if got := forwardable(netip.MustParseAddr(ip), own); got != want {
			t.Errorf("forwardable(%s) = %v, want %v", ip, got, want)
		}
	}
	if forwardable(netip.MustParseAddr("1.1.1.1"), []net.Addr{nil}) {
		t.Error("must refuse everything when the phone's addresses are unknown")
	}
}
