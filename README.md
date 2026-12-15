# Pixel KVM

Turn a rooted Google Pixel 4a (`sunfish`) or Pixel 6a (`bluejay`) into a secure, out-of-band IP-KVM over **Tailscale** using Linux USB ConfigFS (Composite Boot Keyboard + Relative Mouse + USB Ethernet Tether) and a resolution-first WebRTC rear-camera feed.

## Architecture

```
Remote Browser (Desktop / Mobile over Tailscale 100.64.0.0/10)
        │  HTTPS / WSS (Bearer Token + optional mTLS)
        ▼
┌──────────────────────────────────────────────────────────┐
│ Pixel 4a / 6a (Rooted Android + Tailscale)               │
│                                                          │
│  pixel-kvm (Go static ARM64 binary + //go:embed Web UI)  │
│   ├── internal/netutil  (--bind-tailscale 100.64.0.0/10) │
│   ├── internal/auth     (constant-time Bearer + mTLS)    │
│   ├── internal/webrtc   (Pion WebRTC v4 VP8,             │
│   │                      maintain-resolution)            │
│   ├── internal/camera   (Auto up to 4K, 10 FPS default,  │
│   │                      Focus/Exposure Lock, 1x–4x)     │
│   └── internal/hid      (/dev/hidg0, /dev/hidg1,         │
│                          32+ char typer, watchdog)       │
│                                                          │
│  android-camera-bridge (Kotlin Camera2 -> 127.0.0.1:18080)│
│  scripts/ + magisk-module/ (ConfigFS + iptables NAT)     │
└──────────────┬───────────────────────────┬───────────────┘
               │ USB-C Data + Power        │ rndis0 / ncm0 (NAT)
               ▼                           ▼
         Target PC (BIOS/UEFI + OS)   Internet via wlan0/5G
         (BLOCKED from KVM port 8443)
```

## Key Design Principles

1. **Tailscale-Only Networking**: Assumes the Tailscale app is installed and connected on the Pixel. Run with `--bind-tailscale` to auto-detect and bind exclusively to the Tailscale `100.64.0.0/10` (`tailscale0`/`tun0`) IPv4 interface. `scripts/tether-nat.sh` configures `iptables` NAT from `rndis0`/`ncm0` out through `wlan0`/`rmnet_data0` while strictly dropping all traffic from the target PC to the KVM control port (`8443`) and local camera bridge (`18080`).
2. **Resolution-First Video Streaming**: Does **not** default to 720p. Defaults to `Auto (Highest)` (up to 4K `3840x2160` or `1920x1080` depending on camera hardware) at `10 FPS` with WebRTC `degradationPreference: "maintain-resolution"`, sacrificing frame rate first so BIOS/UEFI and OS text stays sharp and legible. Resolution (`Auto`, `2160p`, `1440p`, `1080p`, `720p`), Target FPS (`5`, `10`, `15`, `20`, `30`), Focus Lock, Exposure Lock, and Digital Zoom (`1.0x–4.0x`) are all live-configurable from the Web UI.
3. **BIOS-Compatible USB HID & Stuck-Key Safety**: Exposes a 63-byte Boot Interface Keyboard (`hid.usb0`, `protocol=1, subclass=1`) and 52-byte Relative Mouse (`hid.usb1`, `protocol=2, subclass=1`) alongside `rndis.usb0` or `ncm.usb0`. Includes a 32+ character ASCII String-to-HID Typer (1Password-friendly, configurable `10–25ms` inter-key delay with explicit key-up between every character) and a **Key-Release Watchdog** that guarantees all-zero keyboard and mouse release reports on WebSocket disconnect, error, or idle timeout.

## Quickstart (Local Mock Mode)

Test the entire stack on Linux/macOS without a Pixel or root access using `--mock-hid --mock-camera`:

```bash
make build
./bin/pixel-kvm \
  --listen 127.0.0.1:8443 \
  --token "replace-with-strong-secret" \
  --mock-hid \
  --mock-camera
```

Open `http://127.0.0.1:8443` in your browser and enter your Bearer token.

## Deploying to Pixel 4a / 6a

1. Verify kernel ConfigFS HID + RNDIS/NCM support (see [`docs/KERNEL_SETUP.md`](docs/KERNEL_SETUP.md)):
   ```bash
   adb shell su -c /data/local/tmp/check-kernel.sh
   ```
2. Cross-compile the static Android ARM64 binary:
   ```bash
   make build-android-arm64
   adb push bin/pixel-kvm-android-arm64 /data/local/tmp/pixel-kvm
   ```
3. Enable the composite USB gadget + NAT isolation via `magisk-module/toggle-kvm.sh`:
   ```bash
   adb shell su -c "/data/adb/modules/pixel_kvm_gadget/toggle-kvm.sh on --net rndis --upstream wlan0"
   ```
4. Launch the Kotlin Camera2 bridge (`android-camera-bridge/`) on the Pixel and start `pixel-kvm` bound to Tailscale:
   ```bash
   PIXEL_KVM_TOKEN="$(openssl rand -hex 24)" \
   /data/local/tmp/pixel-kvm \
     --bind-tailscale \
     --listen :8443 \
     --camera-backend bridge \
     --camera-bridge-url http://127.0.0.1:18080 \
     --resolution auto \
     --fps 10
   ```
5. Keep the OLED screen off during long sessions to stay within the 2.5W USB-A power budget:
   ```bash
   adb shell su -c "/data/local/tmp/power-manage.sh screen-off"
   ```

## CLI Flags

| Flag | Default | Description |
|------|---------|-------------|
| `--listen` | `:8443` | HTTP/HTTPS listen address (`host:port`) |
| `--bind-tailscale` | `false` | Auto-detect and bind to Tailscale `100.64.0.0/10` (`tailscale0`/`tun0`) IPv4 |
| `--token` | `$PIXEL_KVM_TOKEN` | Bearer token (required unless `--dev-insecure`) |
| `--dev-insecure` | `false` | Allow starting without auth token (local dev only) |
| `--tls-cert`, `--tls-key`, `--tls-client-ca` | `""` | Enable TLS and optional mutual TLS (mTLS) |
| `--hid-kbd`, `--hid-mouse` | `/dev/hidg0`, `/dev/hidg1` | ConfigFS HID character device paths |
| `--mock-hid` | `false` | Use in-memory mock HID sink (enables `/api/debug/hid-log`) |
| `--camera-backend` | `bridge` | Video backend: `bridge`, `ffmpeg`, or `mock` |
| `--mock-camera` | `false` | Shorthand for `--camera-backend=mock` (UEFI/BIOS test pattern) |
| `--resolution` | `auto` | Initial resolution (`auto`, `2160p`, `1440p`, `1080p`, `720p`) |
| `--fps` | `10` | Initial target FPS (`5`, `10`, `15`, `20`, `30`) |
| `--idle-release` | `30s` | Key-Release Watchdog idle timeout |

## Testing & Verification

```bash
go vet ./...
make test          # go test -race -v ./...
make test-scripts  # bash -n scripts/*.sh magisk-module/*.sh
make test-e2e      # Playwright E2E against compiled binary in mock mode
```

See [`docs/VERIFICATION.md`](docs/VERIFICATION.md) for the full Phase 5 hardware & software verification checklist.
