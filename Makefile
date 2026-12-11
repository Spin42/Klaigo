PREFIX ?= $(HOME)/.local
BIN    := $(PREFIX)/bin/klaigo

# Static build: the same binary runs inside a toolbox and on the host.
export CGO_ENABLED = 0

.PHONY: build install test clean

build:
	go build -trimpath -o klaigo ./cmd/klaigo

install: build
	install -Dm755 klaigo $(BIN)

test:
	go vet ./...
	go test ./...

clean:
	rm -f klaigo
