.PHONY: build test lint check run

build:
	npm --prefix web run build
	go build -o bin/matrix ./cmd/matrix
	go build -o bin/deployer ./cmd/deployer

test:
	go test -v -race ./...

lint:
	go vet ./...
	go fix -diff ./...
	npm --prefix web run lint
	npm --prefix web run typecheck

check: lint test build
