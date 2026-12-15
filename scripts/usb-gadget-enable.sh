#!/usr/bin/env bash
# Phase 2: Enable Composite USB Gadget (Boot Keyboard + Relative Mouse + RNDIS/NCM)
# Configures Linux USB ConfigFS (/config/usb_gadget/g1) on a rooted Pixel 4a/6a.
#
# Supports GADGET_ROOT and DRY_RUN=1 for safe host/CI testing without root.

set -euo pipefail

GADGET_ROOT="${GADGET_ROOT:-/config/usb_gadget/g1}"
NET_MODE="${NET_MODE:-rndis}" # rndis | ncm
HID_GROUP="${HID_GROUP:-shell}"
HID_OWNER="${HID_OWNER:-root}"
HID_MODE="${HID_MODE:-660}"
DRY_RUN="${DRY_RUN:-0}"
UDC_OVERRIDE="${UDC_OVERRIDE:-}"

usage() {
  cat <<EOF
Usage: $(basename "$0") [--net rndis|ncm] [--gadget-root PATH] [--hid-group GROUP] [--dry-run]

Configures a composite USB gadget with:
  - functions/hid.usb0  (Boot Keyboard, protocol=1, subclass=1, 63-byte descriptor)
  - functions/hid.usb1  (Relative Mouse, protocol=2, subclass=1, 52-byte descriptor)
  - functions/rndis.usb0 or functions/ncm.usb0 (USB Ethernet tether)
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --net)
      NET_MODE="${2:-}"
      shift 2
      ;;
    --net=*)
      NET_MODE="${1#*=}"
      shift
      ;;
    --gadget-root)
      GADGET_ROOT="${2:-}"
      shift 2
      ;;
    --hid-owner)
      HID_OWNER="${2:-}"
      shift 2
      ;;
    --hid-group)
      HID_GROUP="${2:-}"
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

if [[ "$NET_MODE" != "rndis" && "$NET_MODE" != "ncm" ]]; then
  echo "ERROR: --net must be 'rndis' or 'ncm' (got: $NET_MODE)" >&2
  exit 2
fi

log() {
  echo "[pixel-kvm:gadget-enable] $*"
}

run_cmd() {
  if [[ "$DRY_RUN" == "1" ]]; then
    echo "[DRY-RUN] $*"
  else
    "$@"
  fi
}

write_file() {
  local target="$1"
  local value="$2"
  if [[ "$DRY_RUN" == "1" ]]; then
    echo "[DRY-RUN] printf '%s' '$value' > '$target'"
  else
    printf '%s' "$value" > "$target"
  fi
}

# Standard 63-byte USB HID Boot Interface Keyboard Report Descriptor (HID 1.11 Appendix B.1)
write_kbd_descriptor() {
  local target="$1"
  if [[ "$DRY_RUN" == "1" ]]; then
    echo "[DRY-RUN] write 63-byte boot keyboard HID report descriptor > '$target'"
    return
  fi
  printf '\x05\x01\x09\x06\xa1\x01\x05\x07\x19\xe0\x29\xe7\x15\x00\x25\x01\x75\x01\x95\x08\x81\x02\x95\x01\x75\x08\x81\x03\x95\x05\x75\x01\x05\x08\x19\x01\x29\x05\x91\x02\x95\x01\x75\x03\x91\x03\x95\x06\x75\x08\x15\x00\x25\x65\x05\x07\x19\x00\x29\x65\x81\x00\xc0' > "$target"
}

# Standard 52-byte USB HID Relative Mouse + Wheel Report Descriptor (4-byte report: buttons, dx, dy, wheel)
write_mouse_descriptor() {
  local target="$1"
  if [[ "$DRY_RUN" == "1" ]]; then
    echo "[DRY-RUN] write 52-byte relative mouse HID report descriptor > '$target'"
    return
  fi
  printf '\x05\x01\x09\x02\xa1\x01\x09\x01\xa1\x00\x05\x09\x19\x01\x29\x03\x15\x00\x25\x01\x95\x03\x75\x01\x81\x02\x95\x01\x75\x05\x81\x03\x05\x01\x09\x30\x09\x31\x09\x38\x15\x81\x25\x7f\x75\x08\x95\x03\x81\x06\xc0\xc0' > "$target"
}

detect_udc() {
  if [[ -n "$UDC_OVERRIDE" ]]; then
    echo "$UDC_OVERRIDE"
    return
  fi
  if command -v getprop >/dev/null 2>&1; then
    local prop_udc
    prop_udc="$(getprop sys.usb.controller 2>/dev/null || true)"
    if [[ -n "$prop_udc" ]]; then
      echo "$prop_udc"
      return
    fi
  fi
  if [[ -d /sys/class/udc ]]; then
    local first_udc
    first_udc="$(ls -1 /sys/class/udc 2>/dev/null | head -n 1 || true)"
    if [[ -n "$first_udc" ]]; then
      echo "$first_udc"
      return
    fi
  fi
  echo "dummy_udc.0"
}

if [[ "$DRY_RUN" != "1" && "$(id -u)" -ne 0 ]]; then
  echo "ERROR: Must run as root (or pass --dry-run for testing)." >&2
  exit 1
fi

UDC_NAME="$(detect_udc)"
NET_FUNC="${NET_MODE}.usb0"
CONFIG_DIR="${GADGET_ROOT}/configs/b.1"

