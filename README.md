# Pixel KVM

Turn a rooted Android phone (tested on a Pixel 6a with Android 17
and an LG V35 with Android 9, both with Magisk 31) into an
IP-KVM: plug its USB-C port into a computer, point the rear camera at that
computer's screen, and control it from a browser anywhere on your tailnet. It
works in BIOS/UEFI as well as in the OS.

```
Browser (any tailnet device) ──Tailscale──▶ Pixel ──USB-C──▶ Target computer
                                            │ boot keyboard + mouse (HID gadget)
                                            └ rear camera ──▶ MJPEG video
```

## How it works

Three pieces, packaged as one Magisk module:

- **`pixel-kvm` (Go, runs as root).** It adds a boot-protocol keyboard, a
  relative mouse and a virtual USB drive to the USB gadget Android already
  manages (`/config/usb_gadget/g1`), next to `adb`, so ADB keeps working. It also joins
  your tailnet as its own machine, `pixel-kvm`, using
  [`tsnet`](https://tailscale.com/kb/1244/tsnet), so you don't need the
  Tailscale app or a VPN slot, and it comes up after a reboot before anyone
  unlocks the phone. Finally, it serves the web UI on that tailnet address
  only (HTTP on :80, HTTPS with a Let's Encrypt cert on :443). Nothing listens
  on Wi-Fi, mobile data or USB.
- **Camera bridge app (`android-camera-bridge/`, ~500 lines of Java, no
  dependencies).** A foreground service that serves rear-camera JPEG frames on
  `127.0.0.1:18080`, guarded by a random key the daemon passes in when it starts
  the app. The camera only runs while someone is watching. It is
  `directBootAware`, so it works after a reboot before the phone has been
  unlocked.
- **Magisk module (`magisk/`).** It keeps the daemon running and restarts it if
  it exits. The daemon installs or updates the camera app when its APK changes.
  A daemon binary that stays up for 60 s is saved as known-good. If a new binary
  dies within 60 s three times in a row, the module restores the known-good one.
  Without that, a broken update would also take down remote ADB (below).

**Who can connect:** only the Tailscale user who logged the node in. Add others
with `--allow alice@example.com` (or `--allow '*'` for the whole tailnet). The
server also rejects unexpected `Host` headers (DNS rebinding) and cross-origin
WebSocket and POST requests (CSRF), so other web pages can't type on your
target.

**Remote ADB:** the daemon forwards port 5555 on its tailnet address to `adbd`
on the phone's loopback, with the same owner-only check as the web UI. Connect
with `adb connect pixel-kvm:5555`. Firewall rules (iptables and ip6tables)
drop port 5555 on every interface except loopback, so ADB isn't open on Wi-Fi.
Disable it with `--adb-port=0`.

**Input safety:** every held key and button is released when the browser
disconnects, after 30 s with no input, and when the window loses focus. HID
writes time out instead of blocking when the target isn't polling, for example
when it's unplugged or asleep.

## Using it

Open `http://pixel-kvm/` (or `https://pixel-kvm.<tailnet>.ts.net/`) from any
device on your tailnet.

- The header shows the target's USB state, the camera, the input channel, and
  the phone's battery (charge, temperature, ⚡ charging / ↓ draining), CPU
  usage and temperature, memory and storage. Hover a pill for details; it
  turns red when something needs attention.
- Click the video to capture the mouse and keyboard (pointer lock). Press
  **Esc** to release them; the Esc button sends Esc to the target.
- Toolbar buttons send Ctrl+Alt+Del, Esc, Tab, Win and F1–F12.
- **Type text…** types an ASCII string as keystrokes, e.g. a password from your
  password manager.
- **Camera ▾** sets resolution (640×360 up to 4032×3024), FPS, JPEG quality, lens
  (wide or ultrawide), zoom (0.6×–7× on a Pixel 6a; below 1× is the ultrawide),
  focus lock and exposure lock. ⟳ rotates the video, ⛶ goes fullscreen.
- Video only streams while someone is watching. It stops when the tab has been
  in the background for 5 minutes and resumes when you come back. It also stops
  after 20 minutes without keyboard or mouse input, even in the foreground;
  click **Start video** to resume. The camera turns off 10 s after the last
  viewer leaves.
- The page fetches one frame at a time and asks for the next only once the
  last one has arrived, so on a slow link you get fewer frames, never old ones,
  and video never queues up in front of keystrokes. The **Video** pill shows
  the frame rate you are actually getting and how long each frame takes to
  arrive. That time includes one network round trip.
- On touch devices the video acts as a trackpad: drag to move, tap to click,
  two-finger tap to right-click.

### Virtual drive

The target also sees two empty removable drives from the phone: a CD-ROM
drive and a USB disk. **Drive ▾** inserts a disk image stored on the phone
into one of them, so the target can boot from it:

1. Add an image. Paste an ISO URL and click **Download to phone** (the phone
   downloads it over its own connection, which is the fastest option), use
   **Upload from this computer…**, or run `make image FILE=distro.iso`.
2. Click **Insert as CD-ROM** (right for most Linux ISOs) or **Insert as USB
   disk** (raw `.img` files, or ISOs that won't boot as a CD).
3. Reboot the target and pick the USB drive in its boot menu (often F12).

Images live in `/data/adb/pixel-kvm/images` and are always read-only to the
target. Inserting ejects whatever was in the other drive, and switching
images or modes doesn't reconnect USB. Over a USB 2.0 cable the target reads
at about 25 MB/s; a USB 3 cable is faster.

## Building and installing

Everything builds with plain tools from `shell.nix`: Go, a JDK and the Android
build tools. Gradle isn't needed.

```bash
nix-shell
make test       # go vet + go test -race
make dev        # whole stack locally with mock HID + camera: http://127.0.0.1:8080
make install    # build the module, install it with Magisk, and reboot the phone
make login-url  # first boot only: open this URL to add the phone to your tailnet
make deploy     # later updates: swap the binary, app and service script in place, no reboot
make image FILE=distro.iso  # copy a disk image to the phone for the virtual drive
make logs
```

`make deploy` works over remote ADB, so the phone doesn't need to be plugged
into your machine. If it's also attached over USB, choose the connection with
`ANDROID_SERIAL=pixel-kvm.<tailnet>.ts.net:5555 make deploy`. The adb
connection drops when the daemon restarts at the end of a deploy, and the
resulting error is ignored. Changes to `service.sh` take effect on the next
reboot.

The phone needs:

- Magisk (or a compatible root solution).
- A kernel with `CONFIG_USB_CONFIGFS_F_HID=y`. Stock Pixel 6a GKI kernels have it:
  check with `adb shell zcat /proc/config.gz | grep F_HID`.
- Internet access (Wi-Fi or mobile data) for Tailscale.

The Tailscale login link also shows up when you tap the module's action button
in the Magisk app. Extra daemon flags (`--allow`, `--hostname`, …) go in
`/data/adb/pixel-kvm/args` on the phone. To use a pre-auth key instead of the
login link, set `TS_AUTHKEY` in the daemon's environment.

## Notes

- Charging is limited to 80% (it resumes at 75%), because the phone stays
  plugged in all the time. On Pixels the module sets the charger's
  `charge_stop_level`/`charge_start_level`; on Qualcomm phones the daemon flips
  `battery_charging_enabled`. A battery that is already above 80% isn't drained;
  the limit takes effect once it has dropped. Uninstalling the module restores
  the default.
- **LG V35 (Android 9, kernel 4.9):** put `--no-mtp` in
  `/data/adb/pixel-kvm/args`. Its kernel sends a corrupt USB descriptor for
  Android's file-transfer function after the gadget re-binds, so the daemon
  removes that function. Android 10 and older have no zoom-ratio control, so
  there the camera app zooms by cropping and switches to the ultrawide camera
  below 1×.
- **Exit node:** put `--exit-node` in `/data/adb/pixel-kvm/args` to offer the
  phone as a Tailscale exit node, then approve it in the admin console (Machines
  → pixel-kvm → Edit route settings). Traffic is forwarded in userspace, so
  expect it to be slower than a regular exit node. DNS uses the tailnet's global
  nameservers, or 1.1.1.1 if there are none.
- The daemon holds a wakelock so the KVM stays reachable with the screen off.
  Expect the phone to drain its battery if the target's USB port can't supply
  enough power.
- A 1080p frame is roughly 80–250 KB, so 10 fps is about 1–2.5 MB/s. A 720p
  frame is about 75 KB and 640×360 about 12 KB. Lower the resolution or JPEG
  quality on slow links. The camera only encodes JPEG itself at 1080p and up;
  smaller sizes are captured uncompressed and compressed by the bridge app.
- The mouse is relative, so the target's pointer acceleration applies. Turn the
  mouse speed down in the camera panel if it overshoots.
- **Kernel bug:** the Pixel 6a's GKI 6.1 kernel lacks the upstream fix
  "usb: gadget: f_hid: fix f_hidg lifetime vs cdev" (Linux 6.2). If the USB
  gadget re-binds (an `adbd` restart or a USB mode change) while a process
  has `/dev/hidg*` open, closing that file panics the phone. The daemon
  therefore opens, writes and closes the device for every report and never
  keeps it open. It also restarts `adbd` at most once, when remote ADB is first
  enabled, and does that before it touches HID. Plugging and unplugging the
  cable is safe. A USB mode change at the exact moment of a write is the
  remaining risk.
- The kernel reads virtual-drive images from its own `file-storage` thread
  (SELinux domain `kernel`), which stock policy doesn't allow for files in
  `/data/adb`. The daemon adds `allow kernel adb_data_file file { read open
  getattr }` with `magiskpolicy --live` at startup, and relabels an image as
  `adb_data_file` when it's inserted, in case it was copied in some other
  way. Without the rule, the target sees the drive but every read fails.
- To uninstall, remove the module in Magisk and reboot. That also uninstalls the
  camera app and deletes the Tailscale state.

## License

GPL-3.0-or-later. See [LICENSE](LICENSE).
