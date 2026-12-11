PREFIX ?= $(HOME)/.local
BIN    := $(PREFIX)/bin/klaigo

# Static build: the same binary runs inside a toolbox and on the host.
export CGO_ENABLED = 0

TAILWIND := npx --yes tailwindcss@3.4.17

.PHONY: build install test clean css

build:
	go build -trimpath -o klaigo ./cmd/klaigo

install: build
	install -Dm755 klaigo $(BIN)

test:
	go vet ./...
	go test ./...

# Regenerate the committed stylesheet after changing templates or classes.
css:
	$(TAILWIND) -c tailwind.config.js -i internal/web/assets/input.css -o internal/web/static/app.css --minify

clean:
	rm -f klaigo
