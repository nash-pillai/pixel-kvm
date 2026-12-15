#!/usr/bin/env bash
# Phase 1: Pixel 4a (sunfish) / 6a (bluejay) Kernel ConfigFS & HID Verification
# Inspects /proc/config.gz (or a custom path via --config / KERNEL_CONFIG) for
# required USB ConfigFS gadget symbols.

set -euo pipefail

CONFIG_PATH="${KERNEL_CONFIG:-/proc/config.gz}"
DEVICE_HINT="auto"

usage() {
  cat <<EOF
Usage: $(basename "$0") [--config PATH] [--device sunfish|bluejay|auto]

Checks kernel configuration for Pixel KVM composite USB gadget requirements:
  - CONFIG_USB_CONFIGFS=y
  - CONFIG_USB_CONFIGFS_F_HID=y
  - CONFIG_USB_CONFIGFS_RNDIS=y
  - CONFIG_USB_CONFIGFS_NCM=y

Options:
  --config PATH     Path to kernel config (.gz or plain text). Default: /proc/config.gz
  --device MODEL    Target device hint (sunfish, bluejay, auto). Default: auto
  -h, --help        Show this help message
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --config)
      CONFIG_PATH="${2:-}"
      shift 2
      ;;
    --device)
      DEVICE_HINT="${2:-auto}"
      shift 2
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

detect_device() {
  if [[ "$DEVICE_HINT" != "auto" ]]; then
    echo "$DEVICE_HINT"
    return
  fi
  if command -v getprop >/dev/null 2>&1; then
    local dev
    dev="$(getprop ro.product.device 2>/dev/null || true)"
    if [[ -n "$dev" ]]; then
      echo "$dev"
      return
    fi
  fi
  echo "unknown (run on-device via adb shell for auto-detection)"
}

read_config() {
  local path="$1"
  if [[ ! -r "$path" ]]; then
    echo "ERROR: Cannot read kernel config at: $path" >&2
    echo "Hint: On a rooted Pixel, run as root (su -c) or ensure CONFIG_IKCONFIG_PROC is enabled." >&2
    exit 1
  fi
  if [[ "$path" == *.gz ]] || file "$path" 2>/dev/null | grep -qi gzip; then
    gzip -dc "$path"
  else
    cat "$path"
  fi
}

DEVICE="$(detect_device)"
echo "=== Pixel KVM Kernel Compatibility Check ==="
echo "Device : $DEVICE"
echo "Config : $CONFIG_PATH"
echo

CONFIG_DATA="$(read_config "$CONFIG_PATH")"

REQUIRED_FLAGS=(
  "CONFIG_USB_CONFIGFS"
  "CONFIG_USB_CONFIGFS_F_HID"
)

NETWORK_FLAGS=(
  "CONFIG_USB_CONFIGFS_RNDIS"
  "CONFIG_USB_CONFIGFS_NCM"
)

MISSING_REQUIRED=0
NET_AVAILABLE=0

check_flag() {
  local flag="$1"
  local level="$2" # required | network
  local line
  line="$(printf '%s\n' "$CONFIG_DATA" | grep -E "^(${flag}=|# ${flag} is not set)" | head -n 1 || true)"

  if [[ "$line" == "${flag}=y" ]]; then
    printf "  [PASS] %-30s = y\n" "$flag"
    if [[ "$level" == "network" ]]; then
      NET_AVAILABLE=$((NET_AVAILABLE + 1))
    fi
  elif [[ "$line" == "${flag}=m" ]]; then
    printf "  [WARN] %-30s = m (loadable module; built-in =y is strongly recommended)\n" "$flag"
    if [[ "$level" == "network" ]]; then
      NET_AVAILABLE=$((NET_AVAILABLE + 1))
    fi
  else
    printf "  [FAIL] %-30s (%s)\n" "$flag" "${line:-missing}"
    if [[ "$level" == "required" ]]; then
      MISSING_REQUIRED=$((MISSING_REQUIRED + 1))
    fi
  fi
}

echo "Core USB ConfigFS & HID Gadget Flags:"
for f in "${REQUIRED_FLAGS[@]}"; do
  check_flag "$f" "required"
done

echo
echo "USB Ethernet Tethering Flags (at least one required; RNDIS default, NCM optional):"
for f in "${NETWORK_FLAGS[@]}"; do
  check_flag "$f" "network"
done

echo
if [[ "$MISSING_REQUIRED" -eq 0 && "$NET_AVAILABLE" -gt 0 ]]; then
  echo "RESULT: PASS — Kernel supports Composite USB HID + USB Ethernet KVM mode."
  exit 0
fi

echo "RESULT: FAIL — Kernel is missing required USB ConfigFS gadget support."
echo
echo "Next steps:"
if [[ "$MISSING_REQUIRED" -gt 0 ]]; then
  echo "  1. Stock Pixel kernels typically disable CONFIG_USB_CONFIGFS_F_HID."
  echo "  2. Build or flash a NetHunter / custom AOSP kernel with:"
  echo "       CONFIG_USB_CONFIGFS=y"
  echo "       CONFIG_USB_CONFIGFS_F_HID=y"
  echo "       CONFIG_USB_CONFIGFS_RNDIS=y"
  echo "       CONFIG_USB_CONFIGFS_NCM=y"
  case "$DEVICE" in
    sunfish)
      echo "  3. For Pixel 4a (sunfish, MSM 4.14 kernel): patch arch/arm64/configs/sunfish_defconfig."
      ;;
    bluejay)
      echo "  3. For Pixel 6a (bluejay, GS101 GKI 5.10+ kernel): enable via GKI fragment or NetHunter bluejay kernel."
      ;;
    *)
      echo "  3. See docs/KERNEL_SETUP.md for Pixel 4a (sunfish) and Pixel 6a (bluejay) build & flash instructions."
      ;;
  esac
fi
if [[ "$NET_AVAILABLE" -eq 0 ]]; then
  echo "  - Enable at least one of CONFIG_USB_CONFIGFS_RNDIS=y or CONFIG_USB_CONFIGFS_NCM=y for USB tethering."
fi
exit 1
