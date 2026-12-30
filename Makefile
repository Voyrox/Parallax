.DEFAULT_GOAL := help

GO ?= go
JS ?= npm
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

ifeq ($(JS),bun)
JS_INSTALL = bun install --cwd $(1) --frozen-lockfile
JS_RUN = bun run --cwd $(1) $(2)
JS_PACK = basename "$$(bun pm pack --cwd $(1) --quiet --destination "$(2)")"
else ifeq ($(JS),npm)
JS_INSTALL = npm ci --prefix $(1)
JS_RUN = npm run $(2) --prefix $(1)
JS_PACK = (cd $(1) && npm pack --silent --pack-destination "$(2)")
else
$(error JS must be npm or bun)
endif

.PHONY: help deps go-deps cli-deps build runtime cli install run coordinator worker token test lint fmt bench benchmark clean

help:
	@printf '%s\n' 'Parallax Make targets' \
	  '  make deps        Download Go and CLI dependencies (JS=npm|bun)' \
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

cli-deps: cli/node_modules/.parallax-installed-$(JS)

cli/node_modules/.parallax-installed-%: cli/package.json cli/package-lock.json cli/bun.lock
	$(call JS_INSTALL,cli)
	@touch "$@"

build: runtime cli

runtime: go-deps
	@$(GO) build -mod=readonly -trimpath -o parallax-runtime .

cli: cli-deps
	$(call JS_RUN,cli,build)

install: build
	@set -eu; \
	  stage=$$(mktemp -d); \
	  trap 'rm -rf "$$stage"' EXIT; \
	  archive=$$($(call JS_PACK,cli,$$stage)); \
	  npm install --global --prefix "$(PREFIX)" "$$stage/$$archive"; \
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
	$(call JS_RUN,cli,test)
	$(NODEJS) --test sdk/typescript/client.test.mjs examples/cloudflare-worker/src/index.test.mjs
	$(PYTHON) -m unittest discover -s deploy -p 'test_partition_proxy.py'
	cd sdk/python && $(PYTHON) -m unittest discover -s tests
	$(NODEJS) --test examples/routes/optimize.test.mjs examples/fractal/mandelbrot.test.mjs examples/forecast/simulate.test.mjs
	cd examples/logwatch && $(PYTHON) -m unittest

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
	rm -f parallax-runtime cli/node_modules/.parallax-installed*
	rm -rf cli/dist
