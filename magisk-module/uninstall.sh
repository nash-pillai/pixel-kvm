#!/system/bin/sh
# Magisk / KernelSU uninstall cleanup script for Pixel KVM.

MODDIR="${0%/*}"
STATE_DIR="/data/adb/pixel-kvm"

if [ -x "${MODDIR}/toggle-kvm.sh" ]; then
  "${MODDIR}/toggle-kvm.sh" off >/dev/null 2>&1 || true
fi

rm -rf "${STATE_DIR}"
