# Allow overriding the version via: make build VERSION=v1.2.3
VERSION ?= dev

LDFLAGS = -ldflags "-X main.version=$(VERSION)"

.PHONY: dev build test clean

dev:
	wails dev -tags webkit2_41

build:
	wails build -tags webkit2_41 $(LDFLAGS)

test:
	go test -tags=unit ./... --timeout 20s

clean:
	rm -rf build/
