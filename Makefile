# agent-box: the minimum to build, test and see a box running.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
PREFIX  ?= $(HOME)/.local
# En macOS, Go 1.22 con el linker interno genera binarios sin LC_UUID que dyld rechaza.
LINKMODE := $(if $(filter Darwin,$(shell uname -s)),-linkmode=external,)

.PHONY: build test demo demo-etapas panel install clean help

help: ## this list
	@grep -E '^[a-z-]+:.*##' $(MAKEFILE_LIST) | sed -E 's/:.*## /\t/' | expand -t 14

build: ## build boxd into bin/boxd
	cd boxd && go build -ldflags "$(LINKMODE) -X main.version=$(VERSION)" -o ../bin/boxd ./cmd/boxd

test: ## tests for boxd (Go) and for boxctl and the scripts (Python, bash)
	cd boxd && go vet ./... && go test -ldflags "$(LINKMODE)" ./...
	bash tests/run.sh

demo: build ## a real box in Docker: creates it, runs a gate inside, raises and lowers RAM, removes it
	bash ops/demo-caja.sh

demo-etapas: build ## without Docker: how boxd infers the stage (code, tests, e2e, gates) and stops a second publish
	bash ops/demo-etapas.sh

panel: build ## the box board at http://127.0.0.1:4319
	python3 boxctl/boxctl panel --serve

install: build ## copy boxd and boxctl to $(PREFIX)/bin
	install -d $(PREFIX)/bin
	install -m 755 bin/boxd boxctl/boxctl $(PREFIX)/bin/
	install -m 644 boxctl/*.py $(PREFIX)/bin/

clean: ## remove bin/
	rm -f bin/boxd
