# Kernel, ConfigFS & Magisk Setup (Phases 1 & 2)

This guide covers verifying kernel support on a rooted **Google Pixel 4a (`sunfish`)** or **Pixel 6a (`bluejay`)**, enabling the composite USB ConfigFS gadget, installing the Magisk/KernelSU module, and managing power over USB-A.

## Phase 1: Verify Kernel ConfigFS & HID Support

Stock Pixel kernels frequently omit `CONFIG_USB_CONFIGFS_F_HID`. Run `scripts/check-kernel.sh` on the device as root:

```bash
adb push scripts/check-kernel.sh /data/local/tmp/
adb shell su -c "chmod +x /data/local/tmp/check-kernel.sh && /data/local/tmp/check-kernel.sh"
```

Required kernel symbols:
- `CONFIG_USB_CONFIGFS=y`
- `CONFIG_USB_CONFIGFS_F_HID=y`
- `CONFIG_USB_CONFIGFS_RNDIS=y` and/or `CONFIG_USB_CONFIGFS_NCM=y`

### If `CONFIG_USB_CONFIGFS_F_HID` Is Missing

- **Pixel 4a (`sunfish`, Qualcomm MSM 4.14 kernel)**:
  Enable the four symbols above in `arch/arm64/configs/sunfish_defconfig` (or flash a NetHunter / custom `sunfish` kernel with USB HID gadget support).
- **Pixel 6a (`bluejay`, Google GS101 GKI 5.10+ kernel)**:
  Add a GKI config fragment enabling `CONFIG_USB_CONFIGFS_F_HID=y` and rebuild `boot.img` / `vendor_boot.img`, or use a GKI kernel build with ConfigFS HID enabled.

## Phase 2: Composite USB Gadget (ConfigFS)

`scripts/usb-gadget-enable.sh` configures `/config/usb_gadget/g1` with three simultaneous USB functions:

1. **`functions/hid.usb0` — Boot Interface Keyboard (`/dev/hidg0`)**
   - `protocol=1`, `subclass=1` (USB Boot Interface Subclass for pre-OS BIOS/UEFI compatibility)
   - `report_length=8`
   - Standard 63-byte HID 1.11 Appendix B.1 boot keyboard report descriptor
2. **`functions/hid.usb1` — Relative Mouse + Wheel (`/dev/hidg1`)**
   - `protocol=2`, `subclass=1`
   - `report_length=4` (`[buttons, dx, dy, wheel]`)
   - Standard 52-byte relative mouse report descriptor
3. **`functions/rndis.usb0` (default) or `functions/ncm.usb0` (`--net=ncm`)**
   - Simultaneous USB Ethernet tethering for the target PC

All three functions are symlinked into `configs/b.1/` after unbinding the UDC and setting `sys.usb.config none`, then bound back to the hardware UDC (`getprop sys.usb.controller`), with `/dev/hidg0` and `/dev/hidg1` permissions set to `660`.

### Dry-Run Testing on Host

```bash
./scripts/usb-gadget-enable.sh --net rndis --dry-run
./scripts/usb-gadget-disable.sh --dry-run
```

## Magisk / KernelSU Module Installation

Package `magisk-module/` alongside `scripts/` and install via Magisk Manager or KernelSU:

```bash
mkdir -p /tmp/pixel-kvm-magisk/scripts
cp magisk-module/* /tmp/pixel-kvm-magisk/
cp scripts/*.sh /tmp/pixel-kvm-magisk/scripts/
cd /tmp/pixel-kvm-magisk && zip -r ../pixel-kvm-magisk.zip .
```

- **On-demand toggle**:
  ```bash
  su -c "/data/adb/modules/pixel_kvm_gadget/toggle-kvm.sh on --net rndis --upstream wlan0"
  su -c "/data/adb/modules/pixel_kvm_gadget/toggle-kvm.sh off"
  ```
- **Boot-time autostart** (optional):
  ```bash
  su -c "mkdir -p /data/adb/pixel-kvm && echo 1 > /data/adb/pixel-kvm/autostart"
  ```

## Power & Thermal Management (2.5W USB-A Limit)

Standard motherboard USB-A ports supply only **2.5W (5V @ 500mA)**. Running the rear camera + WebRTC encoding + Wi-Fi/5G can draw 3–5W, slowly draining the battery on multi-hour sessions.

- Keep the Pixel OLED screen off while streaming:
  ```bash
  su -c "/data/local/tmp/power-manage.sh screen-off"
  su -c "/data/local/tmp/power-manage.sh status"
  ```
- Keep default FPS at `10 FPS` (resolution-first) to minimize encoder heat and battery draw.
- For continuous unattended KVM deployments, use a **USB-C PD power-injection Y-cable** (data lines to the target PC, 5V/9V PD charger into the Pixel).
