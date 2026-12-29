.DEFAULT_GOAL := help

GO ?= go
NPM ?= npm
NODEJS ?= node
PYTHON ?= python3
PREFIX ?= $(HOME)/.local
DATA_DIR ?= $(if $(XDG_DATA_HOME),$(XDG_DATA_HOME),$(HOME)/.local/share)/parallax
NODE ?= node-a
ROLE ?= operator
SUBJECT ?= local
BENCH_OUT ?= benchmark-report.json

GO_VERSION := $(shell awk '$$1 == "go" { sub(/\r$$/, "", $$2); print $$2; exit }' go.mod)
ifneq ($(shell $(GO) env GOTOOLCHAIN 2>/dev/null),local)
override export GOTOOLCHAIN := go$(GO_VERSION)
endif

.PHONY: help deps go-deps cli-deps build runtime cli install run coordinator worker token test lint fmt bench benchmark clean

help:
	@printf '%s\n' 'Parallax Make targets' \
	  '  make deps        Download Go and CLI dependencies' \
	  '  make build       Build the Go runtime and interactive CLI' \
	  '  make install     Install both to $$HOME/.local (override PREFIX)' \
	  '  make run         Start a local coordinator (override DATA_DIR)' \
	  '  make worker      Start a worker (override NODE; set PARALLAX_TOKEN)' \
	  '  make token       Issue a token (override ROLE and SUBJECT)' \
	  '  make test lint   Run tests, formatting, vet, and type checks' \
	  '  make fmt         Format the Go sources' \
	  '  make bench       Run Go microbenchmarks' \
	  '  make benchmark   Run end-to-end scenarios and write benchmark-report.json' \
	  '  make clean       Remove the built runtime and CLI output'

deps: go-deps cli-deps

go-deps:
	@$(GO) mod download

cli-deps: cli/node_modules/.parallax-installed

cli/node_modules/.parallax-installed: cli/package.json cli/package-lock.json
	$(NPM) ci --prefix cli
	@touch "$@"

build: runtime cli

runtime: go-deps
	@$(GO) build -mod=readonly -trimpath -o parallax-runtime .

cli: cli-deps
	$(NPM) run build --prefix cli

install: build
	@set -eu; \
	  stage=$$(mktemp -d); \
	  trap 'rm -rf "$$stage"' EXIT; \
	  archive=$$(cd cli && $(NPM) pack --silent --pack-destination "$$stage"); \
	  $(NPM) install --global --prefix "$(PREFIX)" "$$stage/$$archive"; \
	  install -Dm755 parallax-runtime "$(PREFIX)/bin/parallax-runtime"

run: coordinator

coordinator: runtime
	./parallax-runtime coordinator --data "$(DATA_DIR)" $(COORDINATOR_ARGS)

worker: runtime
	./parallax-runtime worker --id "$(NODE)" $(WORKER_ARGS)

token: runtime
	@./parallax-runtime token --data "$(DATA_DIR)" --role "$(ROLE)" --subject "$(SUBJECT)"

test: deps
	$(GO) test -mod=readonly -race ./...
	$(NPM) test --prefix cli
	$(NODEJS) --test sdk/typescript/client.test.mjs examples/cloudflare-worker/src/index.test.mjs
	$(PYTHON) -m unittest discover -s deploy -p 'test_partition_proxy.py'

fmt:
	@"$$($(GO) env GOROOT)/bin/gofmt" -w main.go src sdk/go integration

lint: deps
	@set -eu; \
	  gofmt="$$($(GO) env GOROOT)/bin/gofmt"; \
	  files=$$("$$gofmt" -l main.go src sdk/go integration); \
	  if [ -n "$$files" ]; then \
	    printf 'Go files requiring gofmt:\n%s\n' "$$files" >&2; \
	    exit 1; \
	  fi
	$(GO) vet -mod=readonly ./...
	./cli/node_modules/.bin/tsc --noEmit --project cli/tsconfig.json
	./cli/node_modules/.bin/tsc --noEmit --strict --target ES2023 --module nodenext --moduleResolution nodenext --allowImportingTsExtensions --lib ES2023,DOM sdk/typescript/client.ts examples/cloudflare-worker/src/index.ts

bench: go-deps
	$(GO) test -mod=readonly -run '^$$' -bench . -benchmem ./integration ./src/store $(GO_BENCH_ARGS)

benchmark: runtime
	$(PYTHON) benchmarks/run.py --runtime ./parallax-runtime --out "$(BENCH_OUT)" $(BENCH_ARGS)

clean:
	rm -f parallax-runtime
	rm -rf cli/dist
