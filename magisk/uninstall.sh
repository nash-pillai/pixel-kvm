#!/system/bin/sh
# Removes the camera app and all state (including the Tailscale node key).
pm uninstall com.pixelkvm.bridge >/dev/null 2>&1
rm -rf /data/adb/pixel-kvm
