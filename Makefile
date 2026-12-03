BIN      := $(HOME)/.local/bin/login-launcher
APP      := $(HOME)/Applications/LoginLauncherProgress.app
BUILD    := build
APPBUILD := $(BUILD)/LoginLauncherProgress.app

.PHONY: all build test install clean

all: build

build: $(BUILD)/login-launcher $(APPBUILD)

$(BUILD)/login-launcher: $(wildcard *.go) go.mod go.sum
	go build -o $@ .

$(APPBUILD): progress/ProgressApp.swift progress/Info.plist
	rm -rf $@
	mkdir -p $@/Contents/MacOS
	cp progress/Info.plist $@/Contents/Info.plist
	xcrun swiftc -O -swift-version 5 -parse-as-library \
		-target arm64-apple-macos13.0 \
		-o $@/Contents/MacOS/LoginLauncherProgress progress/ProgressApp.swift
	codesign --force -s - $@

test:
	go vet ./...
	go test ./...

install: build
	install -m 755 $(BUILD)/login-launcher $(BIN)
	rm -rf $(APP)
	mkdir -p $(dir $(APP))
	cp -R $(APPBUILD) $(APP)

clean:
	rm -rf $(BUILD)
