.PHONY: build lint check run sandbox-images

build:
	npm --prefix web run build
	go build -o bin/pine ./cmd/pine

lint:
	go vet ./cmd/... ./internal/...
	go fix -diff ./cmd/... ./internal/...
	golangci-lint run ./cmd/... ./internal/...
	npm --prefix web run lint
	npm --prefix web run typecheck

check: lint build

sandbox-images:
	docker build -f deploy/sandbox/Dockerfile --build-arg BASE_IMAGE=node:22-bookworm-slim -t pine-sbx/node:22 .
	docker build -f deploy/sandbox/Dockerfile --build-arg BASE_IMAGE=golang:1.27-bookworm -t pine-sbx/go:1.27 .
	docker build -f deploy/sandbox/Dockerfile --build-arg BASE_IMAGE=python:3.12-slim -t pine-sbx/python:3.12 .
	docker build -f deploy/sandbox/Dockerfile --build-arg BASE_IMAGE=maven:3.9-eclipse-temurin-17 -t pine-sbx/maven:17 .
	docker build -f deploy/sandbox/Dockerfile --build-arg BASE_IMAGE=debian:bookworm-slim -t pine-sbx/base .
