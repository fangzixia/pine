.PHONY: build lint check run

build:
	npm --prefix web run build
	go build -o bin/matrix ./cmd/matrix

lint:
	go vet ./cmd/... ./internal/...
	go fix -diff ./cmd/... ./internal/...
	npm --prefix web run lint
	npm --prefix web run typecheck

check: lint build
