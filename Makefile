# Coverage bar for everything under internal/. cmd/ only wires things together
# and is left out on purpose; web/ holds the app's files, and its specs check
# the shipped CSS and JS.
COVERAGE_MIN ?= 99.99
GINKGO       := go tool ginkgo

# Pinned because newer releases need Go 1.26+, and the development machine is held at
# Go 1.25 by GOTOOLCHAIN. Bump these together with the Go version.
GINKGO_VERSION := v2.35.0
GOMEGA_VERSION := v1.44.0

# Written by `make db` on its first run: the dev database URL and sealing key.
DEV_ENV := $(HOME)/.config/ram-connect/dev.env

# Written by `make up` on its first run: the Docker database's password and
# the sealing key. Outside the repo, mode 0600.
COMPOSE_ENV := $(HOME)/.config/ram-connect/compose.env
COMPOSE     := docker compose -f deploy/compose.yaml --env-file $(COMPOSE_ENV)

.PHONY: deps test test-web cover vet db run up down reload clean moved

## deps: install ginkgo as a go tool, pull gomega, tidy go.mod
deps:
	go get -tool github.com/onsi/ginkgo/v2/ginkgo@$(GINKGO_VERSION)
	go get github.com/onsi/gomega@$(GOMEGA_VERSION)
	go mod tidy

## test: run every suite under internal/ and the web assets with coverage
test:
	$(GINKGO) -r --randomize-all --race --cover --coverprofile=coverage.out ./internal/... ./web/...

## test-web: check which screen the app opens on (needs Node)
test-web:
	node --test scripts/startup.test.mjs

## cover: run the tests and fail if coverage is under COVERAGE_MIN
cover: test
	@go tool cover -func=coverage.out | awk -v min=$(COVERAGE_MIN) '\
	  /^total:/ { sub("%", "", $$3); \
	    if ($$3 + 0 < min) { printf "coverage %s%% is below %s%%\n", $$3, min; exit 1 } \
	    printf "coverage %s%% (minimum %s%%)\n", $$3, min }'

## vet: go vet everything
vet:
	go vet ./...

## db: run a Postgres for development on 127.0.0.1:5433 (Ctrl-C stops it)
db: moved
	go run ./cmd/devdb

## up: build the image and run ram-connect with its own Postgres in Docker,
## on port 8080 (RAM_CONNECT_PORT=8081 make up to move it); Ctrl-C stops it
up: moved $(COMPOSE_ENV)
	$(COMPOSE) up --build

## reload: rebuild and swap in only the ram-connect container, leaving
## Postgres and any `make up` terminal running; it reattaches to the new one
reload: moved $(COMPOSE_ENV)
	$(COMPOSE) up -d --build --no-deps ram-connect

## down: remove the containers; the database volume (and so the saved
## session and trips) stays until `make down DOWN_FLAGS=--volumes`
down: moved $(COMPOSE_ENV)
	$(COMPOSE) down $(DOWN_FLAGS)

## moved: carry a setup from before the rename (~/.config/ram-remote, the
## ram-remote containers) over to ram-connect, before anything new is written
moved:
	@deploy/move-from-ram-remote.sh

# After moved, so a setup from before the rename keeps its sealing key.
$(COMPOSE_ENV): | moved
	@mkdir -p $(dir $@)
	@chmod 700 $(dir $@)
	@umask 077 && { \
	  echo "POSTGRES_PASSWORD=$$(openssl rand -hex 24)"; \
	  echo "RAM_CONNECT_SEALING_KEY=$$(openssl rand -base64 32)"; \
	} > $@
	@echo "Wrote $@ (mode 0600) with a new database password and sealing key"

## run: start the server locally; with `make db` running, sign-ins and trips
## survive restarts
run: moved
	@if [ -f $(DEV_ENV) ]; then set -a; . $(DEV_ENV); set +a; fi; go run ./cmd/ram-connect

clean:
	rm -f coverage.out
