#!/system/bin/sh
# Removes the camera app and all state (including the Tailscale node key).
pm uninstall com.pixelkvm.bridge >/dev/null 2>&1
rm -rf /data/adb/pixel-kvm
# Undo the charge limit from service.sh.
CHARGER=/sys/devices/platform/google,charger
[ -w $CHARGER/charge_stop_level ] && echo 100 > $CHARGER/charge_stop_level && echo 0 > $CHARGER/charge_start_level
