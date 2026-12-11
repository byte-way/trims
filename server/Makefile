.PHONY: help env build test vet run docker-build clean

APP_IMAGE ?= trims-server:local

help:
	@echo "Targets:"
	@echo "  make env           Create .env from .env.example if missing"
	@echo "  make build         Build the server into bin/trims"
	@echo "  make test          Run Go tests"
	@echo "  make vet           Run go vet"
	@echo "  make run           Run the server locally"
	@echo "  make docker-build  Build the Docker image"
	@echo "The whole stack runs from the repository root: docker compose up"

env:
	@test -f .env || cp .env.example .env

build:
	go build -trimpath -o bin/trims ./cmd/trims

test:
	go test ./...

vet:
	go vet ./...

run: env
	go run ./cmd/trims

docker-build:
	docker build -t $(APP_IMAGE) .

clean:
	rm -rf bin
