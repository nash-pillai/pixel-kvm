#!/usr/bin/env bash
# On-demand toggle for Pixel KVM composite USB gadget + NAT isolation + wakelock.
# Works inside Magisk/KernelSU module directory or standalone from repository checkout.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_SCRIPTS="${SCRIPT_DIR}/../scripts"
if [[ ! -d "${REPO_SCRIPTS}" ]]; then
  REPO_SCRIPTS="${SCRIPT_DIR}/scripts"
fi

STATE_DIR="${PIXEL_KVM_STATE_DIR:-/data/adb/pixel-kvm}"
ACTION="${1:-status}"
shift || true

NET_MODE="rndis"
UPSTREAM_IFACE="wlan0"
KVM_PORT="8443"
DRY_RUN="${DRY_RUN:-0}"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --net)
      NET_MODE="${2:-rndis}"
      shift 2
      ;;
    --upstream)
      UPSTREAM_IFACE="${2:-wlan0}"
      shift 2
      ;;
    --kvm-port)
      KVM_PORT="${2:-8443}"
      shift 2
      ;;
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    *)
      echo "ERROR: Unknown option: $1" >&2
      exit 2
      ;;
  esac
done

EXTRA_FLAGS=()
if [[ "$DRY_RUN" == "1" ]]; then
  EXTRA_FLAGS+=(--dry-run)
fi

case "$ACTION" in
  on|enable)
    "${REPO_SCRIPTS}/usb-gadget-enable.sh" --net "${NET_MODE}" "${EXTRA_FLAGS[@]}"
    "${REPO_SCRIPTS}/tether-nat.sh" enable --usb-iface "${NET_MODE}0" --upstream "${UPSTREAM_IFACE}" --kvm-port "${KVM_PORT}" "${EXTRA_FLAGS[@]}"
    "${REPO_SCRIPTS}/power-manage.sh" wakelock-on "${EXTRA_FLAGS[@]}"
    if [[ "$DRY_RUN" != "1" ]]; then
      mkdir -p "${STATE_DIR}"
      echo "on" > "${STATE_DIR}/mode"
    fi
    ;;
  off|disable)
    "${REPO_SCRIPTS}/power-manage.sh" wakelock-off "${EXTRA_FLAGS[@]}"
    "${REPO_SCRIPTS}/tether-nat.sh" disable --usb-iface "${NET_MODE}0" --upstream "${UPSTREAM_IFACE}" --kvm-port "${KVM_PORT}" "${EXTRA_FLAGS[@]}"
    "${REPO_SCRIPTS}/usb-gadget-disable.sh" "${EXTRA_FLAGS[@]}"
    if [[ "$DRY_RUN" != "1" ]]; then
      mkdir -p "${STATE_DIR}"
      echo "off" > "${STATE_DIR}/mode"
    fi
    ;;
  status)
    MODE="unknown"
    if [[ -r "${STATE_DIR}/mode" ]]; then
      MODE="$(cat "${STATE_DIR}/mode")"
    fi
    echo "Pixel KVM mode: ${MODE}"
    ls -l /dev/hidg0 /dev/hidg1 2>/dev/null || echo "HID gadget nodes (/dev/hidg0, /dev/hidg1) not present."
    ;;
  *)
    echo "Usage: $(basename "$0") <on|off|status> [--net rndis|ncm] [--upstream wlan0] [--kvm-port 8443] [--dry-run]" >&2
    exit 2
    ;;
esac
