APP     := notify-hub
VERSION ?= 0.1.0
GO      ?= go
PYTHON  ?= python3

.PHONY: build run test test-race fmt vet vulncheck check test-e2e test-e2e-build docker-build up down logs clean

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o bin/$(APP) ./cmd/notify-hub

run:
	$(GO) run ./cmd/notify-hub

test:
	$(GO) test ./...

test-race:
	CGO_ENABLED=1 $(GO) test -race ./...

fmt:
	gofmt -w .

vet:
	$(GO) vet ./...

vulncheck:
	$(GO) run golang.org/x/vuln/cmd/govulncheck@latest ./...

check: fmt vet test

test-e2e:
	$(PYTHON) scripts/e2e_test.py

test-e2e-build:
	$(PYTHON) scripts/e2e_test.py --build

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
