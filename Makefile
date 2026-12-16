# Run targets inside `nix-shell` (provides Go, JDK, Android SDK, adb, zip).
.PHONY: build dev test android apk module install deploy image login-url logs clean

MODULE := bin/pixel-kvm-magisk.zip
# Override to use a different adb binary or environment, e.g. make deploy ADB=/path/to/adb
ADB ?= adb
MODDIR := /data/adb/modules/pixel_kvm

build:
	go build -o bin/pixel-kvm ./cmd/pixel-kvm

# Whole stack on this machine with mock HID + camera: http://127.0.0.1:8080
dev:
	go run ./cmd/pixel-kvm --dev 127.0.0.1:8080

test:
	go vet ./... && go test -race ./...

android:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o bin/pixel-kvm-arm64 ./cmd/pixel-kvm

apk:
	android-camera-bridge/build.sh

module: android apk
	rm -rf bin/module && mkdir -p bin/module
	cp -r magisk/. bin/module/
	cp bin/pixel-kvm-arm64 bin/module/pixel-kvm
	cp android-camera-bridge/bridge.apk bin/module/bridge.apk
	rm -f $(MODULE) && cd bin/module && zip -qr ../$(notdir $(MODULE)) .
	@echo "built $(MODULE)"

# First install: flashes the module and reboots the phone.
install: module
	$(ADB) push $(MODULE) /data/local/tmp/pixel-kvm-magisk.zip
	$(ADB) shell su -c "'magisk --install-module /data/local/tmp/pixel-kvm-magisk.zip && rm /data/local/tmp/pixel-kvm-magisk.zip'"
	$(ADB) reboot

# Update an installed module in place (no reboot): swap files, restart the daemon.
deploy: module
	$(ADB) push bin/module/pixel-kvm bin/module/bridge.apk bin/module/service.sh /data/local/tmp/
	-$(ADB) shell su -c "'mv /data/local/tmp/pixel-kvm /data/local/tmp/bridge.apk /data/local/tmp/service.sh $(MODDIR)/ && chmod 755 $(MODDIR)/pixel-kvm $(MODDIR)/service.sh && sync && pkill -x pixel-kvm; true'"
	@echo "daemon restarts within 5s and updates the camera app if it changed (service.sh changes apply on reboot)"

# Copy a disk image to the phone for the virtual drive: make image FILE=distro.iso
image:
	@test -n "$(FILE)" || { echo "usage: make image FILE=path/to/image.iso"; exit 1; }
	$(ADB) push "$(FILE)" "/data/local/tmp/$(notdir $(FILE))"
	$(ADB) shell su -c "'F=/data/adb/pixel-kvm/images/$(notdir $(FILE)); mv \"/data/local/tmp/$(notdir $(FILE))\" \"\$$F\" && chown root:root \"\$$F\" && chmod 600 \"\$$F\" && chcon u:object_r:adb_data_file:s0 \"\$$F\"'"

login-url:
	@$(ADB) shell su -c "'cat /data/adb/pixel-kvm/login-url 2>/dev/null || echo already logged in'"

logs:
	$(ADB) shell su -c "'tail -n 50 -f /data/adb/pixel-kvm/pixel-kvm.log'"

clean:
	rm -rf bin android-camera-bridge/bridge.apk
