# Omaremote — build, test and install.
#
#   make            build the WebApp and the binary into ./bin
#   make test       Go unit + integration tests and plugin model tests
#   make e2e        click-through tests: WebApp in headless Chromium, bar widget in Quickshell
#   make e2e-tunnel the WebApp click-through again, through a real cloudflared tunnel
#   make tunnel     live check of the WebApp through a real cloudflared tunnel
#   make install    install for the current user and start the service
#   make uninstall  stop and remove it (keeps your settings)
#   make release    release archives for x86_64 and aarch64 into ./dist
#   make plugin-repo PLUGIN_REPO=../omaremote-omarchy-plugin
#                   write the bar widget as a standalone Omarchy plugin repo

VERSION ?= $(shell git describe --tags --dirty 2>/dev/null || echo 1.6.0)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
LDFLAGS := -s -w -X omaremote/internal/version.Version=$(VERSION) -X omaremote/internal/version.Commit=$(COMMIT)

PLUGIN_REPO ?= ../omaremote-omarchy-plugin

.PHONY: all build webapp binary test e2e e2e-tunnel tunnel install uninstall release plugin-repo clean

all: build

build: webapp binary

webapp:
	cd webapp && npm ci --no-audit --no-fund && npm run build

binary:
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/omaremote ./cmd/omaremote

test:
	go vet ./...
	go test -race ./...
	node --test plugin/sar1k.omaremote/tests/
	node --test webapp/tests/*.mjs
	test/functions/run.py
	test/update/run.sh

e2e:
	test/e2e/run.sh
	test/plugin/run.sh

e2e-tunnel:
	TUNNEL=1 test/e2e/run.sh

tunnel:
	test/tunnel/run.sh

install: binary
	scripts/install.sh bin/omaremote

uninstall:
	scripts/uninstall.sh

release:
	scripts/release.sh

plugin-repo:
	scripts/export-plugin.sh $(PLUGIN_REPO)

clean:
	rm -rf bin dist