log "Enabling Pixel KVM composite USB gadget (net=${NET_MODE}, udc=${UDC_NAME}, root=${GADGET_ROOT})"

# 1. Disable Android's default USB manager and unbind existing UDC
if command -v setprop >/dev/null 2>&1 || [[ "$DRY_RUN" == "1" ]]; then
  run_cmd setprop sys.usb.config none
fi

if [[ -e "${GADGET_ROOT}/UDC" || "$DRY_RUN" == "1" ]]; then
  write_file "${GADGET_ROOT}/UDC" ""
fi

# 2. Ensure gadget directory hierarchy exists
run_cmd mkdir -p "${GADGET_ROOT}"
run_cmd mkdir -p "${GADGET_ROOT}/strings/0x409"
run_cmd mkdir -p "${CONFIG_DIR}/strings/0x409"

# Standard USB 2.0 composite device descriptors
write_file "${GADGET_ROOT}/bcdUSB" "0x0200"
write_file "${GADGET_ROOT}/idVendor" "0x1d6b"
write_file "${GADGET_ROOT}/idProduct" "0x0104"
write_file "${GADGET_ROOT}/bDeviceClass" "0xEF"
write_file "${GADGET_ROOT}/bDeviceSubClass" "0x02"
write_file "${GADGET_ROOT}/bDeviceProtocol" "0x01"
write_file "${GADGET_ROOT}/strings/0x409/manufacturer" "Pixel-KVM"
write_file "${GADGET_ROOT}/strings/0x409/product" "Pixel Composite HID+Net KVM"
write_file "${GADGET_ROOT}/strings/0x409/serialnumber" "pixelkvm0001"
write_file "${CONFIG_DIR}/strings/0x409/configuration" "HID Keyboard + Mouse + ${NET_MODE^^}"
write_file "${CONFIG_DIR}/MaxPower" "250"

# Remove stale symlinks from configs/b.1
if [[ "$DRY_RUN" == "1" ]]; then
  echo "[DRY-RUN] rm -f '${CONFIG_DIR}'/*.usb* '${CONFIG_DIR}'/f*"
else
  find "${CONFIG_DIR}" -maxdepth 1 -type l -delete 2>/dev/null || true
fi

# 3. Configure HID Keyboard (functions/hid.usb0) — Boot Interface Subclass for BIOS/UEFI
KBD_DIR="${GADGET_ROOT}/functions/hid.usb0"
run_cmd mkdir -p "${KBD_DIR}"
write_file "${KBD_DIR}/protocol" "1"
write_file "${KBD_DIR}/subclass" "1"
write_file "${KBD_DIR}/report_length" "8"
write_kbd_descriptor "${KBD_DIR}/report_desc"

# 4. Configure HID Mouse (functions/hid.usb1) — Boot Interface Subclass, 4-byte relative report
MOUSE_DIR="${GADGET_ROOT}/functions/hid.usb1"
run_cmd mkdir -p "${MOUSE_DIR}"
write_file "${MOUSE_DIR}/protocol" "2"
write_file "${MOUSE_DIR}/subclass" "1"
write_file "${MOUSE_DIR}/report_length" "4"
write_mouse_descriptor "${MOUSE_DIR}/report_desc"

# 5. Configure USB Ethernet function (rndis.usb0 or ncm.usb0)
NET_DIR="${GADGET_ROOT}/functions/${NET_FUNC}"
run_cmd mkdir -p "${NET_DIR}"
if [[ "$NET_MODE" == "rndis" ]]; then
  write_file "${GADGET_ROOT}/os_desc/use" "1" 2>/dev/null || true
  write_file "${GADGET_ROOT}/os_desc/b_vendor_code" "0xcd" 2>/dev/null || true
  write_file "${GADGET_ROOT}/os_desc/qw_sign" "MSFT100" 2>/dev/null || true
fi

# 6. Link all three functions into configs/b.1/
run_cmd ln -sf "${KBD_DIR}" "${CONFIG_DIR}/hid.usb0"
run_cmd ln -sf "${MOUSE_DIR}" "${CONFIG_DIR}/hid.usb1"
run_cmd ln -sf "${NET_DIR}" "${CONFIG_DIR}/${NET_FUNC}"

# 7. Bind UDC
write_file "${GADGET_ROOT}/UDC" "${UDC_NAME}"

# 8. Wait briefly for /dev/hidg0 and /dev/hidg1 and apply least-privilege permissions (660)
if [[ "$DRY_RUN" == "1" ]]; then
  echo "[DRY-RUN] chown ${HID_OWNER}:${HID_GROUP} /dev/hidg0 /dev/hidg1"
  echo "[DRY-RUN] chmod ${HID_MODE} /dev/hidg0 /dev/hidg1"
else
  for _ in 1 2 3 4 5; do
    if [[ -e /dev/hidg0 && -e /dev/hidg1 ]]; then
      break
    fi
    sleep 0.2
  done
  for dev in /dev/hidg0 /dev/hidg1; do
    if [[ -e "$dev" ]]; then
      chown "${HID_OWNER}:${HID_GROUP}" "$dev" 2>/dev/null || true
      chmod "${HID_MODE}" "$dev"
    else
      echo "WARN: $dev did not appear after binding UDC (${UDC_NAME})" >&2
    fi
  done
fi

log "Composite USB gadget enabled successfully."
