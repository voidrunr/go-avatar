GO ?= go
COMPOSE ?= podman compose
HOST_UID := $(shell id -u)
HOST_GID := $(shell id -g)
PKG := ./...
COVERPROFILE := coverage.out

.DEFAULT_GOAL := help

help: ## show targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN{FS=":.*?## "}; {printf "  %-14s %s\n", $$1, $$2}'

build: ## build api and worker
	mkdir -p bin
	$(GO) build -o bin/api ./cmd/api
	$(GO) build -o bin/worker ./cmd/worker

run-api: ## run api
	$(GO) run ./cmd/api

run-worker: ## run worker
	$(GO) run ./cmd/worker

test: ## unit tests
	$(GO) test $(PKG) -race -count=1

cover: ## coverage with >=50% gate
	$(GO) test $(PKG) -race -coverprofile=$(COVERPROFILE) -covermode=atomic
	@$(GO) tool cover -func=$(COVERPROFILE) | tee /tmp/go-avatar-cover.txt
	@awk '/^total:/{gsub("%","",$$3); if ($$3+0 < 50) {print "coverage below 50%:", $$3"%"; exit 1}}' /tmp/go-avatar-cover.txt

lint: ## golangci-lint or vet
	@if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run ./...; else $(GO) vet ./...; fi

vet: ## go vet
	$(GO) vet ./...

fmt: ## fmt + tidy
	gofmt -w .
	$(GO) mod tidy

up: ## start stack
	HOST_UID=$(HOST_UID) HOST_GID=$(HOST_GID) $(COMPOSE) up -d --build

down: ## stop stack
	HOST_UID=$(HOST_UID) HOST_GID=$(HOST_GID) $(COMPOSE) down -v

logs: ## follow logs
	HOST_UID=$(HOST_UID) HOST_GID=$(HOST_GID) $(COMPOSE) logs -f

ps: ## show services
	HOST_UID=$(HOST_UID) HOST_GID=$(HOST_GID) $(COMPOSE) ps

restart: ## restart app services
	HOST_UID=$(HOST_UID) HOST_GID=$(HOST_GID) $(COMPOSE) restart api worker

up-obs: ## start observability stack
	HOST_UID=$(HOST_UID) HOST_GID=$(HOST_GID) $(COMPOSE) -f docker-compose.yml -f docker-compose.observability.yml up -d

rebuild-obs: ## rebuild
	HOST_UID=$(HOST_UID) HOST_GID=$(HOST_GID) $(COMPOSE) -f docker-compose.yml -f docker-compose.observability.yml up -d --build api worker

down-obs: ## stop observability stack
	HOST_UID=$(HOST_UID) HOST_GID=$(HOST_GID) $(COMPOSE) -f docker-compose.yml -f docker-compose.observability.yml down -v

clean: ## clean artifacts
	rm -rf bin $(COVERPROFILE) coverage.html

web-install: ## install web dependencies
	npm --prefix web ci

web-build: ## build web frontend
	npm --prefix web run build

web-test: ## run web tests
	npm --prefix web test

helm-lint: ## lint Helm chart
	helm lint helm/go-avatar

helm-template: ## render Helm chart to stdout
	helm template go-avatar helm/go-avatar

.PHONY: help build run-api run-worker test cover lint vet fmt up down logs ps restart up-obs rebuild-obs down-obs clean web-install web-build web-test helm-lint helm-template
