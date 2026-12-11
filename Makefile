APP     := notify-hub
VERSION ?= 0.1.0
GO      ?= go

.PHONY: build run test fmt vet check docker-build up down logs clean

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o bin/$(APP) ./cmd/notify-hub

run:
	$(GO) run ./cmd/notify-hub

test:
	$(GO) test ./...

fmt:
	gofmt -w .

vet:
	$(GO) vet ./...

check: fmt vet test

docker-build:
	docker compose build

up:
	docker compose up -d --build

down:
	docker compose down

logs:
	docker compose logs -f --tail=100

clean:
	rm -rf bin
