.PHONY: build build-android-arm64 test test-scripts test-e2e clean

BINARY := bin/pixel-kvm

build:
	go build -o $(BINARY) ./cmd/pixel-kvm

build-android-arm64:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="-s -w" -o bin/pixel-kvm-android-arm64 ./cmd/pixel-kvm

test:
	go test -race -v ./...

test-scripts:
	bash -n scripts/*.sh magisk-module/*.sh

test-e2e: build
	cd e2e && npx playwright test

clean:
	rm -rf bin/
