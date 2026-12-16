# Run targets inside `nix-shell` (provides Go, JDK, Android SDK, adb, zip).
.PHONY: build dev test android apk module install deploy login-url logs clean

MODULE := bin/pixel-kvm-magisk.zip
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
	adb push $(MODULE) /data/local/tmp/pixel-kvm-magisk.zip
	adb shell su -c "'magisk --install-module /data/local/tmp/pixel-kvm-magisk.zip && rm /data/local/tmp/pixel-kvm-magisk.zip'"
	adb reboot

# Update an installed module in place (no reboot): swap files, restart the daemon.
deploy: module
	adb push bin/module/pixel-kvm bin/module/bridge.apk bin/module/service.sh /data/local/tmp/
	-adb shell su -c "'mv /data/local/tmp/pixel-kvm /data/local/tmp/bridge.apk /data/local/tmp/service.sh $(MODDIR)/ && chmod 755 $(MODDIR)/pixel-kvm $(MODDIR)/service.sh && sync && pkill -x pixel-kvm; true'"
	@echo "daemon restarts within 5s and updates the camera app if it changed (service.sh changes apply on reboot)"

login-url:
	@adb shell su -c "'cat /data/adb/pixel-kvm/login-url 2>/dev/null || echo already logged in'"

logs:
	adb shell su -c "'tail -n 50 -f /data/adb/pixel-kvm/pixel-kvm.log'"

clean:
	rm -rf bin android-camera-bridge/bridge.apk
