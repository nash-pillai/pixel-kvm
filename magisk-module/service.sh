#!/system/bin/sh
# Magisk / KernelSU late_start service script for Pixel KVM.
# Runs after Android boot completes. By default, respects /data/adb/pixel-kvm/autostart
# so users can choose boot-time KVM activation or on-demand toggling via toggle-kvm.sh.

MODDIR="${0%/*}"
STATE_DIR="/data/adb/pixel-kvm"
AUTOSTART_FILE="${STATE_DIR}/autostart"
NET_MODE_FILE="${STATE_DIR}/net_mode"
LOG_FILE="${STATE_DIR}/service.log"

mkdir -p "${STATE_DIR}"

# Wait for Android boot completion
until [ "$(getprop sys.boot_completed)" = "1" ]; do
  sleep 2
done

echo "[$(date)] pixel-kvm service.sh started" >> "${LOG_FILE}"

if [ -f "${AUTOSTART_FILE}" ] && [ "$(cat "${AUTOSTART_FILE}")" = "1" ]; then
  NET_MODE="rndis"
  if [ -f "${NET_MODE_FILE}" ]; then
    NET_MODE="$(cat "${NET_MODE_FILE}")"
  fi
  echo "[$(date)] autostart enabled (net=${NET_MODE}); enabling KVM mode" >> "${LOG_FILE}"
  "${MODDIR}/toggle-kvm.sh" on --net "${NET_MODE}" >> "${LOG_FILE}" 2>&1 || true
else
  echo "[$(date)] autostart disabled; run '${MODDIR}/toggle-kvm.sh on' to activate KVM mode" >> "${LOG_FILE}"
fi
