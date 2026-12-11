PREFIX ?= $(HOME)/.local
BIN    := $(PREFIX)/bin/klaigo

# Static build: the same binary runs inside a toolbox and on the host.
export CGO_ENABLED = 0

TAILWIND := npx --yes tailwindcss@3.4.17
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS  := -s -w -X main.version=$(VERSION)
PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64

.PHONY: build install test clean css dist notices demo

build:
	go build -trimpath -ldflags '$(LDFLAGS)' -o klaigo ./cmd/klaigo

install: build
	install -Dm755 klaigo $(BIN)

test:
	go vet ./...
	go test ./...

# Regenerate the committed stylesheet after changing templates or classes.
css:
	$(TAILWIND) -c tailwind.config.js -i internal/web/assets/input.css -o internal/web/static/app.css --minify

# The dashboard on a fictional developer's history, for demos and screenshots.
demo:
	TZ=Europe/Brussels go run ./tools/demo -home "$$(mktemp -d)/demo"

# Regenerate after changing dependencies.
notices:
	sh scripts/notices.sh

# Release archives and checksums in dist/, one per platform.
dist:
	rm -rf dist && mkdir -p dist
	@for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; d=dist/klaigo_$${os}_$${arch}; \
		mkdir -p $$d && \
		GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags '$(LDFLAGS)' -o $$d/klaigo ./cmd/klaigo && \
		cp README.md LICENSE NOTICE THIRD_PARTY_NOTICES.md $$d/ && \
		tar -C dist -czf $$d.tar.gz $$(basename $$d) && rm -rf $$d && \
		echo "built $$d.tar.gz"; \
	done
	cd dist && sha256sum *.tar.gz > SHA256SUMS

clean:
	rm -rf klaigo dist
