#!/usr/bin/env bash
# Phase 4: USB Tether NAT + Strict KVM Control-Plane Isolation
#
# Routes internet traffic from the USB tether interface (rndis0/ncm0) out through
# the upstream interface (wlan0 or rmnet_data0) via iptables MASQUERADE, while
# strictly DROPPING any traffic from the target PC destined to the Pixel KVM
# control port (default 8443) or local camera bridge ports.

set -euo pipefail

USB_IFACE="${USB_IFACE:-rndis0}"
UPSTREAM_IFACE="${UPSTREAM_IFACE:-wlan0}"
USB_SUBNET="${USB_SUBNET:-192.168.42.0/24}"
USB_IP="${USB_IP:-192.168.42.129/24}"
KVM_PORT="${KVM_PORT:-8443}"
CAMERA_BRIDGE_PORT="${CAMERA_BRIDGE_PORT:-18080}"
ACTION="enable"
DRY_RUN="${DRY_RUN:-0}"

usage() {
  cat <<EOF
Usage: $(basename "$0") [enable|disable] [options]

Options:
  --usb-iface IFACE       USB gadget network interface (default: rndis0; or ncm0)
  --upstream IFACE        Upstream internet interface (default: wlan0; e.g. rmnet_data0)
  --usb-ip CIDR           Static IP/prefix assigned to USB interface (default: 192.168.42.129/24)
  --usb-subnet CIDR       Subnet for NAT masquerading (default: 192.168.42.0/24)
  --kvm-port PORT         KVM control plane port to block from USB host (default: 8443)
  --dry-run               Print commands without executing
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    enable|disable)
      ACTION="$1"
      shift
      ;;
    --usb-iface)
      USB_IFACE="${2:-}"
      shift 2
      ;;
    --upstream)
      UPSTREAM_IFACE="${2:-}"
      shift 2
      ;;
    --usb-ip)
      USB_IP="${2:-}"
      shift 2
      ;;
    --usb-subnet)
      USB_SUBNET="${2:-}"
      shift 2
      ;;
    --kvm-port)
      KVM_PORT="${2:-}"
      shift 2
      ;;
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "ERROR: Unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

run_cmd() {
  if [[ "$DRY_RUN" == "1" ]]; then
    echo "[DRY-RUN] $*"
  else
    "$@"
  fi
}

if [[ "$DRY_RUN" != "1" && "$(id -u)" -ne 0 ]]; then
  echo "ERROR: Must run as root (or pass --dry-run)." >&2
  exit 1
fi

if [[ "$ACTION" == "enable" ]]; then
  echo "[pixel-kvm:tether-nat] Enabling NAT (${USB_IFACE} -> ${UPSTREAM_IFACE}) and isolating KVM port ${KVM_PORT}"

  # Bring up USB tether interface with static gateway IP
  run_cmd ip link set "${USB_IFACE}" up
  run_cmd ip addr replace "${USB_IP}" dev "${USB_IFACE}"

  # Enable IPv4 forwarding
  if [[ "$DRY_RUN" == "1" ]]; then
    echo "[DRY-RUN] echo 1 > /proc/sys/net/ipv4/ip_forward"
  else
    echo 1 > /proc/sys/net/ipv4/ip_forward
  fi

  # Strict isolation: DROP target PC attempts to reach KVM control plane or camera bridge
  run_cmd iptables -C INPUT -i "${USB_IFACE}" -p tcp --dport "${KVM_PORT}" -j DROP 2>/dev/null \
    || run_cmd iptables -I INPUT 1 -i "${USB_IFACE}" -p tcp --dport "${KVM_PORT}" -j DROP
  run_cmd iptables -C INPUT -i "${USB_IFACE}" -p udp --dport "${KVM_PORT}" -j DROP 2>/dev/null \
    || run_cmd iptables -I INPUT 1 -i "${USB_IFACE}" -p udp --dport "${KVM_PORT}" -j DROP
  run_cmd iptables -C INPUT -i "${USB_IFACE}" -p tcp --dport "${CAMERA_BRIDGE_PORT}" -j DROP 2>/dev/null \
    || run_cmd iptables -I INPUT 1 -i "${USB_IFACE}" -p tcp --dport "${CAMERA_BRIDGE_PORT}" -j DROP

  # NAT / MASQUERADE from USB tether subnet out through upstream interface
  run_cmd iptables -t nat -C POSTROUTING -s "${USB_SUBNET}" -o "${UPSTREAM_IFACE}" -j MASQUERADE 2>/dev/null \
    || run_cmd iptables -t nat -A POSTROUTING -s "${USB_SUBNET}" -o "${UPSTREAM_IFACE}" -j MASQUERADE

  # Allow forwarding between USB tether and upstream
  run_cmd iptables -C FORWARD -i "${USB_IFACE}" -o "${UPSTREAM_IFACE}" -j ACCEPT 2>/dev/null \
    || run_cmd iptables -A FORWARD -i "${USB_IFACE}" -o "${UPSTREAM_IFACE}" -j ACCEPT
  run_cmd iptables -C FORWARD -i "${UPSTREAM_IFACE}" -o "${USB_IFACE}" -m state --state RELATED,ESTABLISHED -j ACCEPT 2>/dev/null \
    || run_cmd iptables -A FORWARD -i "${UPSTREAM_IFACE}" -o "${USB_IFACE}" -m state --state RELATED,ESTABLISHED -j ACCEPT

  echo "[pixel-kvm:tether-nat] NAT enabled and KVM control plane isolated from ${USB_IFACE}."
else
  echo "[pixel-kvm:tether-nat] Disabling NAT rules for ${USB_IFACE}"
  run_cmd iptables -D INPUT -i "${USB_IFACE}" -p tcp --dport "${KVM_PORT}" -j DROP 2>/dev/null || true
  run_cmd iptables -D INPUT -i "${USB_IFACE}" -p udp --dport "${KVM_PORT}" -j DROP 2>/dev/null || true
  run_cmd iptables -D INPUT -i "${USB_IFACE}" -p tcp --dport "${CAMERA_BRIDGE_PORT}" -j DROP 2>/dev/null || true
  run_cmd iptables -t nat -D POSTROUTING -s "${USB_SUBNET}" -o "${UPSTREAM_IFACE}" -j MASQUERADE 2>/dev/null || true
  run_cmd iptables -D FORWARD -i "${USB_IFACE}" -o "${UPSTREAM_IFACE}" -j ACCEPT 2>/dev/null || true
  run_cmd iptables -D FORWARD -i "${UPSTREAM_IFACE}" -o "${USB_IFACE}" -m state --state RELATED,ESTABLISHED -j ACCEPT 2>/dev/null || true
  echo "[pixel-kvm:tether-nat] NAT rules removed."
fi
