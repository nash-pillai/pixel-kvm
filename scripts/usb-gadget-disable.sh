#!/usr/bin/env bash
# Phase 2: Disable Composite USB Gadget and restore stock Android USB configuration.

set -euo pipefail

GADGET_ROOT="${GADGET_ROOT:-/config/usb_gadget/g1}"
RESTORE_USB_CONFIG="${RESTORE_USB_CONFIG:-mtp,adb}"
DRY_RUN="${DRY_RUN:-0}"

usage() {
  cat <<EOF
Usage: $(basename "$0") [--gadget-root PATH] [--restore CONFIG] [--dry-run]

Tears down the Pixel KVM composite USB gadget and restores sys.usb.config (default: mtp,adb).
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --gadget-root)
      GADGET_ROOT="${2:-}"
      shift 2
      ;;
    --restore)
      RESTORE_USB_CONFIG="${2:-mtp,adb}"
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

log() {
  echo "[pixel-kvm:gadget-disable] $*"
}

run_cmd() {
  if [[ "$DRY_RUN" == "1" ]]; then
    echo "[DRY-RUN] $*"
  else
    "$@"
  fi
}

if [[ "$DRY_RUN" != "1" && "$(id -u)" -ne 0 ]]; then
  echo "ERROR: Must run as root (or pass --dry-run for testing)." >&2
  exit 1
fi

CONFIG_DIR="${GADGET_ROOT}/configs/b.1"

log "Disabling Pixel KVM composite USB gadget (root=${GADGET_ROOT})"

# 1. Unbind UDC
if [[ "$DRY_RUN" == "1" ]]; then
  echo "[DRY-RUN] printf '' > '${GADGET_ROOT}/UDC'"
elif [[ -e "${GADGET_ROOT}/UDC" ]]; then
  printf '' > "${GADGET_ROOT}/UDC" || true
fi

# 2. Unlink KVM functions from configs/b.1
for link in hid.usb0 hid.usb1 rndis.usb0 ncm.usb0; do
  if [[ "$DRY_RUN" == "1" ]]; then
    echo "[DRY-RUN] rm -f '${CONFIG_DIR}/${link}'"
  elif [[ -L "${CONFIG_DIR}/${link}" ]]; then
    rm -f "${CONFIG_DIR}/${link}"
  fi
done

# 3. Remove KVM function directories if present
for fn in hid.usb0 hid.usb1 rndis.usb0 ncm.usb0; do
  if [[ "$DRY_RUN" == "1" ]]; then
    echo "[DRY-RUN] rmdir '${GADGET_ROOT}/functions/${fn}'"
  elif [[ -d "${GADGET_ROOT}/functions/${fn}" ]]; then
    rmdir "${GADGET_ROOT}/functions/${fn}" 2>/dev/null || true
  fi
done

# 4. Restore Android USB configuration
if command -v setprop >/dev/null 2>&1 || [[ "$DRY_RUN" == "1" ]]; then
  run_cmd setprop sys.usb.config "${RESTORE_USB_CONFIG}"
fi

log "Composite USB gadget disabled and sys.usb.config restored to '${RESTORE_USB_CONFIG}'."
