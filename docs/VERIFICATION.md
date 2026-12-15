# Phase 5 Verification Runbook

Use this checklist to validate both the automated software test suite and on-device Pixel 4a/6a hardware behavior.

## 1. Automated Verification (CI / Host)

Run all Go static analysis, race-detector unit/integration tests, shell syntax checks, and Playwright E2E tests:

```bash
go vet ./...
go test -race -v ./...
bash -n scripts/*.sh magisk-module/*.sh
make test-e2e
```

### Shell Script Smoke Tests

Verify `scripts/check-kernel.sh` exits `0` on valid configs and `1` when `CONFIG_USB_CONFIGFS_F_HID` is missing:

```bash
./scripts/check-kernel.sh --config /path/to/valid.config   # Expect exit 0
./scripts/check-kernel.sh --config /path/to/invalid.config # Expect exit 1
```

## 2. Tailscale-Only Control-Plane & NAT Isolation Test

1. Confirm Tailscale is connected on the Pixel (`tailscale0` or `tun0` has a `100.64.0.0/10` IPv4 address).
2. Start `pixel-kvm` with `--bind-tailscale --listen :8443 --token "$PIXEL_KVM_TOKEN"`.
3. Enable USB tether NAT isolation:
   ```bash
   su -c "./scripts/tether-nat.sh enable --usb-iface rndis0 --upstream wlan0 --kvm-port 8443"
   ```
4. **Simultaneous Tether Check**: From the target PC, verify outbound internet works over USB Ethernet (e.g., `curl -I https://example.com`) while HID keyboard/mouse continue operating smoothly.
5. **Isolation Check**: From the target PC, attempt to reach the Pixel's USB gateway IP on port `8443` and `18080`:
   ```bash
   nc -zv -w 3 192.168.42.129 8443   # MUST time out / be dropped
   nc -zv -w 3 192.168.42.129 18080  # MUST time out / be dropped
   ```
6. From a remote client on the same Tailnet, open `https://<pixel-tailscale-ip>:8443` and confirm the Auth Gate prompts for the Bearer token.

## 3. Resolution-First Video Streaming Test

1. Connect to the Web UI and confirm the HUD displays `AUTO (3840x2160)` (not 720p), `10 FPS`, and `maintain-resolution`.
2. Verify fine BIOS/UEFI text (`0O1lI`, small menu entries) is crisp and readable.
3. In the **Camera Controls** panel, verify live switching of:
   - **Resolution**: `Auto (Highest)` -> `2160p (4K)` -> `1440p` -> `1080p` -> `720p`
   - **Target FPS**: `5`, `10`, `15`, `20`, `30`
   - **Focus Lock (AF)** and **Exposure Lock (AE)** toggles
   - **Digital Zoom** (`1.0x` through `4.0x`)

## 4. Pre-OS BIOS / UEFI Compatibility Test

1. Reboot the target PC while connected via USB to the Pixel.
2. During POST, click `Del`, `F2`, or `F12` in the Web UI **BIOS Hotkey Toolbar**.
3. Confirm the target PC enters UEFI/BIOS setup (proving `hid.usb0` Boot Interface `protocol=1, subclass=1` and the 63-byte descriptor are accepted by motherboard firmware).
4. Navigate menus using arrow keys and `Esc`, and verify `Ctrl+Alt+Del` triggers a reboot.

## 5. 32+ Character 1Password Paste Test

1. Open a password prompt or text editor on the target PC.
2. Autofill or paste a 32+ character symbol-heavy password (for example: `P@ssw0rd!#$%^&*()_+-=[]{}|;:'",.<>?/`) into the masked **Type Password** field.
3. Set the inter-key delay slider between `10 ms` and `25 ms` (default `15 ms`) and click **Type Password**.
4. Confirm every character — including shifted symbols and repeated characters — arrives in exact order with no dropped or transposed keys, and confirm the masked input field clears automatically after dispatch.

## 6. Mid-Keypress WebSocket Disconnect Recovery Test

1. Enter Pointer Lock and hold a modifier or letter key (e.g., `Shift` + `A`).
2. Abruptly close the browser tab or drop the client network connection without releasing the key.
3. Confirm the target PC immediately stops repeating characters (proving the Go `hid.Session` Key-Release Watchdog wrote an all-zero 8-byte keyboard report and 4-byte mouse report on WebSocket disconnect).
