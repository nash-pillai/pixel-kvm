#!/usr/bin/env bash
# Phase 4: Power, Screen-Off & Thermal Management Helper for Pixel 4a/6a KVM
#
# Keeps OLED screen off / dimmed during long KVM sessions to stay within the
# 2.5W (5V @ 500mA) USB-A host power budget, manages CPU wakelocks, and reports
# live battery draw and temperature.

set -euo pipefail

WAKELOCK_NAME="pixel_kvm_daemon"
ACTION="${1:-status}"
DRY_RUN="${DRY_RUN:-0}"

usage() {
  cat <<EOF
Usage: $(basename "$0") <status|screen-off|wakelock-on|wakelock-off> [--dry-run]

Commands:
  status         Print battery capacity, current draw (mA), voltage, temperature, and screen state
  screen-off     Turn screen off / minimum brightness while keeping daemon awake
  wakelock-on    Acquire kernel wakelock (${WAKELOCK_NAME}) so camera + WebRTC stay active
  wakelock-off   Release kernel wakelock (${WAKELOCK_NAME})

Power Notes:
  Standard PC USB-A ports supply only 2.5W (5V/500mA). Camera2 + WebRTC encoding +
  Wi-Fi/5G can draw 3-5W, causing slow battery drain during multi-hour sessions.
  For unattended/continuous use, use a USB-C PD power-injection Y-cable (data to PC,
  5V/9V PD power to Pixel) and keep the display off.
EOF
}

if [[ "${2:-}" == "--dry-run" || "$ACTION" == "--dry-run" ]]; then
  DRY_RUN=1
fi

run_cmd() {
  if [[ "$DRY_RUN" == "1" ]]; then
    echo "[DRY-RUN] $*"
  else
    "$@"
  fi
}

read_sysfs() {
  local p="$1"
  if [[ -r "$p" ]]; then
    cat "$p"
  else
    echo "N/A"
  fi
}

case "$ACTION" in
  status)
    BAT_DIR="/sys/class/power_supply/battery"
    CAP="$(read_sysfs "${BAT_DIR}/capacity")"
    CURR_UA="$(read_sysfs "${BAT_DIR}/current_now")"
    VOLT_UV="$(read_sysfs "${BAT_DIR}/voltage_now")"
    TEMP_DC="$(read_sysfs "${BAT_DIR}/temp")"
    STATUS="$(read_sysfs "${BAT_DIR}/status")"
    echo "=== Pixel KVM Power Status ==="
    echo "Battery Status : ${STATUS}"
    echo "Capacity       : ${CAP}%"
    if [[ "$CURR_UA" =~ ^-?[0-9]+$ ]]; then
      echo "Current Draw   : $((CURR_UA / 1000)) mA"
    else
      echo "Current Draw   : ${CURR_UA}"
    fi
    if [[ "$VOLT_UV" =~ ^[0-9]+$ ]]; then
      echo "Voltage        : $((VOLT_UV / 1000)) mV"
    else
      echo "Voltage        : ${VOLT_UV}"
    fi
    if [[ "$TEMP_DC" =~ ^-?[0-9]+$ ]]; then
      echo "Temperature    : $((TEMP_DC / 10)).$(( (TEMP_DC < 0 ? -TEMP_DC : TEMP_DC) % 10 )) C"
    else
      echo "Temperature    : ${TEMP_DC}"
    fi
    ;;
  screen-off)
    echo "[pixel-kvm:power] Setting minimum brightness and putting display to sleep"
    if command -v settings >/dev/null 2>&1 || [[ "$DRY_RUN" == "1" ]]; then
      run_cmd settings put system screen_brightness_mode 0
      run_cmd settings put system screen_brightness 1
    fi
    if command -v input >/dev/null 2>&1 || [[ "$DRY_RUN" == "1" ]]; then
      run_cmd input keyevent 223 # KEYCODE_SLEEP
    fi
    ;;
  wakelock-on)
    echo "[pixel-kvm:power] Acquiring wakelock: ${WAKELOCK_NAME}"
    if [[ "$DRY_RUN" == "1" ]]; then
      echo "[DRY-RUN] echo '${WAKELOCK_NAME}' > /sys/power/wake_lock"
    else
      echo "${WAKELOCK_NAME}" > /sys/power/wake_lock
    fi
    ;;
  wakelock-off)
    echo "[pixel-kvm:power] Releasing wakelock: ${WAKELOCK_NAME}"
    if [[ "$DRY_RUN" == "1" ]]; then
      echo "[DRY-RUN] echo '${WAKELOCK_NAME}' > /sys/power/wake_unlock"
    else
      echo "${WAKELOCK_NAME}" > /sys/power/wake_unlock
    fi
    ;;
  -h|--help|help)
    usage
    ;;
  *)
    echo "ERROR: Unknown action: $ACTION" >&2
    usage >&2
    exit 2
    ;;
esac
