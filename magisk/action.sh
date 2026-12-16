#!/system/bin/sh
# Shown when tapping the module's action button in the Magisk app.
STATE=/data/adb/pixel-kvm
if [ -f $STATE/login-url ]; then
  echo "Tailscale login needed. Open this URL on any device:"
  cat $STATE/login-url
  echo
fi
echo "Recent log:"
tail -n 20 $STATE/pixel-kvm.log 2>/dev/null
